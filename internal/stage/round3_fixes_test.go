package stage

import (
	"bytes"
	"fmt"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

func decodeColorAt(test *testing.T, encoded []byte, x int, y int) color.RGBA {
	test.Helper()
	decoded, err := jpeg.Decode(bytes.NewReader(encoded))
	if err != nil {
		test.Fatalf("decoding shot: %v", err)
	}
	return color.RGBAModel.Convert(decoded.At(x, y)).(color.RGBA)
}

func TestCaptureVirtualPointAtAnchorDoesNotRunSubsequentSameTimestampSteps(test *testing.T) {
	files := map[string]string{
		"mfs/swatch.tsx": `
export function Swatch({ state }: { state: string }) {
  const color = state === "blue" ? "#0000ff" : state === "green" ? "#00ff00" : "#ff0000";
  return <div style={{ width: "100%", height: "100%", background: color }}>{state}</div>;
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  swatch:
    jsx: mfs/swatch.tsx
    states: [red, blue, green]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: anchor_boundary
      layers:
        - name: card
          template: swatch
          state: red
      steps:
        - layer: {name: card, state: blue}
        - anchor: mid
        - layer: {name: card, state: green}
        - wait: 100ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	fullPlan, err := film.PlanRange(opened.ctx, nil)
	if err != nil {
		test.Fatal(err)
	}
	point, err := script.ParsePoint("mid")
	if err != nil {
		test.Fatal(err)
	}
	located, err := film.LocatePoint(fullPlan.Scenes, point)
	if err != nil {
		test.Fatal(err)
	}
	target := fullPlan.Scenes[located.SceneIndex].ScenePlay
	target.From = located.Position
	target.FromOffset = located.Offset

	shot, report, err := opened.stage.CaptureVirtualPoint(opened.ctx, nil, target)
	if err != nil {
		test.Fatal(err)
	}
	if err := report.HardError(); err != nil {
		test.Fatalf("unexpected audit error: %v", err)
	}
	seen := decodeColorAt(test, shot, 320, 180)
	if !isBlue(seen) {
		test.Errorf("CaptureVirtualPoint at anchor mid saw %v, want blue (pre-anchor state)", seen)
	}
}

func TestSelectorAwaitReadyWithStopAtDoesNotOvershootFastVirtualClock(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		if request.URL.Path == "/later" {
			fmt.Fprint(response, `<!doctype html><meta charset="utf-8"><body><div id="ready">ready</div><script>
setTimeout(() => {
  const element = document.createElement("div");
  element.id = "later";
  element.textContent = "later";
  document.body.appendChild(element);
}, 500);
</script></body>`)
			return
		}
		fmt.Fprint(response, `<!doctype html><meta charset="utf-8"><body><div id="ready">ready</div></body>`)
	}))
	test.Cleanup(server.Close)

	scriptBody := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: later_scene
      layers:
        - name: app
          browser:
            url: ${config.app + "/later"}
            ready: "#ready"
      steps:
        - wait: {duration: 500ms, ready: "#later"}
    - id: never_scene
      layers:
        - name: app
          browser:
            url: ${config.app + "/never"}
            ready: "#ready"
      steps:
        - wait: {duration: 500ms, ready: "#never-appears"}
`, server.URL)

	opened, _ := openInlineStage(test, scriptBody, nil)

	laterPlan := opened.plan(test, 0)
	stopPos := film.Position{Stretch: 0, Step: 0}
	stopOffset := 120 * time.Millisecond
	laterPlan.To = &stopPos
	laterPlan.ToOffset = &stopOffset
	laterPlan.IncludeAtStop = true
	laterPlayed, err := opened.stage.filmPerformance(opened.ctx, laterPlan, nil, true)
	if err != nil {
		test.Fatal(err)
	}
	if laterPlayed.Length > 200*time.Millisecond {
		test.Errorf("later selector AwaitReady overshot virtual stopAt: played.Length=%s, want <= 200ms", laterPlayed.Length)
	}
	laterPresent, err := opened.stage.Evaluate(InApp, `document.getElementById("later") !== null`)
	if err != nil {
		test.Fatal(err)
	}
	if laterPresent != false {
		test.Errorf("expected #later not yet inserted at stopAt=120ms, got present=%v", laterPresent)
	}

	neverPlan := opened.plan(test, 1)
	neverPlan.To = &stopPos
	neverPlan.ToOffset = &stopOffset
	neverPlan.IncludeAtStop = true
	neverPlayed, err := opened.stage.filmPerformance(opened.ctx, neverPlan, nil, true)
	if err != nil {
		test.Fatal(err)
	}
	if neverPlayed.Length > 200*time.Millisecond {
		test.Errorf("never selector AwaitReady overshot virtual stopAt: played.Length=%s, want <= 200ms", neverPlayed.Length)
	}

	chosenRange, err := script.ParseRange("start..120ms")
	if err != nil {
		test.Fatal(err)
	}
	plannedRange, err := film.PlanRange(opened.ctx, &chosenRange)
	if err != nil {
		test.Fatal(err)
	}
	frames, report, err := opened.stage.CaptureVirtualRange(opened.ctx, plannedRange, 40*time.Millisecond)
	if err != nil {
		test.Fatal(err)
	}
	if err := report.HardError(); err != nil {
		test.Fatalf("unexpected range audit error: %v", err)
	}
	if len(frames) == 0 {
		test.Fatalf("expected sampled frames from CaptureVirtualRange")
	}
	if lastAt := frames[len(frames)-1].At; lastAt > 200*time.Millisecond {
		test.Errorf("CaptureVirtualRange start..120ms overshot: last frame at %s, want <= 200ms", lastAt)
	}
	rangeLaterPresent, err := opened.stage.Evaluate(InApp, `document.getElementById("later") !== null`)
	if err != nil {
		test.Fatal(err)
	}
	if rangeLaterPresent != false {
		test.Errorf("expected #later absent after CaptureVirtualRange start..120ms, got %v", rangeLaterPresent)
	}
}

func TestCaptureVirtualPointFreezesPageClockAcrossShotAndAudit(test *testing.T) {
	files := map[string]string{
		"mfs/flipper.tsx": `
import { useEffect, useState } from "react";
export function Flipper({ state }: { state: string }) {
  const [phase, setPhase] = useState("before");
  useEffect(() => {
    if (state !== "armed") return;
    setPhase("before");
    const timer = window.setTimeout(() => setPhase("after"), 120);
    return () => window.clearTimeout(timer);
  }, [state]);
  const color = phase === "after" ? "#00ff00" : "#ff0000";
  return (
    <div id="flip-target" data-phase={phase} style={{ width: "100%", height: "100%", background: color }}>
      {phase}
    </div>
  );
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  flipper:
    jsx: mfs/flipper.tsx
    states: [idle, armed]

moviefilm:
  size: {width: 640, height: 360}
  fps: 60
  captions: {burn: false, file: false}
  scenes:
    - id: freeze_clock
      layers:
        - name: card
          template: flipper
          state: idle
      steps:
        - layer: {name: card, state: armed}
        - wait: 500ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	target := opened.plan(test, 0)
	target.From = film.Position{Stretch: 0, Step: 0}
	target.FromOffset = 40 * time.Millisecond

	shot, report, err := opened.stage.CaptureVirtualPoint(opened.ctx, nil, target)
	if err != nil {
		test.Fatal(err)
	}
	if err := report.HardError(); err != nil {
		test.Fatalf("unexpected audit error: %v", err)
	}
	if opened.stage.areClocksHeld() {
		test.Errorf("page clocks remained held after CaptureVirtualPoint")
	}
	phase, err := opened.stage.Evaluate(OnStage, `document.getElementById("flip-target")?.dataset?.phase`)
	if err != nil {
		test.Fatal(err)
	}
	if phase != "before" {
		test.Errorf("expected data-phase to stay before across Shot and Audit, got %v", phase)
	}
	seen := decodeColorAt(test, shot, 320, 180)
	if !isRed(seen) {
		test.Errorf("CaptureVirtualPoint at 40ms saw %v, want red", seen)
	}
}

func TestTemplateTransitionStartsAtFrameZeroAfterSlowSetScene(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		time.Sleep(250 * time.Millisecond)
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, `<!doctype html><meta charset="utf-8"><style>html,body{margin:0;width:100%;height:100%;background:#ffff00}</style><div id="ready">yellow</div>`)
	}))
	test.Cleanup(server.Close)

	files := map[string]string{
		"mfs/swatch.tsx": `
export function Swatch({ state }: { state: string }) {
  const color = state === "blue" ? "#0000ff" : "#ffff00";
  return <div style={{ width: "100%", height: "100%", background: color }}>{state}</div>;
}
`,
		"mfs/fade.tsx": `
export function Fade({ previous, duration }: { previous?: string; duration?: number }) {
  const length = duration ?? 200;
  return (
    <div style={{ width: "100%", height: "100%" }}>
      <style>{` + "`@keyframes mfFadeOut { from { opacity: 1; } to { opacity: 0; } }`" + `}</style>
      {previous ? (
        <img
          src={previous}
          style={{ width: "100%", height: "100%", display: "block", animation: ` + "`mfFadeOut ${length}ms linear forwards`" + ` }}
        />
      ) : null}
    </div>
  );
}
`,
	}

	scriptBody := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  swatch:
    jsx: mfs/swatch.tsx
    states: [blue, yellow]
  fade:
    jsx: mfs/fade.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: blue_scene
      layers:
        - name: bg
          template: swatch
          state: blue
      steps:
        - wait: 60ms
    - id: yellow_scene
      transition: {template: fade, duration: 200ms}
      layers:
        - name: app
          browser:
            url: ${config.app + "/slow-yellow"}
            ready: "#ready"
      steps:
        - wait: 350ms
`, server.URL)

	opened, _ := openInlineStage(test, scriptBody, files)

	firstScene, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	secondPlan := opened.plan(test, 1)
	secondPlan.OpensOn = firstScene.played.Closing
	secondScene, err := opened.play(secondPlan)
	if err != nil {
		test.Fatal(err)
	}

	firstColor := secondScene.recorded.colorAt(test, 0, 320, 180)
	if !isBlue(firstColor) {
		test.Errorf("template transition frame 0 after 250ms setScene was %v, want blue", firstColor)
	}
	var blues []uint8
	for frame := range 6 {
		blues = append(blues, secondScene.recorded.colorAt(test, frame, 320, 180).B)
	}
	for frame := 1; frame < len(blues); frame++ {
		if blues[frame] >= blues[frame-1] {
			test.Errorf("template transition blue channel did not fade monotonically from frame 0: %v", blues)
			break
		}
	}
	lastColor := secondScene.recorded.colorAt(test, -1, 320, 180)
	if !isYellow(lastColor) {
		test.Errorf("template transition final frame was %v, want yellow", lastColor)
	}
}

func TestScenePopoverAnchoredToOverlayMountsSuccessfully(test *testing.T) {
	files := map[string]string{
		"mfs/chrome.tsx": `
export function Chrome() {
  return (
    <div style={{ width: "100%", height: "100%", position: "relative" }}>
      <div id="overlay-anchor" style={{ position: "absolute", left: 40, top: 30, width: 120, height: 40, background: "#0000ff", color: "#fff" }}>
        header
      </div>
    </div>
  );
}
`,
		"mfs/tip.tsx": `
export function Tip() {
  return <div id="scene-tip" style={{ width: "100%", height: "100%", background: "#00ff00", color: "#000" }}>tip</div>;
}
`,
		"mfs/bg.tsx": `
export function Background() {
  return <div style={{ width: "100%", height: "100%", background: "#222222" }} />;
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  chrome: {jsx: mfs/chrome.tsx}
  tip: {jsx: mfs/tip.tsx}
  bg: {jsx: mfs/bg.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  overlays:
    - name: header
      template: chrome
  scenes:
    - id: popover_on_overlay
      layers:
        - name: bg
          template: bg
        - name: tip
          template: tip
          place:
            popover:
              of: "header #overlay-anchor"
              side: below
            size: {width: 140, height: 50}
      steps:
        - wait: 80ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	filmed, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatalf("PlayScene with scene popover anchored to overlay failed: %v", err)
	}
	if len(filmed.recorded.frames) == 0 {
		test.Fatalf("expected recorded frames")
	}
	tipTop, err := opened.stage.Evaluate(OnStage, `Math.round(document.getElementById("moviefilm-layer-tip").getBoundingClientRect().top)`)
	if err != nil {
		test.Fatal(err)
	}
	if top, ok := tipTop.(int); !ok || top < 70 {
		test.Errorf("expected popover tip mounted below overlay anchor (top >= 70), got %v (%T)", tipTop, tipTop)
	}
	if seen := filmed.recorded.colorAt(test, -1, 100, 100); !isGreen(seen) {
		test.Errorf("expected green popover tip below overlay anchor, got %v", seen)
	}
}
