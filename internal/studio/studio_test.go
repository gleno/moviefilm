package studio

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/ffmpeg"
	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/playback"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
	"github.com/gleno/moviefilm/internal/stage"
)

const swatchTemplate = `type SwatchProps = { args: { label?: string }; state: string };

export function Swatch({ args, state }: SwatchProps) {
  const background = state === "blue" ? "#0000ff" : "%s";
  return <div className="swatch" style={{ position: "absolute", inset: 0, background }}>{args.label}</div>;
}
`

const clickPage = `<!doctype html><meta charset="utf-8"><style>body { margin: 0; background: #ffff00 } #go { position: absolute; left: 200px; top: 200px; width: 100px; height: 40px }</style>
<button id="go" data-testid="go"></button><script>
document.getElementById("go").addEventListener("click", () => {
  document.body.style.background = "#00ff00";
  document.body.insertAdjacentHTML("beforeend", '<div id="done">done</div>');
});
</script>`

const studioScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

sounds:
  knock:
    description: a knock
    duration: 500ms
  music:
    description: music
    duration: 2s
    loop: true
  rain:
    description: rain
    duration: 2s
    loop: true
  sting:
    description: rising sting
    duration: 500ms

templates:
  swatch:
    jsx: mfs/swatch.tsx
    args:
      label: string?
    states: [red, blue]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  audio:
    bed: {sound: music, volume: 0.5, fade: {in: 200ms, out: 300ms}}
  scenes:
    - id: intro
      audio:
        ambience: {sound: rain, volume: 0.3, fade: {out: 150ms}}
      layers:
        - name: card
          template: swatch
      steps:
        - anchor: intro_red
        - say: "Red red red."
        - layer: {name: card, state: blue}
        - anchor: intro_blue
        - say: "Blue blue <knock:0.4> blue."
    - id: click_scene
      transition: {kind: dissolve, duration: 200ms}
      audio:
        exit_sting: {sound: sting, volume: 0.8, end: exit}
      layers:
        - name: app
          browser:
            url: ${config.app + "/click"}
            ready: "#go"
      steps:
        - parallel:
            - say: "Now it clicks."
            - steps:
                - click: "#go"
                - play: knock
                - wait: {ready: "#done"}
        - anchor: after_click
        - say: "It has clicked."
    - id: mid_card
      layers:
        - name: card
          template: swatch
        - keep: app
      steps:
        - say: "Red again."
    - id: kept_page
      audio:
        bed: false
      layers:
        - keep: app
      steps:
        - say: "Still the same page."
`

type _Opened struct {
	studio *Studio
	path   string
	dir    string
}

func writeStudioFile(test *testing.T, path string, content string) {
	test.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		test.Fatal(err)
	}
}

func openStudio(test *testing.T) _Opened {
	test.Helper()
	return openStudioWithSetup(test, "")
}

func openStudioWithSetup(test *testing.T, setup string) _Opened {
	test.Helper()
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		io.WriteString(response, clickPage)
	}))
	test.Cleanup(app.Close)
	work := test.TempDir()
	path := filepath.Join(work, "script.jaml")
	writeStudioFile(test, filepath.Join(work, "mfs", "swatch.tsx"), fmt.Sprintf(swatchTemplate, "#ff0000"))
	writeStudioFile(test, path, setup+fmt.Sprintf(studioScript, app.URL))
	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	studio, err := Open(ctx, Opening{ScriptPath: path, Provide: func(ctx context.Context, loaded script.Script) context.Context {
		return ioc.WithProvided(ctx, loaded,
			ioc.As[speech.VoiceSynthesizer](speech.Silent{}),
			ioc.As[sound.Synthesizer](sound.Silent{}),
			ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()),
			ioc.As[film.PlaybackWriter](playback.NewWriter()),
		)
	}})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { studio.Close() })
	if problem := studio.State().Problem; problem != "" {
		test.Fatal(problem)
	}
	opened := _Opened{studio: studio, path: path, dir: work}
	opened.awaitStillness(ctx)
	return opened
}

func (opened _Opened) awaitStillness(ctx context.Context) {
	act(opened.studio.session, func(session *_Session) { session.awaitStillness(ctx) })
}

func colorAt(test *testing.T, shot []byte, x int, y int) color.RGBA {
	test.Helper()
	decoded, err := jpeg.Decode(bytes.NewReader(shot))
	if err != nil {
		test.Fatal(err)
	}
	red, green, blue, _ := decoded.At(x, y).RGBA()
	return color.RGBA{R: uint8(red >> 8), G: uint8(green >> 8), B: uint8(blue >> 8), A: 255}
}

func (opened _Opened) shotColor(test *testing.T, request ShotRequest) color.RGBA {
	test.Helper()
	result, err := opened.studio.Shot(test.Context(), request)
	if err != nil {
		test.Fatal(err)
	}
	return colorAt(test, result.Jpeg, 500, 100)
}

func isRed(seen color.RGBA) bool    { return seen.R > 180 && seen.G < 80 && seen.B < 80 }
func isGreen(seen color.RGBA) bool  { return seen.G > 180 && seen.R < 80 && seen.B < 80 }
func isBlue(seen color.RGBA) bool   { return seen.B > 180 && seen.R < 80 && seen.G < 80 }
func isYellow(seen color.RGBA) bool { return seen.R > 180 && seen.G > 180 && seen.B < 80 }

func (opened _Opened) eventsUntil(test *testing.T, isLast func(Event) bool, run func()) []Event {
	test.Helper()
	ctx, cancel := context.WithTimeout(test.Context(), 30*time.Second)
	defer cancel()
	listened := opened.studio.Listen(ctx)
	run()
	var events []Event
	for event := range listened {
		events = append(events, event)
		if isLast(event) {
			return events
		}
	}
	test.Fatalf("the awaited event never came; heard %d events", len(events))
	return nil
}

func hasStatus(status string) func(Event) bool {
	return func(event Event) bool { return event.Kind == stateEvent && event.State.Status == status }
}

func TestStudioOpensPausedOnFirstSceneAndListsScenesAndAnchors(test *testing.T) {
	opened := openStudio(test)

	state := opened.studio.State()

	if state.Status != pausedStatus || state.Position.Scene != 0 || state.Position.SceneId != "intro" || state.Size.Width != 640 {
		test.Errorf("the studio opened %s at %+v with size %+v", state.Status, state.Position, state.Size)
	}
	if len(state.Scenes) != 4 || state.Scenes[0].Id != "intro" || state.Scenes[1].Id != "click_scene" {
		test.Fatalf("the scenes are %+v", state.Scenes)
	}
	if len(state.Anchors) != 3 || state.Anchors[0].Name != "intro_red" || state.Anchors[1].Name != "intro_blue" || state.Anchors[2].Name != "after_click" {
		test.Errorf("the anchors are %+v", state.Anchors)
	}
	if first := opened.shotColor(test, ShotRequest{}); !isRed(first) {
		test.Errorf("the stage opens %v, not on the red first beat", first)
	}
}

func TestStudioShotResolvesAnchorsStripsAndIsolatedTemplates(test *testing.T) {
	opened := openStudio(test)

	blue := opened.shotColor(test, ShotRequest{At: "intro_blue"})
	if !isBlue(blue) {
		test.Errorf("shot at intro_blue was %v, expected blue", blue)
	}

	stripResult, err := opened.studio.Shot(test.Context(), ShotRequest{Only: "intro_red..intro_blue", Every: "250ms"})
	if err != nil {
		test.Fatal(err)
	}
	if len(stripResult.Jpeg) == 0 {
		test.Errorf("empty contact strip JPEG")
	}
	if err := stripResult.Report.HardError(); err != nil {
		test.Errorf("unexpected strip audit error: %v", err)
	}

	alone, err := opened.studio.Shot(test.Context(), ShotRequest{Template: "swatch", Size: "320x180", State: "blue", Args: map[string]any{"label": "Solo"}})
	if err != nil {
		test.Fatal(err)
	}
	if seen := colorAt(test, alone.Jpeg, 320, 180); !isBlue(seen) {
		test.Errorf("isolated template shot center was %v, expected blue", seen)
	}
}

func TestStudioGotoHurriesKeptBrowserScenesBeforeTarget(test *testing.T) {
	opened := openStudio(test)

	if err := opened.studio.Goto(test.Context(), "kept_page", false); err != nil {
		test.Fatal(err)
	}
	seen := opened.shotColor(test, ShotRequest{})
	if !isGreen(seen) {
		test.Errorf("jumping to kept_page showed %v, expected green after hurried click", seen)
	}
}

func TestPlayingStudioManagesConcurrentAudioTracksIndependently(test *testing.T) {
	opened := openStudio(test)

	events := opened.eventsUntil(test, hasStatus(endedStatus), func() {
		if err := opened.studio.Play(); err != nil {
			test.Fatal(err)
		}
	})

	hasBedStart := slices.ContainsFunc(events, func(e Event) bool { return e.Kind == bedEvent && e.Track == "bed" })
	hasAmbienceStart := slices.ContainsFunc(events, func(e Event) bool { return e.Kind == bedEvent && e.Track == "ambience" })
	hasAmbienceEnd := slices.ContainsFunc(events, func(e Event) bool { return e.Kind == bedEndEvent && e.Track == "ambience" })
	hasExitSting := slices.ContainsFunc(events, func(e Event) bool { return e.Kind == bedEvent && e.Track == "exit_sting" && e.Delay > 0 })
	if !hasBedStart || !hasAmbienceStart || !hasAmbienceEnd || !hasExitSting {
		test.Errorf("expected bed, ambience start+end, and delayed exit_sting; got bed=%v ambStart=%v ambEnd=%v exitSting=%v",
			hasBedStart, hasAmbienceStart, hasAmbienceEnd, hasExitSting)
	}
}

func TestHotTemplateReloadUpdatesTemplateWithoutReloadingAppIframe(test *testing.T) {
	opened := openStudio(test)

	if err := opened.studio.Goto(test.Context(), "click_scene", false); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `window.__kept = "alive"`}); err != nil {
		test.Fatal(err)
	}
	writeStudioFile(test, filepath.Join(opened.dir, "mfs", "swatch.tsx"), fmt.Sprintf(swatchTemplate, "#00ff00"))
	opened.studio.Reload()

	answer, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `window.__kept`})
	if err != nil {
		test.Fatal(err)
	}
	resultMap, _ := answer.(map[string]any)
	if resultMap["result"] != "alive" {
		test.Errorf("hot template reload wiped browser iframe state: %+v", answer)
	}
}

func TestStudioHttpApiServesPreviewJsonPostRoutesAndDropsFramesRoute(test *testing.T) {
	opened := openStudio(test)
	handler, err := opened.studio.Handler()
	if err != nil {
		test.Fatal(err)
	}
	server := httptest.NewServer(handler)
	test.Cleanup(server.Close)

	indexResp, err := http.Get(server.URL + "/")
	if err != nil || indexResp.StatusCode != http.StatusOK {
		test.Fatalf("GET / failed: %v %v", indexResp, err)
	}
	indexResp.Body.Close()

	framesResp, err := http.Get(server.URL + "/frames")
	if err != nil {
		test.Fatal(err)
	}
	framesResp.Body.Close()
	if framesResp.StatusCode != http.StatusNotFound {
		test.Errorf("removed /frames returned %d, expected 404", framesResp.StatusCode)
	}

	stateResp, err := http.Get(server.URL + "/state")
	if err != nil || stateResp.StatusCode != http.StatusOK {
		test.Fatalf("GET /state failed: %v %v", stateResp, err)
	}
	var state State
	if err := json.UnmarshalRead(stateResp.Body, &state); err != nil {
		test.Fatal(err)
	}
	stateResp.Body.Close()
	if len(state.Scenes) != 4 || len(state.Anchors) != 3 {
		test.Errorf("GET /state returned %d scenes, %d anchors", len(state.Scenes), len(state.Anchors))
	}

	shotResp, err := http.Post(server.URL+"/shot", "application/json", strings.NewReader(`{"at":"intro_blue"}`))
	if err != nil || shotResp.StatusCode != http.StatusOK {
		test.Fatalf("POST /shot failed: %v %v", shotResp, err)
	}
	reportHeader := shotResp.Header.Get("X-Moviefilm-Report")
	shotBytes, _ := io.ReadAll(shotResp.Body)
	shotResp.Body.Close()
	if !isBlue(colorAt(test, shotBytes, 500, 100)) {
		test.Errorf("POST /shot intro_blue was not blue")
	}
	decodedReport, err := base64.StdEncoding.DecodeString(reportHeader)
	if err != nil {
		test.Fatalf("invalid X-Moviefilm-Report header: %v", err)
	}
	var report stage.AuditReport
	if err := json.Unmarshal(decodedReport, &report); err != nil || report.Stage.Width != 640 {
		test.Errorf("decoded audit report was %+v (%v)", report, err)
	}

	gotoResp, err := http.Post(server.URL+"/goto", "application/json", strings.NewReader(`{"at":"click_scene"}`))
	if err != nil || gotoResp.StatusCode != http.StatusOK {
		test.Fatalf("POST /goto failed: %v %v", gotoResp, err)
	}
	gotoResp.Body.Close()

	beforeInspect, err := http.Post(server.URL+"/inspect", "application/json", strings.NewReader(`{"in":"app","js":"document.querySelectorAll('#done').length"}`))
	if err != nil || beforeInspect.StatusCode != http.StatusOK {
		test.Fatalf("POST /inspect before failed: %v %v", beforeInspect, err)
	}
	var beforeData map[string]any
	if err := json.UnmarshalRead(beforeInspect.Body, &beforeData); err != nil {
		test.Fatal(err)
	}
	beforeInspect.Body.Close()

	actResp, err := http.Post(server.URL+"/act", "application/json", strings.NewReader(`{"do":"{click: '#go'}"}`))
	if err != nil || actResp.StatusCode != http.StatusOK {
		test.Fatalf("POST /act failed: %v %v", actResp, err)
	}
	actResp.Body.Close()

	inspectResp, err := http.Post(server.URL+"/inspect", "application/json", strings.NewReader(`{"in":"app","js":"document.querySelectorAll('#done').length"}`))
	if err != nil || inspectResp.StatusCode != http.StatusOK {
		test.Fatalf("POST /inspect failed: %v %v", inspectResp, err)
	}
	var inspected map[string]any
	if err := json.UnmarshalRead(inspectResp.Body, &inspected); err != nil {
		test.Fatal(err)
	}
	inspectResp.Body.Close()
	if fmt.Sprint(inspected["result"]) == fmt.Sprint(beforeData["result"]) {
		test.Errorf("POST /act click did not increment #done count: before=%v after=%v", beforeData["result"], inspected["result"])
	}

	formGotoResp, err := http.Post(server.URL+"/goto", "application/x-www-form-urlencoded", strings.NewReader("at=intro&play=true"))
	if err != nil || formGotoResp.StatusCode != http.StatusOK {
		test.Fatalf("form POST /goto failed: %v %v", formGotoResp, err)
	}
	formGotoResp.Body.Close()
	if opened.studio.session.clock.paused() {
		test.Errorf("form POST /goto with play=true left clock paused")
	}
}

func TestStudioLockDiscoveryFindsLiveServerAndCleansStaleLocks(test *testing.T) {
	dir := test.TempDir()
	scriptPath := filepath.Join(dir, "script.jaml")
	writeStudioFile(test, scriptPath, "")

	pingServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/state" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	test.Cleanup(pingServer.Close)

	cleanup, err := WriteLock(scriptPath, pingServer.URL)
	if err != nil {
		test.Fatal(err)
	}
	url, ok := FindLiveStudio(test.Context(), scriptPath)
	if !ok || url != pingServer.URL {
		test.Fatalf("expected live studio %s, got %q (%v)", pingServer.URL, url, ok)
	}

	pingServer.Close()
	if _, ok := FindLiveStudio(test.Context(), scriptPath); ok {
		test.Errorf("dead studio server should not be reported live")
	}
	lockPath, _ := LockPath(scriptPath)
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		test.Errorf("stale studio lock file was not removed")
	}
	cleanup()
}

func TestStudioStateAndActUsePeekAuditSoShotStrictStillReportsConsoleAndPageErrors(test *testing.T) {
	const boomPage = `<!doctype html><meta charset="utf-8"><button id="boom" style="position:absolute;left:100px;top:100px;width:100px;height:40px">boom</button><script>
document.getElementById("boom").addEventListener("click", () => {
  console.error("act-boom");
  setTimeout(() => { throw new Error("async-boom"); }, 30);
});
</script>`
	const boomScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: boom_scene
      layers:
        - name: app
          browser:
            url: ${config.app}
            ready: "#boom"
      steps:
        - say: "Ready."
`
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		io.WriteString(response, boomPage)
	}))
	test.Cleanup(app.Close)
	work := test.TempDir()
	path := filepath.Join(work, "script.jaml")
	writeStudioFile(test, path, fmt.Sprintf(boomScript, app.URL))

	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	opened, err := Open(ctx, Opening{ScriptPath: path, Provide: func(ctx context.Context, loaded script.Script) context.Context {
		return ioc.WithProvided(ctx, loaded,
			ioc.As[speech.VoiceSynthesizer](speech.Silent{}),
			ioc.As[sound.Synthesizer](sound.Silent{}),
			ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()),
		)
	}})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { opened.Close() })
	if problem := opened.State().Problem; problem != "" {
		test.Fatal(problem)
	}
	opened.Settle(ctx)

	handler, err := opened.Handler()
	if err != nil {
		test.Fatal(err)
	}
	server := httptest.NewServer(handler)
	test.Cleanup(server.Close)

	actResp, err := http.Post(server.URL+"/act", "application/json", strings.NewReader(`{"do":"{click: '#boom'}"}`))
	if err != nil || actResp.StatusCode != http.StatusOK {
		test.Fatalf("POST /act failed: %v %v", actResp, err)
	}
	actResp.Body.Close()

	deadline := time.Now().Add(3 * time.Second)
	for {
		peeked, peekErr := opened.PeekAudit(ctx)
		if peekErr != nil {
			test.Fatal(peekErr)
		}
		if len(peeked.ConsoleErrors) > 0 && len(peeked.PageErrors) > 0 {
			break
		}
		if time.Now().After(deadline) {
			test.Fatalf("timed out waiting for console and page errors; peeked=%+v", peeked)
		}
		time.Sleep(20 * time.Millisecond)
	}

	stateResp, err := http.Get(server.URL + "/state")
	if err != nil || stateResp.StatusCode != http.StatusOK {
		test.Fatalf("GET /state failed: %v %v", stateResp, err)
	}
	stateResp.Body.Close()

	shotResp, err := http.Post(server.URL+"/shot", "application/json", strings.NewReader(`{"at":"here","strict":true}`))
	if err != nil || shotResp.StatusCode != http.StatusOK {
		test.Fatalf("POST /shot failed: %v %v", shotResp, err)
	}
	reportHeader := shotResp.Header.Get("X-Moviefilm-Report")
	shotResp.Body.Close()

	decodedReport, err := base64.StdEncoding.DecodeString(reportHeader)
	if err != nil {
		test.Fatalf("invalid X-Moviefilm-Report header: %v", err)
	}
	var report stage.AuditReport
	if err := json.Unmarshal(decodedReport, &report); err != nil {
		test.Fatalf("decoding X-Moviefilm-Report: %v", err)
	}
	hasConsole := slices.ContainsFunc(report.ConsoleErrors, func(line string) bool { return strings.Contains(line, "act-boom") })
	hasPage := slices.ContainsFunc(report.PageErrors, func(line string) bool { return strings.Contains(line, "async-boom") })
	if !hasConsole || !hasPage {
		test.Fatalf("POST /shot after /act and /state lost errors: console=%v page=%v", report.ConsoleErrors, report.PageErrors)
	}
	if report.HardError() == nil {
		test.Fatalf("expected HardError() != nil for uncaught page error, got nil (report=%+v)", report)
	}
	if report.WarningError() == nil {
		test.Fatalf("expected WarningError() != nil for console.error, got nil (report=%+v)", report)
	}
}
