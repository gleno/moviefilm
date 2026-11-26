package stage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"
	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

func TestHealthyLayerUpdatesPreserveReactStateAndDomNodeAcrossUpdates(test *testing.T) {
	files := map[string]string{
		"mfs/stateful.tsx": `
import { useEffect, useState } from "react";
export function Stateful({ state }: { state: string }) {
  const [mountId] = useState(() => {
    const win = window as unknown as { __mounts?: number };
    win.__mounts = (win.__mounts ?? 0) + 1;
    return win.__mounts;
  });
  useEffect(() => {
    const win = window as unknown as { __effectMounts?: number };
    win.__effectMounts = (win.__effectMounts ?? 0) + 1;
  }, []);
  const color = state === "blue" ? "#0000ff" : "#ff0000";
  return (
    <div id="stateful-node" data-mount-id={String(mountId)} style={{ width: "100%", height: "100%", background: color }}>
      {state}
    </div>
  );
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  stateful:
    jsx: mfs/stateful.tsx
    states: [red, blue]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: one
      layers:
        - name: box
          template: stateful
          state: red
      steps:
        - wait: 40ms
    - id: two
      layers:
        - keep: box
      steps:
        - layer: {name: box, state: blue}
        - wait: 40ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	if _, err := opened.play(opened.plan(test, 0)); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.stage.Evaluate(OnStage, `document.getElementById("stateful-node").dataset.domToken = "preserved"`); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.play(opened.plan(test, 1)); err != nil {
		test.Fatal(err)
	}

	mounts, err := opened.stage.Evaluate(OnStage, `window.__mounts`)
	if err != nil {
		test.Fatal(err)
	}
	if mounts != 1 {
		test.Errorf("healthy kept/updated layer remounted React state %v times, want 1", mounts)
	}
	effectMounts, err := opened.stage.Evaluate(OnStage, `window.__effectMounts`)
	if err != nil {
		test.Fatal(err)
	}
	if effectMounts != 1 {
		test.Errorf("healthy kept/updated layer re-ran mount useEffect %v times, want 1", effectMounts)
	}
	domToken, err := opened.stage.Evaluate(OnStage, `document.getElementById("stateful-node")?.dataset?.domToken`)
	if err != nil {
		test.Fatal(err)
	}
	if domToken != "preserved" {
		test.Errorf("healthy kept/updated layer replaced DOM node: domToken=%v", domToken)
	}
}

type _FailingPicture struct {
	failAt int32
	calls  atomic.Int32
	err    error
}

func (picture *_FailingPicture) WriteFrame(frame film.Frame) error {
	if picture.calls.Add(1) >= picture.failAt {
		return picture.err
	}
	return nil
}

func (picture *_FailingPicture) Close() error { return nil }

func TestFilmingErrorMidFrameUnblocksAfterPaintInsteadOfDeadlocking(test *testing.T) {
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

templates:
  swatch:
    jsx: mfs/swatch.tsx
    states: [red, blue]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: fail_mid_frame
      layers:
        - name: card
          template: swatch
          state: red
      steps:
        - layer: {name: card, state: blue}
        - wait: 500ms
`

	opened, _ := openInlineStage(test, scriptBody, files)
	plan := opened.plan(test, 0)
	expectedErr := fault.Sentinel("picture write failed")
	failing := &_FailingPicture{failAt: 2, err: expectedErr}

	done := make(chan error, 1)
	go func() {
		_, err := opened.stage.PlayScene(opened.ctx, plan, failing)
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, expectedErr) {
			test.Fatalf("PlayScene returned %v, want %v", err, expectedErr)
		}
	case <-time.After(10 * time.Second):
		test.Fatal("PlayScene deadlocked when camera.film failed while Perform awaited afterPaint")
	}

	if opened.stage.areClocksHeld() {
		test.Errorf("clocks remained held after filming failure")
	}
}

func TestStalePageErrorsAreClearedAtTransitionBoundaries(test *testing.T) {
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

	triggerIdlePageError := func(tag string) {
		test.Helper()
		if _, err := opened.stage.Evaluate(OnStage, fmt.Sprintf(`() => { setTimeout(() => { throw new Error(%q); }, 0); }`, tag)); err != nil {
			test.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			opened.stage.lock.Lock()
			recorded := slices.ContainsFunc(opened.stage.pageErrors, func(message string) bool {
				return strings.Contains(message, tag)
			})
			opened.stage.lock.Unlock()
			if recorded {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		test.Fatalf("idle pageerror %q was never recorded", tag)
	}

	triggerIdlePageError("stale-before-reload")
	if _, err := opened.stage.ReloadTemplates(opened.ctx); err != nil {
		test.Errorf("ReloadTemplates was poisoned by prior idle pageerror: %v", err)
	}

	triggerIdlePageError("stale-before-show-alone")
	if err := opened.stage.ShowAlone(Shown{Template: "clean"}); err != nil {
		test.Errorf("ShowAlone was poisoned by prior idle pageerror: %v", err)
	}

	triggerIdlePageError("stale-before-scene")
	if _, err := opened.play(opened.plan(test, 0)); err != nil {
		test.Errorf("PlayScene was poisoned by prior idle pageerror: %v", err)
	}

	triggerIdlePageError("stale-before-load")
	if _, err := opened.stage.Load(opened.ctx); err != nil {
		test.Errorf("Load was poisoned by prior idle pageerror: %v", err)
	}
}

func TestRevealingHiddenKeptLayerUpdatesZIndexAndResetsFullStageBox(test *testing.T) {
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
    - id: start_small
      layers:
        - name: card
          template: swatch
          state: red
          place: {size: {width: 120, height: 120}, x: 100, y: 100, of: "top left"}
      steps:
        - wait: 40ms
    - id: hidden_then_revealed_above
      layers:
        - name: bg
          template: swatch
          state: green
        - name: mid
          template: swatch
          state: blue
          place: {size: {width: 240, height: 240}, x: 50, y: 50, of: "top left"}
        - keep: card
          show: false
      steps:
        - layer: {name: card, show: true}
        - wait: 40ms
    - id: hidden_then_revealed_full
      layers:
        - keep: card
          show: false
      steps:
        - layer: {name: card, show: true}
        - wait: 40ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	if _, err := opened.play(opened.plan(test, 0)); err != nil {
		test.Fatal(err)
	}
	revealed, err := opened.play(opened.plan(test, 1))
	if err != nil {
		test.Fatalf("revealing hidden kept layer at higher zIndex failed: %v", err)
	}
	if seen := revealed.recorded.colorAt(test, -1, 160, 160); !isRed(seen) {
		test.Errorf("revealed kept layer stayed behind mid layer: color at (160,160) was %v, want red", seen)
	}
	zIndex, err := opened.stage.Evaluate(OnStage, `document.getElementById("moviefilm-layer-card")?.style?.zIndex`)
	if err != nil {
		test.Fatal(err)
	}
	if zIndex != "12" {
		test.Errorf("revealed kept layer zIndex was %v, want 12", zIndex)
	}

	if _, err := opened.play(opened.plan(test, 0)); err != nil {
		test.Fatal(err)
	}
	fullStagePlan := opened.plan(test, 2)
	fullStagePlan.KeptLayers = map[string]film.FoldedLayer{
		"card": {Name: "card", Template: "swatch", State: "red", Visible: false, Place: nil},
	}
	resetFullStage, err := opened.play(fullStagePlan)
	if err != nil {
		test.Fatalf("revealing hidden kept layer with nil place failed: %v", err)
	}
	if corner := resetFullStage.recorded.colorAt(test, -1, 560, 300); !isRed(corner) {
		test.Errorf("revealed kept layer with nil place did not reset to full stage: color at (560,300) was %v, want red", corner)
	}
}

func TestHoldNavigatedFrameSynchronizesWithLetPageClocksLive(test *testing.T) {
	var lock sync.Mutex
	var events []string
	var holdCalls atomic.Int32
	enteredHold := make(chan struct{})
	releaseHold := make(chan struct{})

	main := &_StubFrame{evaluate: func(expression string, arguments ...any) (any, error) {
		return nil, nil
	}}
	child := &_StubFrame{evaluate: func(expression string, arguments ...any) (any, error) {
		if expression == holdPageClock && holdCalls.Add(1) == 2 {
			close(enteredHold)
			<-releaseHold
		}
		lock.Lock()
		events = append(events, expression)
		lock.Unlock()
		return nil, nil
	}}
	stage := &Stage{page: &_StubPage{main: main, frames: []playwright.Frame{main, child}}}

	if err := stage.holdPageClocks(); err != nil {
		test.Fatal(err)
	}

	navDone := make(chan struct{})
	go func() {
		defer close(navDone)
		stage.holdNavigatedFrame(child)
	}()

	<-enteredHold

	liveDone := make(chan error, 1)
	go func() {
		liveDone <- stage.letPageClocksLive()
	}()
	time.Sleep(20 * time.Millisecond)
	close(releaseHold)

	<-navDone
	if err := <-liveDone; err != nil {
		test.Fatal(err)
	}

	lock.Lock()
	snapshot := slices.Clone(events)
	lock.Unlock()
	if len(snapshot) == 0 || snapshot[len(snapshot)-1] != livePageClock {
		test.Errorf("child frame ended frozen after interleaved navigation and letPageClocksLive: events=%v", snapshot)
	}

	var childEvents []string
	enteredLive := make(chan struct{})
	releaseLive := make(chan struct{})
	mainBlocked := &_StubFrame{evaluate: func(expression string, arguments ...any) (any, error) {
		if expression == livePageClock {
			close(enteredLive)
			<-releaseLive
		}
		return nil, nil
	}}
	childAfterLive := &_StubFrame{evaluate: func(expression string, arguments ...any) (any, error) {
		lock.Lock()
		childEvents = append(childEvents, expression)
		lock.Unlock()
		return nil, nil
	}}
	secondStage := &Stage{page: &_StubPage{main: mainBlocked, frames: []playwright.Frame{mainBlocked, childAfterLive}}}
	if err := secondStage.holdPageClocks(); err != nil {
		test.Fatal(err)
	}

	secondLiveDone := make(chan error, 1)
	go func() {
		secondLiveDone <- secondStage.letPageClocksLive()
	}()
	<-enteredLive

	secondNavDone := make(chan struct{})
	go func() {
		defer close(secondNavDone)
		secondStage.holdNavigatedFrame(childAfterLive)
	}()
	time.Sleep(20 * time.Millisecond)
	close(releaseLive)

	if err := <-secondLiveDone; err != nil {
		test.Fatal(err)
	}
	<-secondNavDone

	lock.Lock()
	secondSnapshot := slices.Clone(childEvents)
	lock.Unlock()
	if len(secondSnapshot) == 0 || secondSnapshot[len(secondSnapshot)-1] != livePageClock {
		test.Errorf("late holdNavigatedFrame re-froze frame after letPageClocksLive: events=%v", secondSnapshot)
	}
}

func TestPlayStretchStopAtShortCircuitsTypeAwaitReadyAndActionSounds(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, `<!doctype html><meta charset="utf-8"><input id="box" autofocus /><div id="ready">ready</div>`)
	}))
	test.Cleanup(server.Close)

	files := map[string]string{
		"mfs/swatch.tsx": `
export function Swatch({ state }: { state: string }) {
  const color = state === "green" ? "#00ff00" : state === "blue" ? "#0000ff" : "#ff0000";
  return <div style={{ width: "100%", height: "100%", background: color }}>{state}</div>;
}
`,
	}

	scriptBody := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

sounds:
  tap: {description: tap, duration: 500ms}

templates:
  swatch:
    jsx: mfs/swatch.tsx
    states: [red, blue, green]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: stop_short_circuit
      layers:
        - name: card
          template: swatch
          state: red
      steps:
        - layer: {name: card, state: blue, over: 500ms}
        - layer: {name: card, state: green}
    - id: type_stop
      layers:
        - name: app
          browser:
            url: ${config.app + "/page"}
            ready: "#ready"
      steps:
        - click: "#box"
        - type: {text: "abcdefgh", sound: tap}
    - id: ready_selector_stop
      layers:
        - name: app
          browser:
            url: ${config.app + "/page"}
            ready: "#ready"
      steps:
        - wait: {ready: "#never-appears"}
    - id: ready_expression_stop
      layers:
        - name: app
          browser:
            url: ${config.app + "/page"}
            ready: "#ready"
      steps:
        - wait: {ready: "${ (text, url) => text.includes('never-appears') }"}
`, server.URL)

	opened, _ := openInlineStage(test, scriptBody, files)

	stretchPlan := opened.plan(test, 0)
	combinedSteps := append(append([]film.StepPlay{}, stretchPlan.Stretches[0].Steps...), stretchPlan.Stretches[1].Steps...)
	combinedSteps[0].At = 0
	combinedSteps[1].At = 0
	stretchPlan.Stretches = []film.Stretch{{Length: 500 * time.Millisecond, Steps: combinedSteps}}
	stopAtZero := film.Position{Stretch: 0, Step: 0}
	stopOffset := 100 * time.Millisecond
	stretchPlan.To = &stopAtZero
	stretchPlan.ToOffset = &stopOffset
	stretchPlan.IncludeAtStop = true

	recorded := &_RecordedPicture{}
	played, err := opened.stage.filmPerformance(opened.ctx, stretchPlan, recorded, true)
	if err != nil {
		test.Fatal(err)
	}
	if seen := recorded.colorAt(test, -1, 320, 180); !isBlue(seen) {
		test.Errorf("step 1 ran after step 0 reached stopAt: final color was %v, want blue", seen)
	}
	if played.Length > 250*time.Millisecond {
		test.Errorf("stopped stretch ran for %s, want ~100ms", played.Length)
	}

	typePlan := opened.plan(test, 1)
	typeStepPos := film.Position{Stretch: len(typePlan.Stretches) - 1, Step: 0}
	typeStopOffset := 150 * time.Millisecond
	typePlan.To = &typeStepPos
	typePlan.ToOffset = &typeStopOffset
	typePlan.IncludeAtStop = true
	typePlayed, err := opened.stage.filmPerformance(opened.ctx, typePlan, nil, true)
	if err != nil {
		test.Fatal(err)
	}
	for _, sounded := range typePlayed.ActionSounds {
		if sounded.At > typePlayed.Length+40*time.Millisecond {
			test.Errorf("ActionSounded emitted past stopAt: sound at %s, scene length %s", sounded.At, typePlayed.Length)
		}
	}
	if len(typePlayed.ActionSounds) >= 8 {
		test.Errorf("expected fewer than 8 keystroke sounds when stopped at 150ms, got %d", len(typePlayed.ActionSounds))
	}
	typedText, err := opened.stage.Evaluate(InApp, `document.getElementById("box").value`)
	if err != nil {
		test.Fatal(err)
	}
	if value, _ := typedText.(string); len(value) >= 8 {
		test.Errorf("expected fewer than 8 characters typed before stopAt, got %q", value)
	}

	if _, err := opened.stage.Evaluate(InApp, `document.getElementById("box").value = ""`); err != nil {
		test.Fatal(err)
	}
	frameClock := newFrameClock(30)
	stopDeadline := frameClock.Now().Add(100 * time.Millisecond)
	var afterStopped bool
	hands := opened.stage.handsFor(opened.ctx)
	hands.clock = frameClock
	hands.stopAt = &stopDeadline
	hands.stopped = &afterStopped
	go func() {
		for range 5 {
			frameClock.step()
			time.Sleep(5 * time.Millisecond)
		}
	}()
	delayedType := script.TypeText{
		After: 500 * time.Millisecond,
		Keystrokes: []script.Keystroke{
			{Character: 'x', Lasts: 80 * time.Millisecond},
			{Character: 'y', Lasts: 80 * time.Millisecond},
		},
	}
	if err := delayedType.PerformWith(hands, script.InTime); err != nil {
		test.Fatal(err)
	}
	afterValue, err := opened.stage.Evaluate(InApp, `document.getElementById("box").value`)
	if err != nil {
		test.Fatal(err)
	}
	if afterValue != "" {
		test.Errorf("Type with After > stopAt still typed %q, want empty", afterValue)
	}
	if !afterStopped {
		test.Errorf("expected hands.stopped to be marked true after After > stopAt")
	}

	for _, sceneIndex := range []int{2, 3} {
		readyPlan := opened.plan(test, sceneIndex)
		readyPos := film.Position{Stretch: 0, Step: 0}
		readyStop := 120 * time.Millisecond
		readyPlan.To = &readyPos
		readyPlan.ToOffset = &readyStop
		readyPlan.IncludeAtStop = true
		done := make(chan error, 1)
		go func() {
			_, runErr := opened.stage.filmPerformance(opened.ctx, readyPlan, nil, true)
			done <- runErr
		}()
		select {
		case runErr := <-done:
			if runErr != nil {
				test.Fatalf("scene %d AwaitReady at stopAt failed: %v", sceneIndex, runErr)
			}
		case <-time.After(5 * time.Second):
			test.Fatalf("scene %d AwaitReady hung past stopAt", sceneIndex)
		}
	}
}

func TestEmptyStretchWithFromOffsetAdvancesBaseAt(test *testing.T) {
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
    - id: empty_stretch
      layers:
        - name: bg
          template: clean
      steps:
        - wait: 40ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	emptyPlan := opened.plan(test, 0)
	emptyPlan.Stretches = []film.Stretch{{Length: 600 * time.Millisecond}}
	emptyPlan.From = film.Position{Stretch: 0, Step: 0}
	emptyPlan.FromOffset = 400 * time.Millisecond

	played, err := opened.stage.filmPerformance(opened.ctx, emptyPlan, nil, true)
	if err != nil {
		test.Fatal(err)
	}
	if played.Length < 150*time.Millisecond || played.Length > 350*time.Millisecond {
		test.Errorf("empty stretch with FromOffset=400ms and Length=600ms played %s, want ~200ms", played.Length)
	}

	stopPos := film.Position{Stretch: 0, Step: 0}
	toOffset := 500 * time.Millisecond
	emptyPlan.To = &stopPos
	emptyPlan.ToOffset = &toOffset
	sliced, err := opened.stage.filmPerformance(opened.ctx, emptyPlan, nil, true)
	if err != nil {
		test.Fatal(err)
	}
	if sliced.Length < 60*time.Millisecond || sliced.Length > 200*time.Millisecond {
		test.Errorf("empty stretch slice 400ms..500ms played %s, want ~100ms", sliced.Length)
	}
}

func TestFromOffsetPreservesUpdateLayerOverAndParallelTimings(test *testing.T) {
	files := map[string]string{
		"mfs/animated.tsx": `
export function Animated({ state, over }: { state: string; over?: number }) {
  const win = window as unknown as { __seenOvers?: Array<number | undefined> };
  win.__seenOvers = win.__seenOvers ?? [];
  win.__seenOvers.push(over);
  const color = state === "blue" ? "#0000ff" : "#ff0000";
  return <div style={{ width: "100%", height: "100%", background: color }}>{state}</div>;
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  animated:
    jsx: mfs/animated.tsx
    states: [red, blue]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: over_offset
      layers:
        - name: card
          template: animated
          state: red
      steps:
        - layer: {name: card, state: blue, over: 1000ms}
    - id: parallel_offset
      layers:
        - name: card
          template: animated
          state: red
      steps:
        - parallel:
            - steps:
                - wait: 400ms
                - layer: {name: card, state: blue}
            - steps:
                - wait: 500ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	overPlan := opened.plan(test, 0)
	overPlan.From = film.Position{Stretch: 0, Step: 0}
	overPlan.FromOffset = 400 * time.Millisecond
	overPlayed, err := opened.stage.filmPerformance(opened.ctx, overPlan, nil, true)
	if err != nil {
		test.Fatal(err)
	}
	seenOver, err := opened.stage.Evaluate(OnStage, `window.__seenOvers?.[window.__seenOvers.length - 1]`)
	if err != nil {
		test.Fatal(err)
	}
	if seenOver != 1000 {
		test.Errorf("FromOffset > 0 zeroed UpdateLayer over: component received over=%v, want 1000", seenOver)
	}
	if overPlayed.Length < 500*time.Millisecond || overPlayed.Length > 750*time.Millisecond {
		test.Errorf("UpdateLayer(over=1000ms) from offset 400ms played %s, want ~600ms", overPlayed.Length)
	}

	parallelPlan := opened.plan(test, 1)
	parallelPlan.From = film.Position{Stretch: 0, Step: 0}
	parallelPlan.FromOffset = 150 * time.Millisecond
	parallelRecorded := &_RecordedPicture{}
	parallelPlayed, err := opened.stage.filmPerformance(opened.ctx, parallelPlan, parallelRecorded, true)
	if err != nil {
		test.Fatal(err)
	}
	if frameZero := parallelRecorded.colorAt(test, 0, 320, 180); !isRed(frameZero) {
		test.Errorf("FromOffset=150ms ran parallel post-400ms layer update prematurely: frame 0 was %v, want red", frameZero)
	}
	if frameLast := parallelRecorded.colorAt(test, -1, 320, 180); !isBlue(frameLast) {
		test.Errorf("parallel post-400ms layer update never ran after FromOffset=150ms: last frame was %v, want blue", frameLast)
	}
	if parallelPlayed.Length < 280*time.Millisecond || parallelPlayed.Length > 500*time.Millisecond {
		test.Errorf("parallel stretch from offset 150ms of 500ms played %s, want ~350ms", parallelPlayed.Length)
	}
}

func TestFromOffsetDoesNotBreakWithReloadedContext(test *testing.T) {
	dir := test.TempDir()
	writeFile(test, filepath.Join(dir, "mfs/clean.tsx"), `export function Clean() { return <div style={{ width: "100%", height: "100%", background: "#00ff00" }}>ok</div>; }`)
	scriptPath := filepath.Join(dir, "script.jaml")
	writeFile(test, scriptPath, `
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
`)
	ctx, cancel := context.WithTimeout(test.Context(), time.Minute)
	test.Cleanup(cancel)
	loaded, err := script.Load(ctx, scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	ctx = ioc.WithProvided(ctx, loaded)
	stage, err := Open(ctx)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { stage.Close() })
	stage.notePageError(fault.Sentinel("stale-before-density-reopen"))
	if err := stage.openPageAt(2); err != nil {
		test.Fatal(err)
	}
	if remaining := stage.takePageErrors(); len(remaining) != 0 {
		test.Errorf("openPageAt did not clear prior pageErrors: %v", remaining)
	}
}
