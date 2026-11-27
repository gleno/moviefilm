package stage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

type _ScaledTestVoice struct {
	perCharacter time.Duration
}

func (voice _ScaledTestVoice) SynthesizeVoice(_ context.Context, _ script.Voice, text string) (speech.Spoken, error) {
	runes := []rune(text)
	starts := make([]time.Duration, len(runes))
	for index := range runes {
		starts[index] = time.Duration(index) * voice.perCharacter
	}
	length := time.Duration(len(runes)) * voice.perCharacter
	return speech.Spoken{
		Clip:            sound.Clip{Audio: []byte("fake")},
		Length:          length,
		CharacterStarts: starts,
	}, nil
}

func TestSpeechCuesRunConcurrentlyAcrossMultiSayWaitAndPassComputedOverToTemplates(test *testing.T) {
	files := map[string]string{
		"mfs/recorder.tsx": `
import { useEffect } from "react";
export function Recorder({ state, over }: { state: string; over?: number }) {
  useEffect(() => {
    const log = ((window as unknown as { __overLog?: Array<{ state: string; over: number | null }> }).__overLog ??= []);
    log.push({ state, over: over ?? null });
  }, [state, over]);
  const color = state === "done" ? "#00ff00" : state === "mid" ? "#0000ff" : "#ff0000";
  return <div id="recorder" data-state={state} style={{ width: "100%", height: "100%", background: color }} />;
}
`,
		"mfs/badge.tsx": `
export function Badge({ state }: { state: string }) {
  return <div id="badge" data-state={state} style={{ width: "100%", height: "100%", background: "#ffff00" }} />;
}
`,
	}
	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  recorder:
    jsx: mfs/recorder.tsx
    states: [start, mid, done]
  badge:
    jsx: mfs/badge.tsx
    states: [on]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: true, file: false}
  scenes:
    - id: multi_cues
      layers:
        - name: card
          template: recorder
          state: start
        - name: badge
          template: badge
          state: on
          show: false
          place: {size: {width: 80, height: 40}, of: top right, x: 16, y: 16}
      steps:
        - parallel:
            - steps:
                - say: "First <@a> step."
                - wait: 200ms
                - say: "Second <@b> step, <@c> done."
            - steps:
                - wait: {cue: a}
                - layer: {name: card, state: mid, until: b}
                - layer: {name: card, state: done, until: c}
            - steps:
                - wait: {cue: a}
                - layer: {name: badge, show: true}
                - wait: {cue: c}
                - layer: {name: badge, show: false}
`
	opened, _ := openInlineStage(test, scriptBody, files)
	ctx := ioc.WithOverride(opened.ctx, ioc.As[speech.VoiceSynthesizer](_ScaledTestVoice{perCharacter: 40 * time.Millisecond}))
	planned, err := film.Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	scenePlay := planned[0].ScenePlay
	launch := scenePlay.Stretches[0].Steps[0]
	wantOver1 := (launch.Parallel.Cues["b"].At - launch.Parallel.Cues["a"].At).Milliseconds()
	wantOver2 := (launch.Parallel.Cues["c"].At - launch.Parallel.Cues["b"].At).Milliseconds()
	if wantOver1 <= 0 || wantOver2 <= 0 {
		test.Fatalf("expected positive computed overs, got %d and %d", wantOver1, wantOver2)
	}

	var recorded _RecordedPicture
	scenePlay.Strict = true
	played, err := opened.stage.PlayScene(ctx, scenePlay, &recorded)
	if err != nil {
		test.Fatalf("PlayScene failed: %v", err)
	}
	if len(played.StretchStarts) != 3 || len(played.StretchEnds) != 3 {
		test.Fatalf("expected 3 stretch starts/ends, got %d/%d", len(played.StretchStarts), len(played.StretchEnds))
	}

	rawLog, err := opened.stage.Evaluate(OnStage, `JSON.stringify(window.__overLog ?? [])`)
	if err != nil {
		test.Fatal(err)
	}
	logText := fmt.Sprint(rawLog)
	if !strings.Contains(logText, fmt.Sprintf(`"state":"mid","over":%d`, wantOver1)) {
		test.Fatalf("template did not receive computed over %d for mid: %s", wantOver1, logText)
	}
	if !strings.Contains(logText, fmt.Sprintf(`"state":"done","over":%d`, wantOver2)) {
		test.Fatalf("template did not receive computed over %d for done: %s", wantOver2, logText)
	}
	if last := recorded.colorAt(test, -1, 320, 180); !isGreen(last) {
		test.Errorf("final frame center = %v, want green (done state)", last)
	}
	if badgeCorner := recorded.colorAt(test, -1, 600, 30); isYellow(badgeCorner) {
		test.Errorf("badge was still yellow at scene end, expected hidden at cue c")
	}

	if err := opened.stage.HurryScene(ctx, scenePlay); err != nil {
		test.Fatalf("HurryScene failed: %v", err)
	}
	stateAfterHurry, err := opened.stage.Evaluate(OnStage, `document.getElementById("recorder")?.dataset?.state`)
	if err != nil {
		test.Fatal(err)
	}
	if stateAfterHurry != "done" {
		test.Errorf("after HurryScene card state = %v, want done", stateAfterHurry)
	}

	midTarget := scenePlay
	midTarget.From = film.Position{Stretch: 1, Step: 0}
	midTarget.FromOffset = 100 * time.Millisecond
	midShot, _, err := opened.stage.CaptureVirtualPoint(ctx, nil, midTarget)
	if err != nil {
		test.Fatalf("CaptureVirtualPoint mid-parallel failed: %v", err)
	}
	if midColor := decodeColorAt(test, midShot, 320, 180); !isBlue(midColor) {
		test.Errorf("mid-parallel CaptureVirtualPoint saw %v, want blue (mid state)", midColor)
	}
	if badgeMid := decodeColorAt(test, midShot, 600, 30); !isYellow(badgeMid) {
		test.Errorf("mid-parallel badge corner saw %v, want yellow (visible between cue a and c)", badgeMid)
	}

	slowCtx := ioc.WithOverride(opened.ctx, ioc.As[speech.VoiceSynthesizer](_ScaledTestVoice{perCharacter: 80 * time.Millisecond}))
	slowPlanned, err := film.Plan(slowCtx)
	if err != nil {
		test.Fatal(err)
	}
	slowScene := slowPlanned[0].ScenePlay
	slowLaunch := slowScene.Stretches[0].Steps[0]
	wantSlowOver1 := (slowLaunch.Parallel.Cues["b"].At - slowLaunch.Parallel.Cues["a"].At).Milliseconds()
	wantSlowOver2 := (slowLaunch.Parallel.Cues["c"].At - slowLaunch.Parallel.Cues["b"].At).Milliseconds()
	if wantSlowOver2 != 2*wantOver2 || wantSlowOver1 <= wantOver1 {
		test.Fatalf("re-voiced overs did not re-time: fast=(%d,%d) slow=(%d,%d)", wantOver1, wantOver2, wantSlowOver1, wantSlowOver2)
	}
	if _, err := opened.stage.Evaluate(OnStage, `window.__overLog = []`); err != nil {
		test.Fatal(err)
	}
	var slowRecorded _RecordedPicture
	slowScene.Strict = true
	if _, err := opened.stage.PlayScene(slowCtx, slowScene, &slowRecorded); err != nil {
		test.Fatalf("re-voiced PlayScene failed: %v", err)
	}
	slowLog, err := opened.stage.Evaluate(OnStage, `JSON.stringify(window.__overLog ?? [])`)
	if err != nil {
		test.Fatal(err)
	}
	if !strings.Contains(fmt.Sprint(slowLog), fmt.Sprintf(`"state":"mid","over":%d`, wantSlowOver1)) {
		test.Fatalf("re-voiced template did not receive updated over %d: %s", wantSlowOver1, slowLog)
	}
}

func TestSpeechCuesDynamicReadyOnTimeAndOverrunDiagnostics(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		switch request.URL.Path {
		case "/soon":
			io.WriteString(response, `<!doctype html><meta charset="utf-8"><body style="margin:0;background:#eeeeee"><script>setTimeout(() => document.body.insertAdjacentHTML("beforeend", '<div id="ready">ok</div>'), 50);</script></body>`)
		case "/late":
			io.WriteString(response, `<!doctype html><meta charset="utf-8"><body style="margin:0;background:#eeeeee"><script>setTimeout(() => document.body.insertAdjacentHTML("beforeend", '<div id="ready">ok</div>'), 900);</script></body>`)
		}
	}))
	test.Cleanup(server.Close)

	files := map[string]string{
		"mfs/card.tsx": `
import { useEffect } from "react";
export function Card({ state, over }: { state: string; over?: number }) {
  useEffect(() => {
    (window as unknown as { __lastOver?: number | null }).__lastOver = over ?? null;
  }, [state, over]);
  const color = state === "done" ? "#00ff00" : "#0000ff";
  return <div id="card" data-state={state} style={{ width: "100%", height: "100%", background: color }} />;
}
`,
	}

	onTimeScript := fmt.Sprintf(`
voices:
  mascot: {provider: silent, model: none, id: none, default: true}
templates:
  card:
    jsx: mfs/card.tsx
    states: [start, done]
moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: on_time
      layers:
        - name: app
          browser: {url: %q}
        - name: card
          template: card
          state: start
          place: {size: {width: 120, height: 80}, of: top left, x: 16, y: 16}
      steps:
        - parallel:
            - say: "Wait a moment <@mid> before we finish <@end> cleanly."
            - steps:
                - wait: {ready: "#ready"}
                - wait: {cue: mid}
                - layer: {name: card, state: done, until: end}
    - id: dynamic_speaking
      layers:
        - name: app
          browser: {url: %q}
        - name: card
          template: card
          state: start
          place: {size: {width: 120, height: 80}, of: top left, x: 16, y: 16}
      steps:
        - parallel:
            - steps:
                - wait: {ready: "#ready"}
                - say: "Now <@hit> ready."
            - steps:
                - wait: {cue: hit}
                - layer: {name: card, state: done}
`, server.URL+"/soon", server.URL+"/soon")

	openedOnTime, _ := openInlineStage(test, onTimeScript, files)
	onTimeCtx := ioc.WithOverride(openedOnTime.ctx, ioc.As[speech.VoiceSynthesizer](_ScaledTestVoice{perCharacter: 40 * time.Millisecond}))
	onTimePlanned, err := film.Plan(onTimeCtx)
	if err != nil {
		test.Fatal(err)
	}

	onTimeScene := onTimePlanned[0].ScenePlay
	onTimeScene.Strict = true
	var onTimeRecorded _RecordedPicture
	onTimePlayed, err := openedOnTime.stage.PlayScene(onTimeCtx, onTimeScene, &onTimeRecorded)
	if err != nil {
		test.Fatalf("on-time dynamic ready scene failed under strict: %v", err)
	}
	for _, diagnostic := range onTimePlayed.Diagnostics {
		if diagnostic.Code == "cue-overrun" {
			test.Fatalf("unexpected cue-overrun diagnostic on on-time scene: %+v", diagnostic)
		}
	}
	lastOver, err := openedOnTime.stage.Evaluate(OnStage, `window.__lastOver`)
	if err != nil {
		test.Fatal(err)
	}
	var overMs float64
	switch value := lastOver.(type) {
	case float64:
		overMs = value
	case int:
		overMs = float64(value)
	}
	if overMs <= 0 {
		test.Fatalf("expected positive runtime computed over on on-time dynamic until, got %#v", lastOver)
	}

	dynSpeakScene := onTimePlanned[1].ScenePlay
	dynSpeakScene.Strict = true
	var dynSpeakRecorded _RecordedPicture
	if _, err := openedOnTime.stage.PlayScene(onTimeCtx, dynSpeakScene, &dynSpeakRecorded); err != nil {
		test.Fatalf("dynamic speaking ready cue wait failed: %v", err)
	}
	if corner := dynSpeakRecorded.colorAt(test, -1, 50, 50); !isGreen(corner) {
		test.Errorf("dynamic speaking cue card color = %v, want green", corner)
	}

	overrunScript := fmt.Sprintf(`
voices:
  mascot: {provider: silent, model: none, id: none, default: true}
templates:
  card:
    jsx: mfs/card.tsx
    states: [start, done]
moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: overrun
      layers:
        - name: app
          browser: {url: %q}
        - name: card
          template: card
          state: start
          place: {size: {width: 120, height: 80}, of: top left, x: 16, y: 16}
      steps:
        - parallel:
            - say: "Hi <@early> ok <@done>."
            - steps:
                - wait: {ready: "#ready"}
                - wait: {cue: early}
                - layer: {name: card, state: done, until: done}
`, server.URL+"/late")

	openedOverrun, _ := openInlineStage(test, overrunScript, files)
	overrunCtx := ioc.WithOverride(openedOverrun.ctx, ioc.As[speech.VoiceSynthesizer](_ScaledTestVoice{perCharacter: 40 * time.Millisecond}))
	overrunPlanned, err := film.Plan(overrunCtx)
	if err != nil {
		test.Fatal(err)
	}

	var overrunRecorded _RecordedPicture
	nonStrict := overrunPlanned[0].ScenePlay
	nonStrict.Strict = false
	overrunPlayed, err := openedOverrun.stage.PlayScene(overrunCtx, nonStrict, &overrunRecorded)
	if err != nil {
		test.Fatalf("non-strict overrun scene failed unexpectedly: %v", err)
	}
	overrunCount := 0
	for _, diagnostic := range overrunPlayed.Diagnostics {
		if diagnostic.Severity == "warning" && diagnostic.Code == "cue-overrun" {
			overrunCount++
		}
	}
	if overrunCount < 2 {
		test.Fatalf("expected cue-overrun warnings for wait and until, got %+v", overrunPlayed.Diagnostics)
	}
	if corner := overrunRecorded.colorAt(test, -1, 50, 50); !isGreen(corner) {
		test.Errorf("overrun scene card color = %v, want green (clamped to 0 and still applied)", corner)
	}

	strict := overrunPlanned[0].ScenePlay
	strict.Strict = true
	var strictRecorded _RecordedPicture
	if _, err := openedOverrun.stage.PlayScene(overrunCtx, strict, &strictRecorded); err == nil || !strings.Contains(err.Error(), "cue-overrun") {
		test.Fatalf("strict overrun PlayScene err = %v, want cue-overrun failure", err)
	}
}
