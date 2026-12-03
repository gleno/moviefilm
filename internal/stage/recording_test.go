package stage

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gleno/moviefilm/internal/film"
)

const tapedScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  window: {jsx: mfs/window.tsx}
  swatch: {jsx: mfs/swatch.tsx, states: [red, blue]}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: slides
      layers:
        - name: card
          template: swatch
          state: red
      steps:
        - wait: 500ms
        - layer: {name: card, state: blue}
        - wait: 500ms
    - id: demo
      layers:
        - name: frame
          template: window
        - name: app
          browser:
            url: ${config.app}
            ready: "#shown"
          in: "frame #viewport"
        - name: cover
          template: swatch
          state: blue
          place: {size: {width: 100, height: 60}, x: 270, y: 150, of: top left}
      steps:
        - wait: 400ms
`

func TestATapedSceneRecordsItsStageCallsAtTheirFilmTimesAndCapturesClosingOnlyWhenAsked(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, `<!doctype html><style>html, body { margin: 0; height: 100%; background: #00ff00 }</style><p id="shown">.</p>`)
	}))
	test.Cleanup(server.Close)
	opened, _ := openInlineStage(test, fmt.Sprintf(tapedScript, server.URL), map[string]string{
		"mfs/window.tsx": `export function Window() { return <div style={{ position: "absolute", inset: 0, background: "#ff0000" }}><div id="viewport" style={{ position: "absolute", inset: 100 }} /></div>; }`,
		"mfs/swatch.tsx": `export function Swatch({ state }: { state: string }) { return <div style={{ position: "absolute", inset: 0, background: state === "blue" ? "#0000ff" : "#ff0000" }} />; }`,
	})

	slides, err := film.PlanScene(opened.ctx, 0, opened.loaded.Moviefilm.Scenes[0])
	if err != nil {
		test.Fatal(err)
	}
	slides.ScenePlay.Taped = true
	slides.ScenePlay.CaptureClosing = true
	played, err := opened.stage.PlayScene(opened.ctx, slides.ScenePlay, nil)
	if err != nil {
		test.Fatal(err)
	}
	if played.Cassette != nil {
		test.Errorf("a scene without a browser layer got a cassette %v", played.Cassette)
	}
	if len(played.Closing) == 0 {
		test.Errorf("CaptureClosing=true did not capture a closing frame")
	}
	var mounts []time.Duration
	for _, taped := range played.Tape {
		if taped.Call == "measureInLayer" || taped.Call == "audit" || taped.Call == "raiseApp" {
			test.Errorf("a read-only call was taped: %s", taped.Call)
		}
		if taped.Call == "mountLayer" && taped.Arguments[0] == "card" {
			mounts = append(mounts, taped.At)
		}
	}
	if len(mounts) != 2 || mounts[0] != 0 || mounts[1] < 450*time.Millisecond || mounts[1] > 600*time.Millisecond {
		test.Errorf("the card was mounted at %v, expected at 0s and about 500ms", mounts)
	}
	if !slices.IsSortedFunc(played.Tape, func(left film.TapedCall, right film.TapedCall) int { return int(left.At - right.At) }) {
		test.Errorf("the tape is out of order: %v", played.Tape)
	}

	slidesNoClosing := slides
	slidesNoClosing.ScenePlay.Taped = true
	slidesNoClosing.ScenePlay.CaptureClosing = false
	playedNoClosing, err := opened.stage.PlayScene(opened.ctx, slidesNoClosing.ScenePlay, nil)
	if err != nil {
		test.Fatal(err)
	}
	if len(playedNoClosing.Closing) != 0 {
		test.Errorf("CaptureClosing=false unexpectedly captured %d closing bytes", len(playedNoClosing.Closing))
	}
	if opened.stage.recordingNow() != nil {
		test.Errorf("the stage is still recording after the scene")
	}
}

func TestPlaybackScriptsCarryTheClockAndTheTemplates(test *testing.T) {
	opened, _ := openInlineStage(test, `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}
templates:
  swatch: {jsx: mfs/swatch.tsx}
moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  scenes:
    - id: one
      layers: [{name: card, template: swatch}]
      steps: [{wait: 100ms}]
`, map[string]string{"mfs/swatch.tsx": `export function Swatch() { return <div id="unmistakable-swatch" />; }`})
	scripts, err := PlaybackScriptsOf(opened.ctx, opened.loaded)
	if err != nil {
		test.Fatal(err)
	}
	if !strings.Contains(scripts.Clock, "moviefilmClock") || !strings.Contains(scripts.Bundle, "unmistakable-swatch") {
		test.Errorf("the playback scripts miss the clock or the templates")
	}
	if strings.Contains(scripts.Bundle, "raiseApp") {
		test.Errorf("obsolete raiseApp still present in stage runtime bundle")
	}
}

func TestDomCassetteCapturesTypingMutationsAssetsCssomScrollAndMidSceneNavigation(test *testing.T) {
	// 1x1 red PNG
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
		0xde, 0x00, 0x00, 0x00, 0x0c, 0x49, 0x44, 0x41, 0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d, 0xb0, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e,
		0x44, 0xae, 0x42, 0x60, 0x82,
	}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/assets/logo.png":
			response.Header().Set("Content-Type", "image/png")
			_, _ = response.Write(pngBytes)
		case "/assets/theme.css":
			response.Header().Set("Content-Type", "text/css")
			fmt.Fprint(response, `@import "./imported.css"; body { background-image: url("./logo.png"); } button:hover { color: red; } input:focus { outline: 2px solid blue; }`)
		case "/assets/imported.css":
			response.Header().Set("Content-Type", "text/css")
			fmt.Fprint(response, `.imported-rule { font-weight: 700; }`)
		case "/page2":
			response.Header().Set("Content-Type", "text/html")
			fmt.Fprint(response, `<!doctype html><html><body><h2 id="second">Page Two</h2></body></html>`)
		default:
			response.Header().Set("Content-Type", "text/html")
			fmt.Fprint(response, `<!doctype html>
<html>
<head>
  <link rel="stylesheet" href="/assets/theme.css">
  <style id="dyn"></style>
</head>
<body>
  <img id="logo" src="/assets/logo.png" width="10" height="10">
  <input id="name" placeholder="Your name">
  <button id="greet" onclick="window.__clicked=true">Greet</button>
  <div id="answer"></div>
  <canvas id="art" width="20" height="20"></canvas>
  <div style="height: 1200px"></div>
  <div id="bottom">Bottom</div>
  <script>
    const adopted = new CSSStyleSheet();
    adopted.replaceSync('.adopted-box { border: 1px solid green; }');
    document.adoptedStyleSheets = [adopted];
    const dynSheet = document.getElementById("dyn").sheet;
    document.getElementById("greet").addEventListener("click", () => {
      const name = document.getElementById("name").value;
      document.getElementById("answer").innerHTML = '<p id="greeting">Hello, ' + name + '!</p>';
      dynSheet.insertRule('#greeting { color: purple; }', 0);
      const ctx = document.getElementById("art").getContext("2d");
      ctx.fillStyle = "#ff0000";
      ctx.fillRect(0, 0, 20, 20);
    });
  </script>
</body>
</html>`)
		}
	}))
	test.Cleanup(server.Close)

	scriptText := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  window: {jsx: mfs/window.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: demo
      layers:
        - name: frame
          template: window
        - name: app
          browser:
            url: ${config.app + "/"}
            ready: "#name"
          in: "frame #viewport"
      steps:
        - click: "#name"
        - type: "Ada"
        - click: "#greet"
        - wait: {duration: 200ms, ready: "#greeting"}
        - scroll: "#bottom"
        - wait: 100ms
        - open: {url: "${config.app + '/page2'}", ready: "#second"}
        - wait: 100ms
`, server.URL)

	opened, _ := openInlineStage(test, scriptText, map[string]string{
		"mfs/window.tsx": `export function Window() { return <div style={{ position: "absolute", inset: 0, background: "#222" }}><div id="viewport" style={{ position: "absolute", inset: 20 }} /></div>; }`,
	})
	planned, err := film.PlanScene(opened.ctx, 0, opened.loaded.Moviefilm.Scenes[0])
	if err != nil {
		test.Fatal(err)
	}
	planned.ScenePlay.Taped = true
	played, err := opened.stage.PlayScene(opened.ctx, planned.ScenePlay, nil)
	if err != nil {
		test.Fatal(err)
	}
	if played.Cassette == nil {
		test.Fatalf("expected a DOM cassette for browser scene")
	}
	encoded, err := json.Marshal(played.Cassette)
	if err != nil {
		test.Fatal(err)
	}
	raw := string(encoded)

	var snapshots, inputs, mutations, scrolls, cssEvents, canvases, states int
	for _, ev := range played.Cassette.Events {
		switch ev.Kind {
		case "snapshot":
			snapshots++
		case "input":
			inputs++
		case "mutation":
			mutations++
		case "scroll":
			scrolls++
		case "css":
			cssEvents++
		case "canvas":
			canvases++
		case "state":
			states++
		}
	}
	if snapshots != 2 {
		test.Errorf("snapshots = %d, want 2 (initial + mid-scene goto /page2)", snapshots)
	}
	if inputs < 3 {
		test.Errorf("inputs = %d, want >= 3 for typing 'Ada'", inputs)
	}
	if mutations < 1 {
		test.Errorf("mutations = %d, want >= 1 for #greeting insertion", mutations)
	}
	if scrolls < 1 {
		test.Errorf("scrolls = %d, want >= 1 for scroll_to #bottom", scrolls)
	}
	if cssEvents < 1 {
		test.Errorf("cssEvents = %d, want >= 1 for dynamic insertRule", cssEvents)
	}
	if canvases < 1 {
		test.Errorf("canvases = %d, want >= 1 for canvas draw", canvases)
	}
	if states < 1 {
		test.Errorf("states = %d, want >= 1 for focus/hover/active", states)
	}
	if !strings.Contains(raw, "Hello, Ada!") {
		test.Errorf("cassette missing mutated greeting text")
	}
	if !strings.Contains(raw, "Page Two") {
		test.Errorf("cassette missing second page snapshot")
	}
	if !strings.Contains(raw, ".mf-hover") || !strings.Contains(raw, ".mf-focus") {
		test.Errorf("cassette CSS missing augmented .mf-hover / .mf-focus selectors")
	}
	if !strings.Contains(raw, ".imported-rule") || !strings.Contains(raw, ".adopted-box") {
		test.Errorf("cassette missing @import or adoptedStyleSheets CSS")
	}
	if strings.Contains(raw, `"tag":"script"`) || strings.Contains(raw, `"onclick"`) {
		test.Errorf("cassette failed to strip script tags or inline onclick handlers")
	}
	if len(played.Cassette.Assets) != 1 {
		test.Errorf("assets = %d, want 1 deduplicated PNG asset", len(played.Cassette.Assets))
	}
	if !strings.Contains(raw, "mf-asset://") || strings.Contains(raw, "/assets/logo.png") {
		test.Errorf("asset URLs were not rewritten to mf-asset://")
	}
}

func TestDomCassetteCapturesCrossOriginStylesheetAndImageAssets(test *testing.T) {
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
		0xde, 0x00, 0x00, 0x00, 0x0c, 0x49, 0x44, 0x41, 0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d, 0xb0, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e,
		0x44, 0xae, 0x42, 0x60, 0x82,
	}
	cdn := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/cdn.css":
			response.Header().Set("Content-Type", "text/css")
			fmt.Fprint(response, `.hero:hover { background-image: url("./pic.png"); }`)
		case "/pic.png":
			response.Header().Set("Content-Type", "image/png")
			_, _ = response.Write(pngBytes)
		}
	}))
	test.Cleanup(cdn.Close)
	appServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(response, `<!doctype html><html><head><link rel="stylesheet" href="%s/cdn.css"></head><body><div id="ok" class="hero">Hi</div></body></html>`, cdn.URL)
	}))
	test.Cleanup(appServer.Close)

	opened, _ := openInlineStage(test, fmt.Sprintf(`
config:
  app: %s
voices:
  mascot: {provider: silent, model: none, id: none, default: true}
templates:
  window: {jsx: mfs/window.tsx}
moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: cdn
      layers:
        - name: frame
          template: window
        - name: app
          browser: {url: "${config.app}", ready: "#ok"}
          in: "frame #viewport"
      steps:
        - wait: 150ms
`, appServer.URL), map[string]string{
		"mfs/window.tsx": `export function Window() { return <div style={{ position: "absolute", inset: 0, background: "#111" }}><div id="viewport" style={{ position: "absolute", inset: 20 }} /></div>; }`,
	})
	planned, err := film.PlanScene(opened.ctx, 0, opened.loaded.Moviefilm.Scenes[0])
	if err != nil {
		test.Fatal(err)
	}
	planned.ScenePlay.Taped = true
	played, err := opened.stage.PlayScene(opened.ctx, planned.ScenePlay, nil)
	if err != nil {
		test.Fatal(err)
	}
	if played.Cassette == nil {
		test.Fatalf("expected cassette")
	}
	encoded, _ := json.Marshal(played.Cassette)
	raw := string(encoded)
	if !strings.Contains(raw, ".hero.mf-hover") {
		test.Errorf("cross-origin stylesheet did not inline and augment :hover selector:\n%s", raw)
	}
	if strings.Contains(raw, cdn.URL) || strings.Contains(raw, "data-mf-link-css") {
		test.Errorf("cross-origin stylesheet URL leaked into cassette:\n%s", raw)
	}
	if len(played.Cassette.Assets) != 1 || !strings.Contains(raw, "mf-asset://") {
		test.Errorf("cross-origin image asset was not captured and rewritten: assets=%d", len(played.Cassette.Assets))
	}
}

func TestAugmentCssPseudoSelectorsPreservesFocusWithin(test *testing.T) {
	in := `a:hover, input:focus-within, button:focus-visible { color: red; } @media (min-width: 1px) { .x:active { opacity: 0.5; } }`
	got := augmentCssPseudoSelectors(in)
	if !strings.Contains(got, "a.mf-hover") || !strings.Contains(got, "button.mf-focus-visible") || !strings.Contains(got, ".x.mf-active") {
		test.Fatalf("missing augmented selectors in %q", got)
	}
	if strings.Contains(got, ".mf-focus-within") || strings.Contains(got, "input.mf-focus") {
		test.Fatalf("falsely rewrote :focus-within in %q", got)
	}
}
