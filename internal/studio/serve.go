package studio

import (
	_ "embed"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/stage"
)

const maxRequestBodyBytes = 1 << 20

//go:embed page/preview.html
var previewPage string

//go:embed page/preview.ts
var previewSource string

const Help = `moviefilm studio: live preview and warm control server.
Edited .tsx templates hot-swap without reloading the browser iframe.

  GET  /health
       lock-free liveness check returning {"ok": true, "status": "...", "voices": "..."}
  GET  /state
       status, position, scenes, anchors, visible layer health, diagnostics, console
  POST /goto       {"at": "<point>", "play": false}
       seek to an anchor, scene id, timestamp (5:12 / 10s), or scene.beat (1.2)
  POST /play
  POST /pause
  POST /reload
  POST /shot       {"at": "<point>"} | {"only": "<range>", "every": "500ms"} | {"template": "name", "size": "400x120", "state": "s", "args": {}}
       JPEG response with X-Moviefilm-Report JSON header (or ?format=json)
  POST /film       {"only": "a..b"|"here..b", "output": "out.mp4", "fps": 15, "density": 1, "strict": false}
       film a range (or full film); records filmed scenes for /assemble
  POST /assemble   {"output": "out.mp4"}
       join filmed scenes in order into an MP4
  POST /inspect    {"in": "stage"|"app", "selector": "...", "js": "..."}
       inspect DOM outline/elements or evaluate JavaScript
  POST /act        {"do": "<jaml step>"}
       run one vnext step live on the stage
  GET  /frame?after=N
  GET  /events
  GET  /clip/{key}
`

func (studio *Studio) Handler() (http.Handler, error) {
	transformed := api.Transform(previewSource, api.TransformOptions{Loader: api.LoaderTS, Target: api.ES2022})
	if len(transformed.Errors) > 0 {
		return nil, fault.Errorf("studio: the preview page does not compile: %s", transformed.Errors[0].Text)
	}
	page := strings.Replace(previewPage, "/*PREVIEW*/", string(transformed.Code), 1)

	serveMux := http.NewServeMux()
	serveMux.HandleFunc("GET /{$}", func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(response, page)
	})
	serveMux.HandleFunc("GET /help", func(response http.ResponseWriter, request *http.Request) {
		io.WriteString(response, Help)
	})
	serveMux.HandleFunc("GET /health", func(response http.ResponseWriter, request *http.Request) {
		writeJson(response, struct {
			Ok     bool   `json:"ok"`
			Status string `json:"status"`
			Voices string `json:"voices,omitzero"`
		}{
			Ok:     true,
			Status: studio.State().Status,
			Voices: studio.voices(),
		})
	})
	serveMux.HandleFunc("GET /frame", studio.serveFrame)
	serveMux.HandleFunc("GET /events", studio.serveEvents)
	serveMux.HandleFunc("GET /clip/{key}", studio.serveClip)
	serveMux.HandleFunc("GET /state", studio.answerState(func(_ http.ResponseWriter, request *http.Request) error {
		status := studio.State().Status
		if status != loadingStatus && status != filmingStatus && status != playingStatus {
			studio.Settle(request.Context())
		}
		return nil
	}))
	serveMux.HandleFunc("POST /play", studio.answerState(func(http.ResponseWriter, *http.Request) error { return studio.Play() }))
	serveMux.HandleFunc("POST /pause", studio.answerState(func(http.ResponseWriter, *http.Request) error {
		studio.Pause()
		return nil
	}))
	serveMux.HandleFunc("POST /reload", studio.answerState(func(http.ResponseWriter, *http.Request) error {
		studio.Reload()
		return nil
	}))
	serveMux.HandleFunc("POST /goto", studio.answerState(func(response http.ResponseWriter, request *http.Request) error {
		var body struct {
			At   string `json:"at"`
			Play bool   `json:"play"`
		}
		if isFormEncoded(request) {
			request.Body = http.MaxBytesReader(response, request.Body, maxRequestBodyBytes)
			if err := request.ParseForm(); err != nil {
				return fault.Wrap(err, "reading form body")
			}
		} else if err := readOptionalJson(response, request, &body); err != nil {
			return err
		}
		if body.At == "" {
			body.At = request.FormValue("at")
		}
		if rawPlay := strings.TrimSpace(request.FormValue("play")); rawPlay != "" {
			parsed, err := strconv.ParseBool(rawPlay)
			if err != nil {
				return fault.Wrapf(err, "invalid play %q", rawPlay)
			}
			body.Play = parsed
		}
		if body.At == "" {
			return fault.Errorf("missing at")
		}
		return studio.Goto(request.Context(), body.At, body.Play)
	}))
	serveMux.HandleFunc("POST /shot", studio.serveShot)
	serveMux.HandleFunc("POST /film", answerJson(func(response http.ResponseWriter, request *http.Request) (any, error) {
		var body FilmRequest
		if err := readOptionalJson(response, request, &body); err != nil {
			return nil, err
		}
		return studio.Film(request.Context(), body)
	}))
	serveMux.HandleFunc("POST /assemble", answerJson(func(response http.ResponseWriter, request *http.Request) (any, error) {
		var body struct {
			Output string `json:"output"`
		}
		if err := readOptionalJson(response, request, &body); err != nil {
			return nil, err
		}
		return studio.Assemble(request.Context(), body.Output)
	}))
	serveMux.HandleFunc("POST /inspect", answerJson(func(response http.ResponseWriter, request *http.Request) (any, error) {
		var body struct {
			In       string `json:"in"`
			Selector string `json:"selector"`
			Js       string `json:"js"`
		}
		if err := readOptionalJson(response, request, &body); err != nil {
			return nil, err
		}
		var side stage.Side
		switch body.In {
		case "", string(stage.OnStage):
			side = stage.OnStage
		case string(stage.InApp):
			side = stage.InApp
		default:
			return nil, fault.Errorf("invalid in %q: expected %q or %q", body.In, stage.OnStage, stage.InApp)
		}
		return studio.Inspect(request.Context(), Question{Side: side, Selector: body.Selector, Expression: body.Js})
	}))
	serveMux.HandleFunc("POST /act", studio.answerState(func(response http.ResponseWriter, request *http.Request) error {
		var body struct {
			Do   string `json:"do"`
			Step any    `json:"step"`
		}
		if isFormEncoded(request) {
			request.Body = http.MaxBytesReader(response, request.Body, maxRequestBodyBytes)
			if err := request.ParseForm(); err != nil {
				return fault.Wrap(err, "reading form body")
			}
		} else if err := readOptionalJson(response, request, &body); err != nil {
			return err
		}
		written := body.Do
		if written == "" && body.Step != nil {
			encoded, err := json.Marshal(body.Step)
			if err != nil {
				return err
			}
			written = string(encoded)
		}
		if written == "" {
			written = request.FormValue("do")
		}
		if written == "" {
			return fault.Errorf("missing do or step")
		}
		return studio.PerformStep(request.Context(), written)
	}))
	return serveMux, nil
}

func (studio *Studio) serveShot(response http.ResponseWriter, request *http.Request) {
	var body ShotRequest
	if err := readOptionalJson(response, request, &body); err != nil {
		refuse(response, err)
		return
	}
	result, err := studio.Shot(request.Context(), body)
	if err != nil {
		refuse(response, err)
		return
	}
	if request.URL.Query().Get("format") == "json" || strings.Contains(request.Header.Get("Accept"), "application/json") {
		writeJson(response, map[string]any{
			"at":         result.At,
			"range":      result.Range,
			"jpegBase64": base64.StdEncoding.EncodeToString(result.Jpeg),
			"report":     result.Report,
		})
		return
	}
	if encoded, err := json.Marshal(result.Report); err == nil {
		response.Header().Set("X-Moviefilm-Report", base64.StdEncoding.EncodeToString(encoded))
	}
	response.Header().Set("Content-Type", "image/jpeg")
	response.Write(result.Jpeg)
}

func isFormEncoded(request *http.Request) bool {
	contentType := strings.ToLower(strings.TrimSpace(request.Header.Get("Content-Type")))
	return strings.HasPrefix(contentType, "application/x-www-form-urlencoded")
}

func readOptionalJson(response http.ResponseWriter, request *http.Request, into any) error {
	if request.Body == nil {
		return nil
	}
	limited := http.MaxBytesReader(response, request.Body, maxRequestBodyBytes)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return fault.Wrap(err, "reading request body")
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fault.Wrap(err, "invalid JSON request body")
	}
	return nil
}

func refuse(response http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(response, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(response, err.Error(), http.StatusUnprocessableEntity)
}

func writeJson(response http.ResponseWriter, answer any) {
	written, err := json.Marshal(answer)
	if err != nil {
		refuse(response, err)
		return
	}
	response.Header().Set("Content-Type", "application/json")
	response.Write(append(written, '\n'))
}

func (studio *Studio) answerState(act func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if err := act(response, request); err != nil {
			refuse(response, err)
			return
		}
		state := studio.State()
		if state.Status != loadingStatus && state.Status != brokenStatus && state.Status != filmingStatus && state.Status != playingStatus {
			state.Console = studio.Console()
			if report, err := studio.PeekAudit(request.Context()); err == nil {
				state.Layers = report.Layers
				state.Diagnostics = report.Diagnostics
			}
		}
		writeJson(response, state)
	}
}

func answerJson(ask func(http.ResponseWriter, *http.Request) (any, error)) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		answer, err := ask(response, request)
		if err != nil {
			refuse(response, err)
			return
		}
		writeJson(response, answer)
	}
}

func (studio *Studio) serveClip(response http.ResponseWriter, request *http.Request) {
	clip, isKept := studio.Clip(request.PathValue("key"))
	if !isKept {
		http.NotFound(response, request)
		return
	}
	contentTypes := map[string]string{"mp3": "audio/mpeg", "wav": "audio/wav"}
	response.Header().Set("Content-Type", contentTypes[clip.Format])
	response.Header().Set("Cache-Control", "max-age=31536000, immutable")
	response.Write(clip.Audio)
}

func (studio *Studio) serveFrame(response http.ResponseWriter, request *http.Request) {
	seen := 0
	if rawAfter := request.FormValue("after"); rawAfter != "" {
		parsed, err := strconv.Atoi(rawAfter)
		if err != nil || parsed < 0 {
			http.Error(response, fmt.Sprintf("invalid after %q", rawAfter), http.StatusBadRequest)
			return
		}
		seen = parsed
	}
	frame, err := studio.situation.audience.frameAfter(request.Context(), seen)
	if err != nil {
		if errors.Is(err, errStudioClosed) {
			http.Error(response, err.Error(), http.StatusServiceUnavailable)
		}
		return
	}
	response.Header().Set("Content-Type", "image/jpeg")
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Frame", strconv.Itoa(frame.number))
	response.Write(frame.jpeg)
}

func (studio *Studio) serveEvents(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Content-Type", "text/event-stream")
	response.Header().Set("Cache-Control", "no-store")
	events := studio.Listen(request.Context())
	for {
		select {
		case event, isOpen := <-events:
			if !isOpen {
				return
			}
			if err := writeEvent(response, event); err != nil {
				return
			}
		case <-request.Context().Done():
			return
		}
	}
}

func writeEvent(response http.ResponseWriter, event Event) error {
	written, err := json.Marshal(event)
	if err != nil {
		return nil
	}
	if _, err := fmt.Fprintf(response, "data: %s\n\n", written); err != nil {
		return err
	}
	if err := http.NewResponseController(response).Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}
