package stage

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

func TestHotReloadWithReactHooksAndRemovedTemplatesPreservesAppAndStyleCount(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, `<!doctype html><meta charset="utf-8"><style>body{margin:0;background:#ffff00}</style><script>window.__token = Math.random();</script><div id="ok">ok</div>`)
	}))
	test.Cleanup(server.Close)

	files := map[string]string{
		"mfs/counter.tsx": `
import { useEffect, useState } from "react";
export function Counter() {
  const [ready, setReady] = useState(false);
  useEffect(() => { setReady(true); }, []);
  return <div id="hook-box" style={{ position: "absolute", left: 20, top: 20, width: 140, height: 80, background: ready ? "#ff0000" : "#000000" }}>v1</div>;
}
`,
		"mfs/extra.tsx": `
export function Extra() {
  return <div style={{ position: "absolute", left: 200, top: 20, width: 100, height: 60, background: "#00ff00" }}>extra</div>;
}
`,
	}

	scriptBody := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  counter:
    jsx: mfs/counter.tsx
  extra:
    jsx: mfs/extra.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: hooks
      layers:
        - name: app
          browser:
            url: ${config.app + "/one"}
            ready: "#ok"
        - name: counter
          template: counter
        - name: extra
          template: extra
      steps:
        - wait: 80ms
`, server.URL)

	opened, dir := openInlineStage(test, scriptBody, files)

	first, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	if seen := first.recorded.colorAt(test, -1, 60, 50); !isRed(seen) {
		test.Fatalf("initial hook component painted %v, expected red", seen)
	}
	tokenBefore, err := opened.stage.Evaluate(InApp, "window.__token")
	if err != nil {
		test.Fatal(err)
	}

	writeFile(test, filepath.Join(dir, "mfs/counter.tsx"), `
import { useEffect, useState } from "react";
export function Counter() {
  const [label, setLabel] = useState("init");
  useEffect(() => { setLabel("reloaded"); }, []);
  return <div id="hook-box" style={{ position: "absolute", left: 20, top: 20, width: 140, height: 80, background: "#0000ff", color: "#fff" }}>{label}</div>;
}
`)
	updatedScript := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  counter:
    jsx: mfs/counter.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: hooks
      layers:
        - name: app
          browser:
            url: ${config.app + "/one"}
            ready: "#ok"
        - name: counter
          template: counter
      steps:
        - wait: 80ms
`, server.URL)
	scriptPath := filepath.Join(dir, "script.jaml")
	writeFile(test, scriptPath, updatedScript)
	reloaded, err := script.Load(opened.ctx, scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	reloadedCtx := ioc.WithOverride(opened.ctx, reloaded)

	if _, err := opened.stage.ReloadTemplates(reloadedCtx); err != nil {
		test.Fatalf("hot reload with hooks and removed template failed: %v", err)
	}
	shot, report, err := opened.stage.ShotWithAudit()
	if err != nil {
		test.Fatal(err)
	}
	if err := report.HardError(); err != nil {
		test.Fatalf("unexpected hard error after hook hot reload: %v", err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(shot))
	if err != nil {
		test.Fatal(err)
	}
	r, g, b, _ := decoded.At(60, 50).RGBA()
	if !(b>>8 > 180 && r>>8 < 80 && g>>8 < 80) {
		test.Errorf("after hook hot reload counter is (%d,%d,%d), expected blue", r>>8, g>>8, b>>8)
	}
	hookText, err := opened.stage.Evaluate(OnStage, `document.getElementById("hook-box")?.textContent`)
	if err != nil {
		test.Fatal(err)
	}
	if hookText != "reloaded" {
		test.Errorf("hook useEffect state text was %v, expected reloaded", hookText)
	}
	tokenAfter, err := opened.stage.Evaluate(InApp, "window.__token")
	if err != nil {
		test.Fatal(err)
	}
	if tokenAfter != tokenBefore {
		test.Errorf("hot reload replaced #moviefilm-app iframe (%v != %v)", tokenAfter, tokenBefore)
	}
	styleCount, err := opened.stage.Evaluate(OnStage, `document.querySelectorAll("style#moviefilm-style").length`)
	if err != nil {
		test.Fatal(err)
	}
	if styleCount != 1 {
		test.Errorf("expected 1 #moviefilm-style tag after hot reload, got %v", styleCount)
	}
	removedLayer, err := opened.stage.Evaluate(OnStage, `document.getElementById("moviefilm-layer-extra") !== null`)
	if err != nil {
		test.Fatal(err)
	}
	if removedLayer != false {
		test.Errorf("removed template layer remained in DOM after handoff")
	}

	writeFile(test, filepath.Join(dir, "mfs/counter.tsx"), `
import { useState } from "react";
export function Counter() {
  const [color] = useState("#00ff00");
  return <div id="hook-box" style={{ position: "absolute", left: 20, top: 20, width: 140, height: 80, background: color }}>v3</div>;
}
`)
	if _, err := opened.stage.ReloadTemplates(reloadedCtx); err != nil {
		test.Fatalf("second hot reload failed: %v", err)
	}
	styleCountSecond, err := opened.stage.Evaluate(OnStage, `document.querySelectorAll("style#moviefilm-style").length`)
	if err != nil {
		test.Fatal(err)
	}
	if styleCountSecond != 1 {
		test.Errorf("expected 1 #moviefilm-style tag after second hot reload, got %v", styleCountSecond)
	}
}

func TestSizeChangeOnNonBrowserScriptResetsWindowAndReloadsCleanly(test *testing.T) {
	files := map[string]string{
		"mfs/card.tsx": `
export function Card() {
  return <div style={{ width: "100%", height: "100%", background: "#00ff00" }}>ok</div>;
}
`,
	}
	makeScript := func(width int, height int) string {
		return fmt.Sprintf(`
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  card: {jsx: mfs/card.tsx}

moviefilm:
  size: {width: %d, height: %d}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: one
      layers:
        - name: card
          template: card
      steps:
        - wait: 40ms
`, width, height)
	}

	opened, dir := openInlineStage(test, makeScript(640, 360), files)
	if _, err := opened.stage.Evaluate(OnStage, `window.__staleMarker = "old"`); err != nil {
		test.Fatal(err)
	}

	scriptPath := filepath.Join(dir, "script.jaml")
	writeFile(test, scriptPath, makeScript(800, 450))
	resized, err := script.Load(opened.ctx, scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	resizedCtx := ioc.WithOverride(opened.ctx, resized)

	if _, err := opened.stage.ReloadTemplates(resizedCtx); err != nil {
		test.Fatalf("size-change reload failed: %v", err)
	}
	stale, err := opened.stage.Evaluate(OnStage, `typeof window.__staleMarker`)
	if err != nil {
		test.Fatal(err)
	}
	if stale != "undefined" {
		test.Errorf("non-browser size-change reload kept stale window globals: typeof __staleMarker = %v", stale)
	}
	clockPresent, err := opened.stage.Evaluate(OnStage, `typeof window.moviefilmClock?.isHeld`)
	if err != nil {
		test.Fatal(err)
	}
	if clockPresent != "function" {
		test.Errorf("expected clock.ts to re-run after about:blank navigation, got %v", clockPresent)
	}
	report, err := opened.stage.Audit()
	if err != nil {
		test.Fatal(err)
	}
	if report.Stage.Width != 800 || report.Stage.Height != 450 {
		test.Errorf("expected resized stage 800x450, got %+v", report.Stage)
	}
}

func TestLayerBoundaryRecoversOnUpdateAndAuditIsNonDestructive(test *testing.T) {
	files := map[string]string{
		"mfs/fragile.tsx": `
export function Fragile({ args }: { args: { broken?: boolean } }) {
  if (args.broken) {
    throw new Error("kaboom");
  }
  return <div style={{ width: "100%", height: "100%", background: "#00ff00" }}>healthy</div>;
}
`,
		"mfs/clean.tsx": `
export function Clean() {
  return <div style={{ width: "100%", height: "100%", background: "#0000ff" }}>clean</div>;
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  fragile:
    jsx: mfs/fragile.tsx
    args:
      broken: boolean?
  clean:
    jsx: mfs/clean.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: fragile_scene
      layers:
        - name: box
          template: fragile
          args: {broken: true}
      steps:
        - wait: 40ms
    - id: clean_scene
      layers:
        - name: ok
          template: clean
      steps:
        - wait: 40ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	if err := opened.stage.HurryScene(opened.ctx, opened.plan(test, 0)); err != nil {
		test.Fatal(err)
	}

	firstAudit, err := opened.stage.Audit()
	if err != nil {
		test.Fatal(err)
	}
	secondAudit, err := opened.stage.Audit()
	if err != nil {
		test.Fatal(err)
	}
	hasRenderError := func(report AuditReport) bool {
		return slices.ContainsFunc(report.Diagnostics, func(d film.Diagnostic) bool {
			return d.Code == "render-error" && d.Layer == "box" && strings.Contains(d.Detail, "kaboom")
		})
	}
	if !hasRenderError(firstAudit) {
		test.Fatalf("first Audit missed render-error: %+v", firstAudit.Diagnostics)
	}
	if !hasRenderError(secondAudit) {
		test.Fatalf("second consecutive Audit lost render-error: %+v", secondAudit.Diagnostics)
	}

	if err := opened.stage.Act(opened.ctx, script.UpdateLayerAct{
		Update: script.LayerUpdate{
			Name:      "box",
			Arguments: map[string]any{"broken": false},
		},
	}); err != nil {
		test.Fatal(err)
	}
	recoveredAudit, err := opened.stage.Audit()
	if err != nil {
		test.Fatal(err)
	}
	if hasRenderError(recoveredAudit) || recoveredAudit.HardError() != nil {
		test.Fatalf("LayerBoundary did not recover after fixing props: hard=%v diags=%+v", recoveredAudit.HardError(), recoveredAudit.Diagnostics)
	}

	if err := opened.stage.Act(opened.ctx, script.UpdateLayerAct{
		Update: script.LayerUpdate{
			Name:      "box",
			Arguments: map[string]any{"broken": true},
		},
	}); err != nil {
		test.Fatal(err)
	}
	brokenAgain, err := opened.stage.Audit()
	if err != nil {
		test.Fatal(err)
	}
	if !hasRenderError(brokenAgain) {
		test.Fatalf("expected render-error when broken again, got %+v", brokenAgain.Diagnostics)
	}

	if _, err := opened.play(opened.plan(test, 1)); err != nil {
		test.Fatalf("clean scene after clearing broken layer should pass, got %v", err)
	}
}

func TestSetSceneReconcilesHiddenKeptLayersAuthoritativeKeptStateAndOverlays(test *testing.T) {
	files := map[string]string{
		"mfs/swatch.tsx": `
export function Swatch({ state }: { state: string }) {
  const color = state === "blue" ? "#0000ff" : state === "green" ? "#00ff00" : "#ff0000";
  return <div style={{ width: "100%", height: "100%", background: color }}>{state}</div>;
}
`,
		"mfs/badge.tsx": `
export function Badge({ args }: { args: { color?: string } }) {
  return <div style={{ width: "100%", height: "100%", background: args.color || "#ff00ff" }}>badge</div>;
}
`,
		"mfs/hand.tsx": `
export function Hand() {
  return <div style={{ position: "absolute", left: 10, top: 10, width: 20, height: 20, background: "#ffffff" }} />;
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
  badge:
    jsx: mfs/badge.tsx
    args:
      color: string?
  hand:
    jsx: mfs/hand.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  overlays:
    - name: badge
      template: badge
      args: {color: "#ff00ff"}
      show: false
      place: {size: {width: 100, height: 100}, x: 20, y: 20, of: "top left"}
  scenes:
    - id: first
      layers:
        - name: bg
          template: swatch
          state: green
        - name: card
          template: swatch
          state: red
          place: {size: {width: 120, height: 120}, x: 200, y: 100, of: "top left"}
      steps:
        - layer: {name: card, state: blue}
        - layer: {name: badge, show: true, args: {color: "#00ff00"}}
        - wait: 40ms
    - id: hide_kept
      layers:
        - name: bg
          template: swatch
          state: green
        - keep: card
          show: false
      steps:
        - wait: 40ms
    - id: authoritative_kept
      layers:
        - keep: card
      steps:
        - wait: 40ms
    - id: pointer_override_keeps_overlay
      layers:
        - name: bg
          template: swatch
          state: red
        - name: pointer
          template: hand
          show: false
      steps:
        - wait: 40ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	if _, err := opened.play(opened.plan(test, 0)); err != nil {
		test.Fatal(err)
	}

	hidePlan := opened.plan(test, 1)
	hidePlan.Overlays = []film.FoldedLayer{
		{Name: "badge", Template: "badge", Arguments: map[string]any{"color": "#00ff00"}, Visible: false, Place: opened.loaded.Moviefilm.Overlays[0].Place},
		{Name: script.BuiltinPointer, Visible: false},
	}
	hiddenScene, err := opened.play(hidePlan)
	if err != nil {
		test.Fatal(err)
	}
	if cardSpot := hiddenScene.recorded.colorAt(test, -1, 260, 160); !isGreen(cardSpot) {
		test.Errorf("kept card with show:false stayed visible (%v instead of green bg)", cardSpot)
	}
	badgeHidden, err := opened.stage.Evaluate(OnStage, `document.getElementById("moviefilm-layer-badge")?.hidden`)
	if err != nil {
		test.Fatal(err)
	}
	if badgeHidden != true {
		test.Errorf("kept overlay badge with Visible:false was not hidden in DOM: hidden=%v", badgeHidden)
	}

	if _, err := opened.play(opened.plan(test, 0)); err != nil {
		test.Fatal(err)
	}
	authPlan := opened.plan(test, 2)
	authPlan.KeptLayers = map[string]film.FoldedLayer{
		"card": {Name: "card", Template: "swatch", State: "red", Visible: true},
	}
	authScene, err := opened.play(authPlan)
	if err != nil {
		test.Fatal(err)
	}
	if seen := authScene.recorded.colorAt(test, -1, 320, 180); !isRed(seen) {
		test.Errorf("authoritative KeptLayers state red was ignored; got %v", seen)
	}

	if _, err := opened.play(opened.plan(test, 0)); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.stage.Evaluate(OnStage, `document.getElementById("moviefilm-layer-badge").dataset.keptMarker = "same-dom"`); err != nil {
		test.Fatal(err)
	}
	overridePlan := opened.plan(test, 3)
	overridePlan.Overlays = nil
	overrideScene, err := opened.play(overridePlan)
	if err != nil {
		test.Fatal(err)
	}
	if seen := overrideScene.recorded.colorAt(test, -1, 60, 60); !isGreen(seen) {
		test.Errorf("overlay badge state was not carried forward when Overlays is empty: got %v, expected green", seen)
	}
	keptMarker, err := opened.stage.Evaluate(OnStage, `document.getElementById("moviefilm-layer-badge")?.dataset?.keptMarker`)
	if err != nil {
		test.Fatal(err)
	}
	if keptMarker != "same-dom" {
		test.Errorf("scene overriding pointer evicted unrelated badge overlay DOM node: marker=%v", keptMarker)
	}
}

func TestPopoverTargetsFreshBrowserSceneAndReloadsMutatedDom(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, pages+`<button id="go"></button><script>
document.getElementById("go").addEventListener("click", () => {
  document.body.style.background = "#00ff00";
});
</script>`)
	}))
	test.Cleanup(server.Close)

	files := map[string]string{
		"mfs/tip.tsx": `
export function Tip() {
  return <div style={{ width: "100%", height: "100%", background: "#ff00ff" }}>tip</div>;
}
`,
	}

	scriptBody := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  tip: {jsx: mfs/tip.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: mutate
      layers:
        - name: app
          browser:
            url: ${config.app + "/page"}
            ready: "#go"
      steps:
        - click: "#go"
        - wait: 40ms
    - id: fresh_with_popover
      layers:
        - name: app
          browser:
            url: ${config.app + "/page"}
            ready: "#go"
        - name: tip
          template: tip
          place:
            popover: {of: "app #go", side: right}
            size: {width: 100, height: 40}
      steps:
        - wait: 40ms
`, server.URL)

	opened, _ := openInlineStage(test, scriptBody, files)

	first, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	if seen := first.recorded.colorAt(test, -1, 50, 50); !isGreen(seen) {
		test.Fatalf("first scene did not mutate body to green: %v", seen)
	}

	second, err := opened.play(opened.plan(test, 1))
	if err != nil {
		test.Fatalf("second scene with popover targeting fresh browser failed: %v", err)
	}
	if bg := second.recorded.colorAt(test, -1, 50, 50); !isYellow(bg) {
		test.Errorf("fresh browser scene with same URL kept stale green DOM instead of reloading yellow: %v", bg)
	}
	if tip := second.recorded.colorAt(test, -1, 350, 220); !isMagenta(tip) {
		test.Errorf("popover layer placed right of #go did not paint magenta at (350,220): %v", tip)
	}
}

func TestNavigatedClockStaysHeldDuringMidFilmingNavigation(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		if request.URL.Path == "/first" {
			fmt.Fprint(response, pages+`<button id="go"></button><script>
document.getElementById("go").addEventListener("click", () => {
  location.href = "/second";
});
</script>`)
			return
		}
		fmt.Fprint(response, `<!doctype html><meta charset="utf-8"><style>body{margin:0;background:#00ff00}</style><script>
window.__initiallyHeld = Boolean(window.moviefilmClock && window.moviefilmClock.isHeld());
window.__timerFired = false;
setTimeout(() => { window.__timerFired = true; }, 5000);
</script><div id="arrived">arrived</div>`)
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
    - id: nav
      layers:
        - name: app
          browser:
            url: ${config.app + "/first"}
            ready: "#go"
      steps:
        - click: "#go"
        - wait: {ready: "#arrived"}
        - wait: 150ms
`, server.URL)

	opened, _ := openInlineStage(test, scriptBody, nil)
	if _, err := opened.play(opened.plan(test, 0)); err != nil {
		test.Fatal(err)
	}
	initiallyHeld, err := opened.stage.Evaluate(InApp, "window.__initiallyHeld")
	if err != nil {
		test.Fatal(err)
	}
	if initiallyHeld != true {
		test.Errorf("iframe navigated mid-filming did not start with held clock: initiallyHeld=%v", initiallyHeld)
	}
	timerFired, err := opened.stage.Evaluate(InApp, "window.__timerFired")
	if err != nil {
		test.Fatal(err)
	}
	if timerFired != false {
		test.Errorf("5000ms timer fired prematurely during short filming")
	}
	if opened.stage.areClocksHeld() {
		test.Errorf("stage.clocksHeld remained true after PlayScene finished")
	}
}

func TestCaptionOverlapDetectedInPlaySceneForDefaultAndCustomCaptions(test *testing.T) {
	files := map[string]string{
		"mfs/box.tsx": `
export function Box() {
  return <div style={{ width: "100%", height: "100%", background: "#ff0000" }}>box</div>;
}
`,
		"mfs/caption.tsx": `
export function CustomCaption({ text }: { text?: string }) {
  if (!text) return null;
  return <div style={{ position: "absolute", left: 20, top: 20, width: 220, height: 40, background: "#0000ff", color: "#fff" }}>{text}</div>;
}
`,
	}

	defaultScript := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  box: {jsx: mfs/box.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: true, file: false}
  scenes:
    - id: default_overlap
      layers:
        - name: blocker
          template: box
          place: {size: {width: 240, height: 80}, x: 200, y: 270, of: "top left"}
      steps:
        - say: "Overlapping default caption."
    - id: clean_no_speech
      layers:
        - name: blocker
          template: box
          place: {size: {width: 240, height: 80}, x: 200, y: 270, of: "top left"}
      steps:
        - wait: 40ms
`
	openedDefault, _ := openInlineStage(test, defaultScript, files)

	defaultPlayed, err := openedDefault.play(openedDefault.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	hasOverlap := func(diags []film.Diagnostic) bool {
		return slices.ContainsFunc(diags, func(d film.Diagnostic) bool {
			return d.Code == "caption-overlap" && d.Layer == "blocker"
		})
	}
	if !hasOverlap(defaultPlayed.played.Diagnostics) {
		test.Errorf("PlayScene missed caption-overlap warning for default caption: %+v", defaultPlayed.played.Diagnostics)
	}
	strictDefault := openedDefault.plan(test, 0)
	strictDefault.Strict = true
	if _, err := openedDefault.play(strictDefault); err == nil || !strings.Contains(err.Error(), "caption-overlap") {
		test.Errorf("strict PlayScene did not fail on default caption-overlap: %v", err)
	}

	cleanPlayed, err := openedDefault.play(openedDefault.plan(test, 1))
	if err != nil {
		test.Fatal(err)
	}
	if hasOverlap(cleanPlayed.played.Diagnostics) {
		test.Errorf("stale lastCaptionBox leaked into subsequent silent scene: %+v", cleanPlayed.played.Diagnostics)
	}

	customScript := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  box: {jsx: mfs/box.tsx}
  caption: {jsx: mfs/caption.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: true, file: false, template: caption}
  scenes:
    - id: custom_overlap
      layers:
        - name: blocker
          template: box
          place: {size: {width: 100, height: 40}, x: 30, y: 20, of: "top left"}
      steps:
        - say: "Overlapping custom caption."
`
	openedCustom, _ := openInlineStage(test, customScript, files)
	customPlayed, err := openedCustom.play(openedCustom.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	if !hasOverlap(customPlayed.played.Diagnostics) {
		test.Errorf("PlayScene missed caption-overlap for custom div caption: %+v", customPlayed.played.Diagnostics)
	}
}

func TestConsoleErrorsDrainInAuditSurviveLogFloodAndClearAcrossTransitions(test *testing.T) {
	files := map[string]string{
		"mfs/clean.tsx": `
export function Clean() {
  return <div style={{ width: "100%", height: "100%", background: "#00ff00" }}>ok</div>;
}
`,
	}
	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  clean: {jsx: mfs/clean.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: one
      layers:
        - name: bg
          template: clean
      steps:
        - wait: 40ms
`
	opened, _ := openInlineStage(test, scriptBody, files)

	if _, err := opened.stage.Evaluate(OnStage, `() => { console.error("boom-preserved"); for (let i = 0; i < 250; i++) console.log("noise-" + i); }`); err != nil {
		test.Fatal(err)
	}
	firstReport, err := opened.stage.Audit()
	if err != nil {
		test.Fatal(err)
	}
	if !slices.ContainsFunc(firstReport.ConsoleErrors, func(msg string) bool { return strings.Contains(msg, "boom-preserved") }) {
		test.Fatalf("console.error was evicted by 250 console.log lines: %+v", firstReport.ConsoleErrors)
	}
	secondReport, err := opened.stage.Audit()
	if err != nil {
		test.Fatal(err)
	}
	if len(secondReport.ConsoleErrors) != 0 {
		test.Errorf("Audit did not drain consoleErrors: %+v", secondReport.ConsoleErrors)
	}

	if _, err := opened.stage.Evaluate(OnStage, `() => console.error("stale-before-scene")`); err != nil {
		test.Fatal(err)
	}
	strictPlan := opened.plan(test, 0)
	strictPlan.Strict = true
	if _, err := opened.play(strictPlan); err != nil {
		test.Errorf("historical console.error poisoned clean strict scene: %v", err)
	}

	if _, err := opened.stage.Evaluate(OnStage, `() => console.error("stale-before-show-alone")`); err != nil {
		test.Fatal(err)
	}
	if err := opened.stage.ShowAlone(Shown{Template: "clean"}); err != nil {
		test.Fatal(err)
	}
	aloneReport, err := opened.stage.Audit()
	if err != nil {
		test.Fatal(err)
	}
	if len(aloneReport.ConsoleErrors) != 0 {
		test.Errorf("ShowAlone did not clear prior consoleErrors: %+v", aloneReport.ConsoleErrors)
	}

	if _, err := opened.stage.Evaluate(OnStage, `() => console.error("stale-before-reload")`); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.stage.ReloadTemplates(opened.ctx); err != nil {
		test.Fatal(err)
	}
	if remaining := opened.stage.ConsoleErrors(); len(remaining) != 0 {
		test.Errorf("ReloadTemplates did not clear prior consoleErrors: %+v", remaining)
	}
}

func TestOpaqueOcclusionSkipsStyleTagsAndChecksEffectiveOpacity(test *testing.T) {
	files := map[string]string{
		"mfs/lower.tsx": `
export function Lower() {
  return <div style={{ width: "100%", height: "100%", background: "#00ff00" }}>lower</div>;
}
`,
		"mfs/styledcover.tsx": `
export function StyledCover() {
  return (
    <>
      <style>{".cover { width: 100%; height: 100%; background: #111111; }"}</style>
      <div className="cover">cover</div>
    </>
  );
}
`,
		"mfs/translucent.tsx": `
export function Translucent() {
  return <div style={{ width: "100%", height: "100%", background: "#000000", opacity: 0.5 }}>scrim</div>;
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  lower: {jsx: mfs/lower.tsx}
  styledcover: {jsx: mfs/styledcover.tsx}
  translucent: {jsx: mfs/translucent.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: style_first_cover
      layers:
        - name: under
          template: lower
          place: {size: {width: 100, height: 60}, x: 20, y: 20, of: "top left"}
        - name: over
          template: styledcover
      steps:
        - wait: 40ms
    - id: translucent_scrim
      layers:
        - name: under
          template: lower
          place: {size: {width: 100, height: 60}, x: 20, y: 20, of: "top left"}
        - name: scrim
          template: translucent
      steps:
        - wait: 40ms
`
	opened, _ := openInlineStage(test, scriptBody, files)

	if _, err := opened.play(opened.plan(test, 0)); err == nil || !strings.Contains(err.Error(), "opaque-occlusion") {
		test.Errorf("expected opaque-occlusion when higher layer leads with <style>, got %v", err)
	}
	if _, err := opened.play(opened.plan(test, 1)); err != nil {
		test.Errorf("translucent layer (opacity 0.5) should not trigger opaque-occlusion: %v", err)
	}
}

func TestStageCloseSynchronizesConcurrentCallersAndDensityGetter(test *testing.T) {
	ctx, cancel := context.WithTimeout(test.Context(), time.Minute)
	test.Cleanup(cancel)

	stage, err := OpenEmpty(ctx)
	if err != nil {
		test.Fatal(err)
	}
	if density := stage.Density(); density != 1 {
		test.Errorf("OpenEmpty density was %v, expected 1", density)
	}

	var waitGroup sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			errs <- stage.Close()
		}()
	}
	waitGroup.Wait()
	close(errs)
	for closeErr := range errs {
		if closeErr != nil {
			test.Errorf("concurrent Close returned error: %v", closeErr)
		}
	}
	stage.lock.Lock()
	closedCleanly := stage.driver == nil && stage.browser == nil && stage.stopClose == nil
	stage.lock.Unlock()
	if !closedCleanly {
		test.Errorf("stage resources were not nil after Close returned")
	}
}

func TestRequireAppReturnsErrorWithoutPanicAndCurtainDropsOnError(test *testing.T) {
	bare := &Stage{}
	if _, err := bare.Evaluate(InApp, "1+1"); err == nil {
		test.Errorf("Evaluate(InApp) on bare stage expected error, got nil")
	}
	if _, err := bare.Inspect(InApp, "body"); err == nil {
		test.Errorf("Inspect(InApp) on bare stage expected error, got nil")
	}

	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, pages+`<div id="ok">ok</div>`)
	}))
	test.Cleanup(server.Close)

	files := map[string]string{
		"mfs/clean.tsx": `
export function Clean() {
  return <div style={{ width: "100%", height: "100%", background: "#00ff00" }}>ok</div>;
}
`,
	}
	scriptBody := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  clean: {jsx: mfs/clean.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: one
      layers:
        - name: app
          browser:
            url: ${config.app + "/page"}
            ready: "#ok"
      steps:
        - wait: {ready: "#never"}
`, server.URL)
	opened, _ := openInlineStage(test, scriptBody, files)
	readyExpr := opened.loaded.Moviefilm.Scenes[0].Steps[0].ResolvedWait().Ready

	cancelCtx, cancel := context.WithTimeout(opened.ctx, 150*time.Millisecond)
	defer cancel()
	if err := opened.stage.handsFor(cancelCtx).AwaitReady(readyExpr); err == nil {
		test.Errorf("AwaitReady on missing selector expected timeout/cancel error, got nil")
	}

	if err := opened.stage.drawCurtain([]byte("not-a-jpeg"), &script.Transition{Kind: script.TransitionDissolve, Duration: script.Duration(200 * time.Millisecond)}); err == nil {
		test.Errorf("drawCurtain with invalid image bytes should fail")
	}
	curtainHidden, err := opened.stage.Evaluate(OnStage, `document.getElementById("moviefilm-curtain")?.hidden`)
	if err != nil {
		test.Fatal(err)
	}
	if curtainHidden != true {
		test.Errorf("curtain remained visible after drawCurtain error: hidden=%v", curtainHidden)
	}

	if _, err := opened.stage.Evaluate(OnStage, `document.getElementById("moviefilm-app")?.remove()`); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.stage.Evaluate(InApp, "1+1"); err == nil {
		test.Errorf("Evaluate(InApp) with missing iframe expected error")
	}
	if _, err := opened.stage.Inspect(InApp, "body"); err == nil {
		test.Errorf("Inspect(InApp) with missing iframe expected error")
	}
	if err := opened.stage.Act(opened.ctx, script.ClickOn{Selector: "#go"}); err == nil {
		test.Errorf("Click with missing iframe expected error")
	}
	if err := opened.stage.Act(opened.ctx, script.ScrollTo{Selector: "#go"}); err == nil {
		test.Errorf("ScrollTo with missing iframe expected error")
	}
	if err := opened.stage.Act(opened.ctx, script.OpenPage{Url: "about:blank"}); err == nil {
		test.Errorf("Open with missing iframe expected error")
	}
	if err := opened.stage.handsFor(opened.ctx).AwaitReady(readyExpr); err == nil {
		test.Errorf("AwaitReady with missing iframe expected error")
	}
}

func TestParallelPlayWaitRestsInBranch(test *testing.T) {
	files := map[string]string{
		"mfs/swatch.tsx": `
export function Swatch({ state }: { state: string }) {
  const color = state === "blue" ? "#0000ff" : "#ff0000";
  return <div style={{ width: "100%", height: "100%", background: color }}>{state}</div>;
}
`,
	}
	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

sounds:
  chime: {description: chime, duration: 500ms}

templates:
  swatch:
    jsx: mfs/swatch.tsx
    states: [red, blue]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: parallel_wait
      layers:
        - name: card
          template: swatch
          state: red
      steps:
        - parallel:
            - steps:
                - play: {sound: chime, wait: true}
                - layer: {name: card, state: blue}
            - steps:
                - wait: 50ms
`
	opened, _ := openInlineStage(test, scriptBody, files)

	filmed, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	if filmed.played.Length < 450*time.Millisecond {
		test.Errorf("parallel branch play:wait did not rest for 500ms sound; scene length=%s", filmed.played.Length)
	}
	sawEarlyRed := false
	for index, frame := range filmed.recorded.frames {
		if frame.At >= 100*time.Millisecond && frame.At <= 250*time.Millisecond {
			if isRed(filmed.recorded.colorAt(test, index, 320, 180)) {
				sawEarlyRed = true
			}
		}
	}
	if !sawEarlyRed {
		test.Errorf("card turned blue immediately instead of waiting for 400ms sound in parallel branch")
	}
	if last := filmed.recorded.colorAt(test, -1, 320, 180); !isBlue(last) {
		test.Errorf("card did not turn blue after parallel play:wait finished: %v", last)
	}
}

func TestCaptureVirtualPointCapsDurationStepAndFromOffsetHurriesStep(test *testing.T) {
	files := map[string]string{
		"mfs/swatch.tsx": `
export function Swatch({ state }: { state: string }) {
  const color = state === "blue" ? "#0000ff" : "#ff0000";
  return <div style={{ width: "100%", height: "100%", background: color }}>{state}</div>;
}
`,
		"mfs/caption.tsx": `
export function CustomCaption({ text }: { text?: string }) {
  if (!text) return null;
  return <div style={{ position: "absolute", left: 20, top: 20, width: 220, height: 40, background: "#00ff00", color: "#000" }}>{text}</div>;
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  swatch:
    jsx: mfs/swatch.tsx
    states: [red, blue]
  caption:
    jsx: mfs/caption.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: true, file: false, template: caption}
  scenes:
    - id: duration_cap
      layers:
        - name: card
          template: swatch
          state: red
      steps:
        - layer: {name: card, state: blue, over: 1000ms}
    - id: from_offset_scene
      layers:
        - name: card
          template: swatch
          state: red
      steps:
        - say: "First spoken line."
        - layer: {name: card, state: blue}
        - wait: 150ms
`
	opened, _ := openInlineStage(test, scriptBody, files)

	capPlan := opened.plan(test, 0)
	stopPos := film.Position{Stretch: 0, Step: 0}
	stopOffset := 200 * time.Millisecond
	capPlan.To = &stopPos
	capPlan.ToOffset = &stopOffset
	capPlan.IncludeAtStop = true
	recorded := &_RecordedPicture{}
	played, err := opened.stage.filmPerformance(opened.ctx, capPlan, recorded, true)
	if err != nil {
		test.Fatal(err)
	}
	if played.Length > 350*time.Millisecond {
		test.Errorf("stopAt was overshot by duration-bearing step: played length=%s, expected ~200ms", played.Length)
	}

	offsetPlan := opened.plan(test, 1)
	offsetPlan.From = film.Position{Stretch: 0, Step: 0}
	offsetPlan.FromOffset = 250 * time.Millisecond
	var startedPositions []film.Position
	for moment, performErr := range opened.stage.Perform(opened.ctx, offsetPlan) {
		if performErr != nil {
			test.Fatal(performErr)
		}
		if moment.Kind == film.StepStarted {
			startedPositions = append(startedPositions, moment.Position)
		}
	}
	if slices.Contains(startedPositions, film.Position{Stretch: 0, Step: 0}) {
		test.Errorf("FromOffset > 0 re-executed stretch 0 step 0 late; startedPositions=%+v", startedPositions)
	}
	if !slices.Contains(startedPositions, film.Position{Stretch: 0, Step: 1}) {
		test.Errorf("FromOffset > 0 did not run subsequent stretch 0 step 1; startedPositions=%+v", startedPositions)
	}

	offsetFilmed, err := opened.play(offsetPlan)
	if err != nil {
		test.Fatal(err)
	}
	if firstCaptionColor := offsetFilmed.recorded.colorAt(test, 0, 210, 50); !isGreen(firstCaptionColor) {
		test.Errorf("FromOffset > 0 did not preserve step 0 caption on frame 0: got %v, expected green", firstCaptionColor)
	}
}
