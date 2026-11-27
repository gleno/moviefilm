package stage

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

func TestCaptureVirtualPointAdvancesTimersAndAnimationsAfterLayerMount(test *testing.T) {
	files := map[string]string{
		"mfs/image_timer_probe.tsx": `
import { useEffect, useState } from "react";
const pixelDataUrl = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";
export function ImageTimerProbe({ state }: { state: string }) {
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
      id="image-timer-probe"
      data-short-fired={String(shortFired)}
      data-long-fired={String(longFired)}
      style={{ position: "relative", width: "100%", height: "100%", background: color }}
    >
      <img src={pixelDataUrl} alt="" width={16} height={16} style={{ position: "absolute", left: 8, top: 8 }} />
    </div>
  );
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  image_timer_probe:
    jsx: mfs/image_timer_probe.tsx
    states: [idle, armed]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: image_timer_scene
      layers:
        - name: probe
          template: image_timer_probe
          state: idle
      steps:
        - layer: {name: probe, state: armed}
        - wait: 500ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	target := opened.plan(test, 0)
	target.From = film.Position{Stretch: 0, Step: 0}
	target.FromOffset = 40 * time.Millisecond
	shot, report, err := opened.stage.CaptureVirtualPoint(opened.ctx, nil, target)
	if err != nil {
		test.Fatalf("CaptureVirtualPoint at 40ms failed: %v", err)
	}
	if err := report.HardError(); err != nil {
		test.Fatalf("unexpected audit error at 40ms: %v", err)
	}
	if seen := decodeColorAt(test, shot, 320, 180); !isYellow(seen) {
		test.Errorf("CaptureVirtualPoint at 40ms saw %v, want yellow (20ms timer fired, 80ms unfired)", seen)
	}

	stopPosition := film.Position{Stretch: 0, Step: 0}
	stopOffset := 40 * time.Millisecond
	heldPlan := opened.plan(test, 0)
	heldPlan.From = stopPosition
	heldPlan.FromOffset = 0
	heldPlan.To = &stopPosition
	heldPlan.ToOffset = &stopOffset
	heldPlan.IncludeAtStop = true

	var shortFired any
	var longFired any
	var elapsed float64
	if _, err := opened.stage.filmPerformanceWhileHeld(opened.ctx, heldPlan, nil, true, func() error {
		var evalErr error
		shortFired, evalErr = opened.stage.Evaluate(OnStage, `document.getElementById("image-timer-probe")?.dataset?.shortFired`)
		if evalErr != nil {
			return evalErr
		}
		longFired, evalErr = opened.stage.Evaluate(OnStage, `document.getElementById("image-timer-probe")?.dataset?.longFired`)
		if evalErr != nil {
			return evalErr
		}
		readElapsed, evalErr := opened.stage.Evaluate(OnStage, `performance.now() - (window.__probeOrigin ?? 0)`)
		if evalErr != nil {
			return evalErr
		}
		if numeric, ok := readElapsed.(float64); ok {
			elapsed = numeric
		} else if integer, ok := readElapsed.(int); ok {
			elapsed = float64(integer)
		}
		return nil
	}); err != nil {
		test.Fatalf("filmPerformanceWhileHeld at 40ms failed: %v", err)
	}
	if shortFired != "true" {
		test.Errorf("at FromOffset=40ms while held, data-short-fired=%v, want true", shortFired)
	}
	if longFired != "false" {
		test.Errorf("at FromOffset=40ms while held, data-long-fired=%v, want false", longFired)
	}
	if elapsed < 20 || elapsed > 70 {
		test.Errorf("at FromOffset=40ms while held, elapsed=%.2fms, want within [20, 70]", elapsed)
	}
}

func TestCaptureVirtualPointAdvancesTimersInParallelLayerAndWait(test *testing.T) {
	files := map[string]string{
		"mfs/image_timer_probe.tsx": `
import { useEffect, useState } from "react";
const pixelDataUrl = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==";
export function ImageTimerProbe({ state }: { state: string }) {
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
      id="image-timer-probe"
      data-short-fired={String(shortFired)}
      data-long-fired={String(longFired)}
      style={{ position: "relative", width: "100%", height: "100%", background: color }}
    >
      <img src={pixelDataUrl} alt="" width={16} height={16} style={{ position: "absolute", left: 8, top: 8 }} />
    </div>
  );
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  image_timer_probe:
    jsx: mfs/image_timer_probe.tsx
    states: [idle, armed]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: parallel_timer_scene
      layers:
        - name: probe
          template: image_timer_probe
          state: idle
      steps:
        - parallel:
            - layer: {name: probe, state: armed}
            - wait: 500ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	target := opened.plan(test, 0)
	target.From = film.Position{Stretch: 0, Step: 0}
	target.FromOffset = 40 * time.Millisecond
	shot, report, err := opened.stage.CaptureVirtualPoint(opened.ctx, nil, target)
	if err != nil {
		test.Fatalf("CaptureVirtualPoint at 40ms failed: %v", err)
	}
	if err := report.HardError(); err != nil {
		test.Fatalf("unexpected audit error at 40ms: %v", err)
	}
	if seen := decodeColorAt(test, shot, 320, 180); !isYellow(seen) {
		test.Errorf("CaptureVirtualPoint at 40ms in parallel step saw %v, want yellow (20ms timer fired, 80ms unfired)", seen)
	}

	stopPosition := film.Position{Stretch: 0, Step: 0}
	stopOffset := 40 * time.Millisecond
	heldPlan := opened.plan(test, 0)
	heldPlan.From = stopPosition
	heldPlan.FromOffset = 0
	heldPlan.To = &stopPosition
	heldPlan.ToOffset = &stopOffset
	heldPlan.IncludeAtStop = true

	var shortFired any
	var longFired any
	var elapsed float64
	if _, err := opened.stage.filmPerformanceWhileHeld(opened.ctx, heldPlan, nil, true, func() error {
		var evalErr error
		shortFired, evalErr = opened.stage.Evaluate(OnStage, `document.getElementById("image-timer-probe")?.dataset?.shortFired`)
		if evalErr != nil {
			return evalErr
		}
		longFired, evalErr = opened.stage.Evaluate(OnStage, `document.getElementById("image-timer-probe")?.dataset?.longFired`)
		if evalErr != nil {
			return evalErr
		}
		readElapsed, evalErr := opened.stage.Evaluate(OnStage, `performance.now() - (window.__probeOrigin ?? 0)`)
		if evalErr != nil {
			return evalErr
		}
		if numeric, ok := readElapsed.(float64); ok {
			elapsed = numeric
		} else if integer, ok := readElapsed.(int); ok {
			elapsed = float64(integer)
		}
		return nil
	}); err != nil {
		test.Fatalf("filmPerformanceWhileHeld at 40ms in parallel step failed: %v", err)
	}
	if shortFired != "true" {
		test.Errorf("at FromOffset=40ms in parallel step, data-short-fired=%v, want true", shortFired)
	}
	if longFired != "false" {
		test.Errorf("at FromOffset=40ms in parallel step, data-long-fired=%v, want false", longFired)
	}
	if elapsed < 20 || elapsed > 70 {
		test.Errorf("at FromOffset=40ms in parallel step, elapsed=%.2fms, want within [20, 70]", elapsed)
	}
}

func TestLoadFailureKeepsNeedsLoadTrue(test *testing.T) {
	validCard := `export function Card() { return <div style={{ width: "100%", height: "100%", background: "#00ff00" }} />; }`
	brokenCard := `throw new Error("module init failed"); export function Card() { return <div />; }`
	opened, dir := openInlineStage(test, `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  card:
    jsx: mfs/card.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: intro
      layers:
        - name: card
          template: card
      steps:
        - say: "Hello."
`, map[string]string{"mfs/card.tsx": validCard})

	if opened.stage.NeedsLoad(opened.loaded) {
		test.Fatalf("expected NeedsLoad to be false after initial Load")
	}

	scriptPath := filepath.Join(dir, "script.jaml")
	cardPath := filepath.Join(dir, "mfs", "card.tsx")
	writeFile(test, scriptPath, `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  card:
    jsx: mfs/card.tsx

moviefilm:
  size: {width: 800, height: 450}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: intro
      layers:
        - name: card
          template: card
      steps:
        - say: "Hello."
`)
	writeFile(test, cardPath, brokenCard)

	brokenLoaded, err := script.Load(opened.ctx, scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	if !opened.stage.NeedsLoad(brokenLoaded) {
		test.Fatalf("expected NeedsLoad to be true after size change")
	}
	brokenCtx := ioc.WithOverride(opened.ctx, brokenLoaded)
	if _, err := opened.stage.Load(brokenCtx); err == nil {
		test.Fatalf("expected Load to fail when template throws at module evaluation")
	}
	if !opened.stage.NeedsLoad(brokenLoaded) {
		test.Fatalf("expected NeedsLoad to stay true after failed Load")
	}

	writeFile(test, cardPath, validCard)
	fixedLoaded, err := script.Load(opened.ctx, scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	if !opened.stage.NeedsLoad(fixedLoaded) {
		test.Fatalf("expected NeedsLoad to stay true for fixed script after failed Load")
	}
	fixedCtx := ioc.WithOverride(opened.ctx, fixedLoaded)
	if _, err := opened.stage.Load(fixedCtx); err != nil {
		test.Fatalf("expected Load to succeed after fixing template, got %v", err)
	}
	if opened.stage.NeedsLoad(fixedLoaded) {
		test.Fatalf("expected NeedsLoad to be false after successful Load")
	}
}
