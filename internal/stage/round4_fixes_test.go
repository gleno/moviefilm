package stage

import (
	"strings"
	"testing"
	"time"

	"github.com/gleno/moviefilm/internal/film"
)

func TestInstantLayerShowsWhileHeldDoNotBurnVirtualFrames(test *testing.T) {
	files := map[string]string{
		"mfs/panel.tsx": `
export function Panel({ args }: { args: { color?: string; label?: string } }) {
  return (
    <div style={{ width: "100%", height: "100%", background: args.color ?? "#ff0000", color: "#fff" }}>
      {args.label ?? "panel"}
    </div>
  );
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  panel:
    jsx: mfs/panel.tsx
    args:
      color: string
      label: string

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: instant_shows
      layers:
        - name: first
          template: panel
          show: false
          args: {color: "#ff0000", label: "first"}
          place: {of: "top left", x: 16, y: 16, size: {width: 140, height: 100}}
        - name: second
          template: panel
          show: false
          args: {color: "#00ff00", label: "second"}
          place: {of: center, x: 0, y: 0, size: {width: 140, height: 100}}
        - name: third
          template: panel
          show: false
          args: {color: "#0000ff", label: "third"}
          place: {of: "top right", x: 16, y: 16, size: {width: 140, height: 100}}
      steps:
        - layer: {name: first, show: true}
        - layer: {name: second, show: true}
        - layer: {name: third, show: true}
        - wait: 100ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	filmed, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	if filmed.played.Length > 150*time.Millisecond {
		test.Errorf("3 instant layer shows plus 100ms wait inflated scene length to %s, want <= 150ms", filmed.played.Length)
	}
	if len(filmed.recorded.frames) < 2 {
		test.Fatalf("expected at least 2 recorded frames, got %d", len(filmed.recorded.frames))
	}
	if seen := filmed.recorded.colorAt(test, 1, 86, 66); !isRed(seen) {
		test.Errorf("frame 1 did not show first red layer: %v", seen)
	}
	if seen := filmed.recorded.colorAt(test, 1, 320, 180); !isGreen(seen) {
		test.Errorf("frame 1 did not show second green layer: %v", seen)
	}
	if seen := filmed.recorded.colorAt(test, 1, 554, 66); !isBlue(seen) {
		test.Errorf("frame 1 did not show third blue layer: %v", seen)
	}
}

func TestCaptureVirtualPointDoesNotBurnAfterPaintFramesOnLayerUpdate(test *testing.T) {
	files := map[string]string{
		"mfs/timer_card.tsx": `
import { useEffect, useState } from "react";
export function TimerCard({ state }: { state: string }) {
  const [phase, setPhase] = useState("before");
  useEffect(() => {
    if (state !== "armed") return;
    setPhase("before");
    const timer = window.setTimeout(() => setPhase("after"), 60);
    return () => window.clearTimeout(timer);
  }, [state]);
  const color = phase === "after" ? "#00ff00" : "#ff0000";
  return (
    <div id="timer-card" data-phase={phase} style={{ width: "100%", height: "100%", background: color }}>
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
  timer_card:
    jsx: mfs/timer_card.tsx
    states: [idle, armed]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: armed_card
      layers:
        - name: card
          template: timer_card
          state: idle
      steps:
        - layer: {name: card, state: armed, over: 500ms}
`

	opened, _ := openInlineStage(test, scriptBody, files)

	for _, offset := range []time.Duration{0, 20 * time.Millisecond} {
		target := opened.plan(test, 0)
		target.From = film.Position{Stretch: 0, Step: 0}
		target.FromOffset = offset

		shot, report, err := opened.stage.CaptureVirtualPoint(opened.ctx, nil, target)
		if err != nil {
			test.Fatalf("CaptureVirtualPoint at offset %s failed: %v", offset, err)
		}
		if err := report.HardError(); err != nil {
			test.Fatalf("unexpected audit error at offset %s: %v", offset, err)
		}
		seen := decodeColorAt(test, shot, 320, 180)
		if !isRed(seen) {
			test.Errorf("CaptureVirtualPoint at offset %s saw %v, want red (pre-60ms color)", offset, seen)
		}
		phase, err := opened.stage.Evaluate(OnStage, `document.getElementById("timer-card")?.dataset?.phase`)
		if err != nil {
			test.Fatal(err)
		}
		if phase != "before" {
			test.Errorf("CaptureVirtualPoint at offset %s left data-phase=%v, want before", offset, phase)
		}
	}
}

func TestCaptureVirtualPointCapsFastCameraAtStopOffset(test *testing.T) {
	files := map[string]string{
		"mfs/clock_probe.tsx": `
import { useEffect, useState } from "react";
export function ClockProbe({ state }: { state: string }) {
  const [shortFired, setShortFired] = useState(false);
  const [longFired, setLongFired] = useState(false);
  useEffect(() => {
    if (state !== "armed") return;
    (window as unknown as { __probeOrigin?: number }).__probeOrigin = performance.now();
    setShortFired(false);
    setLongFired(false);
    const shortTimer = window.setTimeout(() => setShortFired(true), 20);
    const longTimer = window.setTimeout(() => setLongFired(true), 80);
    return () => {
      window.clearTimeout(shortTimer);
      window.clearTimeout(longTimer);
    };
  }, [state]);
  const color = longFired ? "#00ff00" : shortFired ? "#ffff00" : "#ff0000";
  return (
    <div
      id="clock-probe"
      data-short-fired={String(shortFired)}
      data-long-fired={String(longFired)}
      style={{ width: "100%", height: "100%", background: color }}
    >
      {longFired ? "long" : shortFired ? "short" : "none"}
    </div>
  );
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  clock_probe:
    jsx: mfs/clock_probe.tsx
    states: [idle, armed]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: probe_scene
      layers:
        - name: probe
          template: clock_probe
          state: idle
      steps:
        - layer: {name: probe, state: armed}
        - wait: 500ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	zeroTarget := opened.plan(test, 0)
	zeroTarget.From = film.Position{Stretch: 0, Step: 0}
	zeroTarget.FromOffset = 0
	zeroShot, zeroReport, err := opened.stage.CaptureVirtualPoint(opened.ctx, nil, zeroTarget)
	if err != nil {
		test.Fatalf("CaptureVirtualPoint at 0ms failed: %v", err)
	}
	if err := zeroReport.HardError(); err != nil {
		test.Fatalf("unexpected audit error at 0ms: %v", err)
	}
	if seen := decodeColorAt(test, zeroShot, 320, 180); !isRed(seen) {
		test.Errorf("CaptureVirtualPoint at 0ms saw %v, want red (20ms timer unfired)", seen)
	}

	fortyTarget := opened.plan(test, 0)
	fortyTarget.From = film.Position{Stretch: 0, Step: 0}
	fortyTarget.FromOffset = 40 * time.Millisecond
	fortyShot, fortyReport, err := opened.stage.CaptureVirtualPoint(opened.ctx, nil, fortyTarget)
	if err != nil {
		test.Fatalf("CaptureVirtualPoint at 40ms failed: %v", err)
	}
	if err := fortyReport.HardError(); err != nil {
		test.Fatalf("unexpected audit error at 40ms: %v", err)
	}
	if seen := decodeColorAt(test, fortyShot, 320, 180); isGreen(seen) {
		test.Errorf("CaptureVirtualPoint at 40ms saw green %v (80ms timer fired prematurely)", seen)
	}

	stopPos := film.Position{Stretch: 0, Step: 0}
	zeroOffset := time.Duration(0)
	zeroHeldPlan := opened.plan(test, 0)
	zeroHeldPlan.From = stopPos
	zeroHeldPlan.FromOffset = 0
	zeroHeldPlan.To = &stopPos
	zeroHeldPlan.ToOffset = &zeroOffset
	zeroHeldPlan.IncludeAtStop = true
	var zeroElapsed float64
	var zeroShortFired any
	if _, err := opened.stage.filmPerformanceWhileHeld(opened.ctx, zeroHeldPlan, nil, true, func() error {
		readElapsed, evalErr := opened.stage.Evaluate(OnStage, `performance.now() - (window.__probeOrigin ?? 0)`)
		if evalErr != nil {
			return evalErr
		}
		if numeric, ok := readElapsed.(float64); ok {
			zeroElapsed = numeric
		} else if integer, ok := readElapsed.(int); ok {
			zeroElapsed = float64(integer)
		}
		zeroShortFired, evalErr = opened.stage.Evaluate(OnStage, `document.getElementById("clock-probe")?.dataset?.shortFired`)
		return evalErr
	}); err != nil {
		test.Fatalf("filmPerformanceWhileHeld at 0ms failed: %v", err)
	}
	if zeroShortFired != "false" {
		test.Errorf("at FromOffset=0 while held, 20ms timer fired: data-short-fired=%v", zeroShortFired)
	}
	if zeroElapsed > 1 {
		test.Errorf("at FromOffset=0 while held, performance.now()-t0 was %.2fms, want 0ms", zeroElapsed)
	}

	fortyOffset := 40 * time.Millisecond
	fortyHeldPlan := opened.plan(test, 0)
	fortyHeldPlan.From = stopPos
	fortyHeldPlan.FromOffset = 0
	fortyHeldPlan.To = &stopPos
	fortyHeldPlan.ToOffset = &fortyOffset
	fortyHeldPlan.IncludeAtStop = true
	var fortyElapsed float64
	var fortyLongFired any
	if _, err := opened.stage.filmPerformanceWhileHeld(opened.ctx, fortyHeldPlan, nil, true, func() error {
		readElapsed, evalErr := opened.stage.Evaluate(OnStage, `performance.now() - (window.__probeOrigin ?? 0)`)
		if evalErr != nil {
			return evalErr
		}
		if numeric, ok := readElapsed.(float64); ok {
			fortyElapsed = numeric
		} else if integer, ok := readElapsed.(int); ok {
			fortyElapsed = float64(integer)
		}
		fortyLongFired, evalErr = opened.stage.Evaluate(OnStage, `document.getElementById("clock-probe")?.dataset?.longFired`)
		return evalErr
	}); err != nil {
		test.Fatalf("filmPerformanceWhileHeld at 40ms failed: %v", err)
	}
	if fortyLongFired != "false" {
		test.Errorf("at FromOffset=40ms while held, 80ms timer fired: data-long-fired=%v", fortyLongFired)
	}
	if fortyElapsed > 70 {
		test.Errorf("at FromOffset=40ms while held, performance.now()-t0 was %.2fms, want <= 70ms", fortyElapsed)
	}
}

func TestTemplateLayerNamedAppSupportsPopoverAnchoringWithoutBrowserLayer(test *testing.T) {
	files := map[string]string{
		"mfs/mock_app.tsx": `
export function MockApp() {
  return (
    <div style={{ width: "100%", height: "100%", position: "relative", background: "#111111" }}>
      <div id="save" style={{ position: "absolute", left: 100, top: 80, width: 120, height: 40, background: "#0000ff", color: "#fff" }}>
        Save
      </div>
    </div>
  );
}
`,
		"mfs/tip.tsx": `
export function Tip() {
  return <div id="tip-body" style={{ width: "100%", height: "100%", background: "#00ff00", color: "#000" }}>Saved</div>;
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  mock_app: {jsx: mfs/mock_app.tsx}
  tip: {jsx: mfs/tip.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: template_app_popover
      layers:
        - name: app
          template: mock_app
        - name: tip
          template: tip
          place:
            popover:
              of: "app #save"
              side: below
            size: {width: 140, height: 50}
      steps:
        - wait: 80ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	filmed, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatalf("PlayScene with popover anchored to template layer named app failed: %v", err)
	}
	if len(filmed.recorded.frames) == 0 {
		test.Fatalf("expected recorded frames")
	}
	tipTop, err := opened.stage.Evaluate(OnStage, `Math.round(document.getElementById("moviefilm-layer-tip").getBoundingClientRect().top)`)
	if err != nil {
		test.Fatal(err)
	}
	if top, ok := tipTop.(int); !ok || top < 120 {
		test.Errorf("expected popover tip mounted below #save (top >= 120), got %v (%T)", tipTop, tipTop)
	}
	if seen := filmed.recorded.colorAt(test, -1, 160, 150); !isGreen(seen) {
		test.Errorf("expected green popover tip below #save, got %v", seen)
	}
}

func TestTemplateLayerNamedAppReportsOpaqueOcclusionWhenCovered(test *testing.T) {
	files := map[string]string{
		"mfs/card.tsx": `
export function Card({ args }: { args: { color?: string } }) {
  return <div style={{ width: "100%", height: "100%", background: args.color ?? "#ff0000" }}>card</div>;
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  card:
    jsx: mfs/card.tsx
    args:
      color: string

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: occluded_template_app
      layers:
        - name: app
          template: card
          args: {color: "#0000ff"}
        - name: cover
          template: card
          args: {color: "#ff0000"}
      steps:
        - wait: 60ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	if err := opened.stage.HurryScene(opened.ctx, opened.plan(test, 0)); err != nil {
		test.Fatalf("HurryScene failed: %v", err)
	}
	report, err := opened.stage.Audit()
	if err != nil {
		test.Fatalf("Audit failed: %v", err)
	}
	hardErr := report.HardError()
	if hardErr == nil || !strings.Contains(hardErr.Error(), "opaque-occlusion (app)") {
		test.Errorf("expected Audit().HardError() to report opaque-occlusion for template layer app, got %v", hardErr)
	}
}
