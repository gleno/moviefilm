package studio

import (
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/stage"
)

//go:embed page/preview.html
var previewPage string

//go:embed page/preview.ts
var previewSource string

const Help = `moviefilm studio: every command answers the state as JSON unless it says otherwise.
A position is written screen.beat, both counted from 0: at=2.1 is the second beat of the third screen.
Edited files are taken up before each command; nothing needs a restart.

  /state                          the status, the position, every screen with its beats, the problem if any, the console
  /goto?at=1.2                    go to a beat and hold there
  /play   /pause                  let the clock run, or stop it
  /reload                         read the script and the templates again now
  /shot                           a JPEG of the stage as it is
  /shot?at=1.2&after=800ms        go to a beat, let it play for a while, then a JPEG
  /strip?at=1.0&every=250ms&for=3s   one JPEG of shots taken while it plays, each labelled with its time
  /show?template=slide&state=detail&args={"title":"Hello"}   show one template alone, outside the script
  /act?do={emit: {event: click, selector: "#go"}}   perform one action now in the filmed page, written as in the script; it makes no sound and moves no beat
  /inspect                        the outline of what is on the stage: every element with its box and its text
  /inspect?selector=.title        what matches: box, text, colours, font, opacity, transform, animations
  /inspect?in=app&selector=[data-testid]   the same inside the filmed page
  /eval?in=stage&js=document.title         evaluate JavaScript on the stage or, with in=app, in the filmed page
  /film?screen=3                  in a take only: film that screen now, on the stage as it stands, and keep it; nothing before it is replayed
  /assemble                       in a take only: join the screens filmed so far, in order, into the film
  /frames                         the live picture as motion JPEG
  /frame?after=7                  the newest frame as a JPEG, once there is one newer than frame 7; X-Frame says its number
  /events                         state changes and sound cues as server-sent events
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
	serveMux.HandleFunc("GET /frames", studio.serveFrames)
	serveMux.HandleFunc("GET /frame", studio.serveFrame)
	serveMux.HandleFunc("GET /events", studio.serveEvents)
	serveMux.HandleFunc("GET /clip/{key}", studio.serveClip)
	serveMux.HandleFunc("/state", studio.answerState(func(request *http.Request) error {
		studio.Settle(request.Context())
		return nil
	}))
	serveMux.HandleFunc("/play", studio.answerState(func(*http.Request) error { return studio.Play() }))
	serveMux.HandleFunc("/pause", studio.answerState(func(*http.Request) error {
		studio.Pause()
		return nil
	}))
	serveMux.HandleFunc("/reload", studio.answerState(func(*http.Request) error {
		studio.Reload()
		return nil
	}))
	serveMux.HandleFunc("/goto", studio.answerState(func(request *http.Request) error {
		position, err := readPosition(request.FormValue("at"))
		if err != nil {
			return err
		}
		return studio.Goto(request.Context(), position)
	}))
	serveMux.HandleFunc("/film", answerJson(func(request *http.Request) (any, error) {
		screen, err := strconv.Atoi(request.FormValue("screen"))
		if err != nil {
			return nil, fault.Errorf("screen=%q is not the number of a screen, counted from 0", request.FormValue("screen"))
		}
		return studio.FilmScreen(request.Context(), screen)
	}))
	serveMux.HandleFunc("/assemble", answerJson(func(request *http.Request) (any, error) {
		return studio.Assemble(request.Context())
	}))
	serveMux.HandleFunc("/show", studio.answerState(studio.showAsAsked))
	serveMux.HandleFunc("/act", studio.answerState(func(request *http.Request) error {
		return studio.PerformAction(request.Context(), request.FormValue("do"))
	}))
	serveMux.HandleFunc("/shot", answerJpeg(studio.shootAsAsked))
	serveMux.HandleFunc("/strip", answerJpeg(studio.stripAsAsked))
	serveMux.HandleFunc("/inspect", answerJson(func(request *http.Request) (any, error) {
		return studio.Inspect(request.Context(), Question{Side: sideOf(request), Selector: request.FormValue("selector")})
	}))
	serveMux.HandleFunc("/eval", answerJson(func(request *http.Request) (any, error) {
		expression := request.FormValue("js")
		if expression == "" {
			written, err := io.ReadAll(request.Body)
			if err != nil {
				return nil, err
			}
			expression = string(written)
		}
		return studio.Evaluate(request.Context(), Question{Side: sideOf(request), Expression: expression})
	}))
	return serveMux, nil
}

func sideOf(request *http.Request) stage.Side {
	if request.FormValue("in") == string(stage.InApp) {
		return stage.InApp
	}
	return stage.OnStage
}

func readPosition(written string) (Position, error) {
	screen, beat, hasBeat := strings.Cut(written, ".")
	var position Position
	var err error
	if position.Screen, err = strconv.Atoi(screen); err != nil {
		return Position{}, fault.Errorf("at=%q is not a position such as 2 or 2.1", written)
	}
	if !hasBeat {
		return position, nil
	}
	if position.Beat, err = strconv.Atoi(beat); err != nil {
		return Position{}, fault.Errorf("at=%q is not a position such as 2 or 2.1", written)
	}
	return position, nil
}

func readLength(request *http.Request, name string) (time.Duration, error) {
	written := request.FormValue(name)
	if written == "" {
		return 0, nil
	}
	length, err := time.ParseDuration(written)
	if err != nil || length < 0 {
		return 0, fault.Errorf("%s=%q is not a duration such as 500ms or 2s", name, written)
	}
	return length, nil
}

func readOptionalPosition(request *http.Request) (*Position, error) {
	if request.FormValue("at") == "" {
		return nil, nil
	}
	position, err := readPosition(request.FormValue("at"))
	return &position, err
}

func (studio *Studio) shootAsAsked(request *http.Request) ([]byte, error) {
	at, err := readOptionalPosition(request)
	if err != nil {
		return nil, err
	}
	after, err := readLength(request, "after")
	if err != nil {
		return nil, err
	}
	return studio.Shot(request.Context(), Look{At: at, After: after})
}

func (studio *Studio) stripAsAsked(request *http.Request) ([]byte, error) {
	at, err := readOptionalPosition(request)
	if err != nil {
		return nil, err
	}
	every, err := readLength(request, "every")
	if err != nil {
		return nil, err
	}
	length, err := readLength(request, "for")
	if err != nil {
		return nil, err
	}
	return studio.Strip(request.Context(), Strip{At: at, Every: every, Length: length})
}

func (studio *Studio) showAsAsked(request *http.Request) error {
	shown := stage.Shown{Template: request.FormValue("template"), TemplateChange: film.TemplateChange{State: request.FormValue("state"), Arguments: map[string]any{}}}
	if written := request.FormValue("args"); written != "" {
		if err := json.Unmarshal([]byte(written), &shown.TemplateChange.Arguments); err != nil {
			return fault.Errorf("args is not a JSON object: %v", err)
		}
	}
	return studio.ShowAlone(shown)
}

func refuse(response http.ResponseWriter, err error) {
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

func (studio *Studio) answerState(act func(*http.Request) error) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		if err := act(request); err != nil {
			refuse(response, err)
			return
		}
		state := studio.State()
		state.Console = studio.Console()
		writeJson(response, state)
	}
}

func answerJson(ask func(*http.Request) (any, error)) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		answer, err := ask(request)
		if err != nil {
			refuse(response, err)
			return
		}
		writeJson(response, answer)
	}
}

func answerJpeg(take func(*http.Request) ([]byte, error)) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		jpeg, err := take(request)
		if err != nil {
			refuse(response, err)
			return
		}
		response.Header().Set("Content-Type", "image/jpeg")
		response.Write(jpeg)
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

const frameBoundary = "--frame\r\n"

func (studio *Studio) serveFrames(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
	response.Header().Set("Cache-Control", "no-store")
	io.WriteString(response, frameBoundary)
	seen := 0
	for {
		frame, err := studio.situation.audience.frameAfter(request.Context(), seen)
		if err != nil {
			return
		}
		seen = frame.number
		fmt.Fprintf(response, "Content-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(frame.jpeg))
		response.Write(frame.jpeg)
		io.WriteString(response, "\r\n"+frameBoundary)
		http.NewResponseController(response).Flush()
	}
}

func (studio *Studio) serveFrame(response http.ResponseWriter, request *http.Request) {
	seen, _ := strconv.Atoi(request.FormValue("after"))
	frame, err := studio.situation.audience.frameAfter(request.Context(), seen)
	if err != nil {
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
			writeEvent(response, event)
		case <-request.Context().Done():
			return
		}
	}
}

func writeEvent(response http.ResponseWriter, event Event) {
	written, err := json.Marshal(event)
	if err != nil {
		return
	}
	fmt.Fprintf(response, "data: %s\n\n", written)
	http.NewResponseController(response).Flush()
}
