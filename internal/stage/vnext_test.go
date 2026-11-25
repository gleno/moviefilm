package stage

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

func writeFile(test *testing.T, path string, body string) {
	test.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		test.Fatal(err)
	}
}

func openInlineStage(test *testing.T, scriptBody string, files map[string]string) (_Opened, string) {
	test.Helper()
	dir := test.TempDir()
	for name, content := range files {
		writeFile(test, filepath.Join(dir, name), content)
	}
	scriptPath := filepath.Join(dir, "script.jaml")
	writeFile(test, scriptPath, scriptBody)
	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	loaded, err := script.Load(ctx, scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	ctx = ioc.WithProvided(ctx, loaded, ioc.As[speech.VoiceSynthesizer](speech.Silent{}), ioc.As[sound.Synthesizer](sound.Silent{}))
	stage, err := Open(ctx)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { stage.Close() })
	return _Opened{ctx: ctx, loaded: loaded, stage: stage}, dir
}

func TestOverridablePointerAndCustomCaptionRenderOnStage(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, pages+`<button id="go"></button>`)
	}))
	test.Cleanup(server.Close)

	files := map[string]string{
		"mfs/hand.tsx": `
export function Hand({ at, args }: { at?: { x: number; y: number; width: number; height: number }; args: { color?: string } }) {
  const x = at ? at.x + at.width / 2 : 0;
  const y = at ? at.y + at.height / 2 : 0;
  return <div style={{ position: "absolute", left: x - 15, top: y - 15, width: 30, height: 30, background: args.color || "#ff00ff" }} />;
}
`,
		"mfs/caption.tsx": `
export function CustomCaption({ text }: { text?: string }) {
  if (!text) return null;
  return <div style={{ position: "absolute", left: 20, top: 20, width: 200, height: 40, background: "#0000ff", color: "#fff" }}>{text}</div>;
}
`,
	}

	scriptBody := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  hand:
    jsx: mfs/hand.tsx
    args:
      color: string?
  caption:
    jsx: mfs/caption.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: true, file: false, template: caption}
  overlays:
    - name: pointer
      template: hand
      args: {color: "#ff00ff"}
      show: false
  scenes:
    - id: filmwide
      layers:
        - name: app
          browser:
            url: ${config.app + "/page"}
            ready: "#go"
      steps:
        - layer: {name: pointer, show: true, at: "app #go"}
        - say: "Custom caption and pointer."
    - id: overridden
      layers:
        - keep: app
        - name: pointer
          template: hand
          args: {color: "#00ff00"}
          show: false
      steps:
        - layer: {name: pointer, show: true, at: "app #go"}
        - say: "Green pointer."
`, server.URL)

	opened, _ := openInlineStage(test, scriptBody, files)

	first, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	if seen := first.recorded.colorAt(test, -1, 250, 220); !isMagenta(seen) {
		test.Errorf("film-wide pointer override at button center is %v, not magenta", seen)
	}
	if !first.recorded.hasFrameWith(test, func(frame int) bool { return isBlue(first.recorded.colorAt(test, frame, 60, 40)) }) {
		test.Errorf("custom caption template never painted blue at top-left")
	}

	second, err := opened.play(opened.plan(test, 1))
	if err != nil {
		test.Fatal(err)
	}
	if seen := second.recorded.colorAt(test, -1, 250, 220); !isGreen(seen) {
		test.Errorf("per-scene pointer override at button center is %v, not green", seen)
	}
}

func TestKeepAppPreservesIframeAcrossZReorderAndHotTemplateReload(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, `<!doctype html><meta charset="utf-8"><style>body{margin:0;background:#ffff00}</style><script>window.__token = Math.random();</script><div id="ok">ok</div>`)
	}))
	test.Cleanup(server.Close)

	files := map[string]string{
		"mfs/frame.tsx": `
export function Frame() {
  return (
    <div style={{ width: "100%", height: "100%", background: "#222" }}>
      <div id="viewport" style={{ position: "absolute", left: 80, top: 60, width: 480, height: 240 }} />
    </div>
  );
}
`,
		"mfs/badge.tsx": `
export function Badge() {
  return <div style={{ position: "absolute", left: 20, top: 20, width: 160, height: 100, background: "#ff0000" }}>v1</div>;
}
`,
	}

	scriptBody := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  frame:
    jsx: mfs/frame.tsx
  badge:
    jsx: mfs/badge.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: one
      layers:
        - name: frame
          template: frame
        - name: app
          browser:
            url: ${config.app + "/one"}
            ready: "#ok"
          in: "frame #viewport"
        - name: badge
          template: badge
      steps:
        - wait: 100ms
    - id: two
      layers:
        - keep: frame
        - name: badge
          template: badge
        - keep: app
      steps:
        - wait: 100ms
`, server.URL)

	opened, dir := openInlineStage(test, scriptBody, files)

	first, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	if seen := first.recorded.colorAt(test, -1, 100, 80); !isRed(seen) {
		test.Fatalf("badge above app showed %v, not red", seen)
	}
	tokenBefore, err := opened.stage.Evaluate(InApp, "window.__token")
	if err != nil {
		test.Fatal(err)
	}

	writeFile(test, filepath.Join(dir, "mfs/badge.tsx"), `
export function Badge() {
  return <div style={{ position: "absolute", left: 20, top: 20, width: 160, height: 100, background: "#0000ff" }}>v2</div>;
}
`)
	if _, err := opened.stage.ReloadTemplates(opened.ctx); err != nil {
		test.Fatal(err)
	}
	shotAfterHotReload, err := opened.stage.Shot()
	if err != nil {
		test.Fatal(err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(shotAfterHotReload))
	if err != nil {
		test.Fatal(err)
	}
	r, g, b, _ := decoded.At(100, 80).RGBA()
	if !(b>>8 > 180 && r>>8 < 80 && g>>8 < 80) {
		test.Errorf("after hot template reload badge is (%d,%d,%d), not blue", r>>8, g>>8, b>>8)
	}
	tokenAfterHotReload, err := opened.stage.Evaluate(InApp, "window.__token")
	if err != nil {
		test.Fatal(err)
	}
	if tokenAfterHotReload != tokenBefore {
		test.Errorf("hot template reload reloaded the app iframe (%v != %v)", tokenAfterHotReload, tokenBefore)
	}

	second, err := opened.play(opened.plan(test, 1))
	if err != nil {
		test.Fatal(err)
	}
	tokenAfterReorder, err := opened.stage.Evaluate(InApp, "window.__token")
	if err != nil {
		test.Fatal(err)
	}
	if tokenAfterReorder != tokenBefore {
		test.Errorf("keep: app across z-reorder reloaded the iframe (%v != %v)", tokenAfterReorder, tokenBefore)
	}
	if seen := second.recorded.colorAt(test, -1, 100, 80); !isYellow(seen) {
		test.Errorf("when app sits above badge, (100,80) is %v, not yellow app", seen)
	}
}

func TestPostPaintAuditCatchesHardErrorsAndAllowsFadeInAnimations(test *testing.T) {
	files := map[string]string{
		"mfs/bg.tsx": `
export function Bg() {
  return <div style={{ width: "100%", height: "100%", background: "#222" }}>bg</div>;
}
`,
		"mfs/zero.tsx": `
export function Zero() {
  return <div style={{ width: 0, height: 0 }} />;
}
`,
		"mfs/invisible.tsx": `
export function Invisible() {
  return <div style={{ width: 200, height: 80, background: "#f00", opacity: 0 }}>hidden</div>;
}
`,
		"mfs/fading.tsx": `
export function Fading() {
  return (
    <>
      <style>{"@keyframes fadein { from { opacity: 0 } to { opacity: 1 } }"}</style>
      <div style={{ width: 200, height: 80, background: "#0f0", animation: "fadein 500ms linear forwards" }}>fading</div>
    </>
  );
}
`,
		"mfs/offscreen.tsx": `
export function Offscreen() {
  return <div style={{ position: "absolute", left: 1000, top: 1000, width: 100, height: 40, background: "#f0f" }}>far</div>;
}
`,
		"mfs/brokenimg.tsx": `
export function BrokenImg() {
  return <img src="/does-not-exist.png" width={100} height={100} />;
}
`,
		"mfs/overflow.tsx": `
export function Overflow() {
  return (
    <div style={{ width: "100%", height: "100%", overflow: "hidden", background: "#00f", color: "#fff", fontSize: 32 }}>
      One two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen
    </div>
  );
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  bg: {jsx: mfs/bg.tsx}
  zero: {jsx: mfs/zero.tsx}
  invisible: {jsx: mfs/invisible.tsx}
  fading: {jsx: mfs/fading.tsx}
  offscreen: {jsx: mfs/offscreen.tsx}
  brokenimg: {jsx: mfs/brokenimg.tsx}
  overflow: {jsx: mfs/overflow.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: zero_box
      layers:
        - name: bad
          template: zero
      steps:
        - wait: 50ms
    - id: static_zero
      layers:
        - name: bad
          template: invisible
      steps:
        - wait: 50ms
    - id: fade_in
      layers:
        - name: good
          template: fading
      steps:
        - wait: 50ms
    - id: offscreen_total
      layers:
        - name: bad
          template: offscreen
      steps:
        - wait: 50ms
    - id: occluded
      layers:
        - name: covered
          template: bg
          place: {size: {width: 100, height: 50}, x: 10, y: 10, of: "top left"}
        - name: cover
          template: bg
      steps:
        - wait: 50ms
    - id: broken_image
      layers:
        - name: bad
          template: brokenimg
      steps:
        - wait: 50ms
    - id: overflow_warn
      layers:
        - name: card
          template: overflow
          place: {size: {width: 120, height: 40}, x: 10, y: 10, of: "top left"}
      steps:
        - wait: 50ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	cases := []struct {
		scene int
		code  string
	}{
		{0, "zero-box"},
		{1, "static-opacity-zero"},
		{3, "offscreen-total"},
		{4, "opaque-occlusion"},
		{5, "broken-image"},
	}
	for _, check := range cases {
		_, err := opened.play(opened.plan(test, check.scene))
		if err == nil || !strings.Contains(err.Error(), check.code) {
			test.Errorf("scene %d: expected %q hard error, got %v", check.scene, check.code, err)
		}
	}

	if _, err := opened.play(opened.plan(test, 2)); err != nil {
		test.Errorf("fade-in animation with opacity 0 start should pass, got %v", err)
	}

	nonStrict, err := opened.play(opened.plan(test, 6))
	if err != nil {
		test.Fatalf("non-strict overflow warning should not fail: %v", err)
	}
	if !slices.ContainsFunc(nonStrict.played.Diagnostics, func(d film.Diagnostic) bool { return d.Code == "content-overflow" && d.Severity == "warn" }) {
		test.Errorf("expected content-overflow warning, got %+v", nonStrict.played.Diagnostics)
	}

	strictPlan := opened.plan(test, 6)
	strictPlan.Strict = true
	if _, err := opened.play(strictPlan); err == nil || !strings.Contains(err.Error(), "content-overflow") {
		test.Errorf("strict mode should fail on content-overflow, got %v", err)
	}
}

func TestVirtualClockPointAndRangeCaptureHonorAnchorsAndTransitions(test *testing.T) {
	files := map[string]string{
		"mfs/swatch.tsx": `
export function Swatch({ state }: { state: string }) {
  const color = state === "blue" ? "#0000ff" : state === "green" ? "#00ff00" : "#ff0000";
  return <div style={{ width: "100%", height: "100%", background: color }} />;
}
`,
		"mfs/iris.tsx": `
export function Iris({ previous }: { previous?: string }) {
  return <div style={{ width: "100%", height: "100%", background: "#ff00ff" }}>{previous ? "ok" : ""}</div>;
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
  iris:
    jsx: mfs/iris.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: one
      layers:
        - name: card
          template: swatch
      steps:
        - anchor: intro_start
        - say: "Red."
        - anchor: turn_blue
        - layer: {name: card, state: blue}
        - say: "Blue."
        - anchor: end_one
    - id: two
      transition: {template: iris, duration: 200ms}
      layers:
        - name: card
          template: swatch
          state: green
      steps:
        - wait: 400ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	fullPlan, err := film.PlanRange(opened.ctx, nil)
	if err != nil {
		test.Fatal(err)
	}
	point, err := script.ParsePoint("turn_blue")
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
	decoded, err := jpeg.Decode(bytes.NewReader(shot))
	if err != nil {
		test.Fatal(err)
	}
	r, g, b, _ := decoded.At(320, 180).RGBA()
	if !(b>>8 > 180 && r>>8 < 80 && g>>8 < 80) {
		test.Errorf("point shot at turn_blue anchor was (%d,%d,%d), expected blue", r>>8, g>>8, b>>8)
	}

	frames, rangeReport, err := opened.stage.CaptureVirtualRange(opened.ctx, fullPlan, 250*time.Millisecond)
	if err != nil {
		test.Fatal(err)
	}
	if err := rangeReport.HardError(); err != nil {
		test.Fatalf("unexpected range audit error: %v", err)
	}
	if len(frames) < 3 {
		test.Errorf("expected at least 3 sampled frames, got %d", len(frames))
	}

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
	if firstColor := secondScene.recorded.colorAt(test, 0, 320, 180); !isMagenta(firstColor) {
		test.Errorf("custom iris transition frame 0 was %v, not magenta", firstColor)
	}
	if lastColor := secondScene.recorded.colorAt(test, -1, 320, 180); !isGreen(lastColor) {
		test.Errorf("after custom iris transition ended, last frame was %v, not green", lastColor)
	}
}
