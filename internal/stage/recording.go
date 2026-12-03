package stage

import (
	"context"
	_ "embed"
	"encoding/json/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/gleno/fault"
	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

//go:embed runtime/cassette.ts
var cassetteRecorderSource string

var buildCassetteRecorder = sync.OnceValues(func() (string, error) {
	built := api.Transform(cassetteRecorderSource, api.TransformOptions{Loader: api.LoaderTS, Format: api.FormatIIFE, Target: api.ES2022})
	if len(built.Errors) > 0 {
		return "", fault.Errorf("stage: building the cassette recorder: %s", strings.Join(describe(built.Errors), "; "))
	}
	return string(built.Code), nil
})

var tapedCalls = map[string]bool{
	"mountLayer":   true,
	"updateLayer":  true,
	"hideLayer":    true,
	"unmountLayer": true,
	"clearLayers":  true,
	"placeApp":     true,
	"hideApp":      true,
	"resetApp":     true,
	"setCaption":   true,
	"drawCurtain":  true,
	"mountCurtain": true,
	"liftCurtain":  true,
	"dropCurtain":  true,
}

const struckKeyCall = "key"

type _Recording struct {
	lock           sync.Mutex
	now            func() time.Duration
	calls          []film.TapedCall
	cassetteActive bool
	cassetteEvents []film.CassetteEvent
	navLock        sync.Mutex
	navWait        sync.WaitGroup
}

func (stage *Stage) recordingNow() *_Recording {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	return stage.recording
}

func (stage *Stage) startRecording() *_Recording {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	if stage.recording == nil {
		stage.recording = &_Recording{}
	}
	return stage.recording
}

func (stage *Stage) stopRecording() *_Recording {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	recording := stage.recording
	stage.recording = nil
	return recording
}

func (recording *_Recording) currentTime() time.Duration {
	recording.lock.Lock()
	defer recording.lock.Unlock()
	if recording.now == nil {
		return 0
	}
	return recording.now()
}

func (recording *_Recording) isCassetteActive() bool {
	recording.lock.Lock()
	defer recording.lock.Unlock()
	return recording.cassetteActive
}

func (recording *_Recording) setCassetteActive(active bool) {
	recording.lock.Lock()
	defer recording.lock.Unlock()
	recording.cassetteActive = active
}

func (recording *_Recording) appendCassetteEvents(at time.Duration, events []film.CassetteEvent) {
	if len(events) == 0 {
		return
	}
	recording.lock.Lock()
	defer recording.lock.Unlock()
	for _, event := range events {
		event.At = at
		recording.cassetteEvents = append(recording.cassetteEvents, event)
	}
}

func (recording *_Recording) takeCassetteEvents() []film.CassetteEvent {
	recording.lock.Lock()
	defer recording.lock.Unlock()
	events := recording.cassetteEvents
	recording.cassetteEvents = nil
	return events
}

func (stage *Stage) tape(call string, arguments any) {
	recording := stage.recordingNow()
	if recording == nil {
		return
	}
	given, _ := arguments.([]any)
	recording.lock.Lock()
	defer recording.lock.Unlock()
	var at time.Duration
	if recording.now != nil {
		at = recording.now()
	}
	recording.calls = append(recording.calls, film.TapedCall{At: at, Call: call, Arguments: given})
}

func (recording *_Recording) timeBy(now func() time.Duration) {
	recording.lock.Lock()
	defer recording.lock.Unlock()
	recording.now = now
}

func (recording *_Recording) takeCalls() []film.TapedCall {
	recording.lock.Lock()
	defer recording.lock.Unlock()
	calls := recording.calls
	recording.calls = nil
	return calls
}

func (stage *Stage) hasBrowserLayer() bool {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	return stage.browserLayerName != ""
}

func (stage *Stage) startAppCassette(recording *_Recording) error {
	app, err := stage.requireApp()
	if err != nil {
		return err
	}
	recorder, err := buildCassetteRecorder()
	if err != nil {
		return err
	}
	recording.navLock.Lock()
	defer recording.navLock.Unlock()
	if _, err := app.Evaluate(recorder); err != nil {
		return fault.Wrap(err, "stage: installing the cassette recorder")
	}
	raw, err := app.Evaluate(`() => window.moviefilmCassette.start()`)
	if err != nil {
		return fault.Wrap(err, "stage: capturing the initial cassette snapshot")
	}
	payload, _ := raw.(string)
	var snapshot film.CassetteEvent
	if err := json.Unmarshal([]byte(payload), &snapshot); err != nil {
		return fault.Wrap(err, "stage: decoding the initial cassette snapshot")
	}
	recording.setCassetteActive(true)
	recording.appendCassetteEvents(recording.currentTime(), []film.CassetteEvent{snapshot})
	return nil
}

func (stage *Stage) captureNavigatedAppCassette(frame playwright.Frame, recording *_Recording) {
	if !recording.isCassetteActive() {
		return
	}
	_ = frame.WaitForLoadState(playwright.FrameWaitForLoadStateOptions{State: playwright.LoadStateLoad})
	if !recording.isCassetteActive() {
		return
	}
	recording.navLock.Lock()
	defer recording.navLock.Unlock()
	if !recording.isCassetteActive() {
		return
	}
	alreadyInstalled, err := frame.Evaluate(`() => Boolean(window.moviefilmCassette)`)
	if err != nil {
		return
	}
	if installed, ok := alreadyInstalled.(bool); ok && installed {
		return
	}
	recorder, err := buildCassetteRecorder()
	if err != nil {
		return
	}
	if _, err := frame.Evaluate(recorder); err != nil {
		return
	}
	raw, err := frame.Evaluate(`() => window.moviefilmCassette.start()`)
	if err != nil {
		return
	}
	payload, _ := raw.(string)
	var snapshot film.CassetteEvent
	if err := json.Unmarshal([]byte(payload), &snapshot); err != nil {
		return
	}
	recording.appendCassetteEvents(recording.currentTime(), []film.CassetteEvent{snapshot})
}

func (stage *Stage) flushAppCassette(recording *_Recording) {
	app, err := stage.requireApp()
	if err != nil {
		return
	}
	raw, err := app.Evaluate(`() => window.moviefilmCassette ? window.moviefilmCassette.flush() : "[]"`)
	if err != nil {
		return
	}
	if payload, ok := raw.(string); ok {
		stage.appendCassetteBatch(recording, payload)
	}
}

func (stage *Stage) receiveCassetteBatch(payload string) {
	recording := stage.recordingNow()
	if recording == nil || !recording.isCassetteActive() {
		return
	}
	stage.appendCassetteBatch(recording, payload)
}

func (stage *Stage) appendCassetteBatch(recording *_Recording, payload string) {
	if payload == "" || payload == "[]" {
		return
	}
	var batch []film.CassetteEvent
	if err := json.Unmarshal([]byte(payload), &batch); err != nil {
		return
	}
	recording.appendCassetteEvents(recording.currentTime(), batch)
}

func (stage *Stage) finishAppCassette(ctx context.Context, recording *_Recording) (*film.DomCassette, error) {
	if recording == nil || !recording.isCassetteActive() {
		return nil, nil
	}
	recording.navWait.Wait()
	if app, err := stage.requireApp(); err == nil {
		if raw, evalErr := app.Evaluate(`() => window.moviefilmCassette ? window.moviefilmCassette.stop() : "[]"`); evalErr == nil {
			if payload, ok := raw.(string); ok {
				stage.appendCassetteBatch(recording, payload)
			}
		}
	}
	recording.setCassetteActive(false)
	stage.assetWait.Wait()
	events := recording.takeCassetteEvents()
	if len(events) == 0 {
		return nil, nil
	}
	slices.SortStableFunc(events, func(left film.CassetteEvent, right film.CassetteEvent) int {
		if left.At < right.At {
			return -1
		}
		if left.At > right.At {
			return 1
		}
		return 0
	})
	assets := stage.resolveCassetteAssets(ctx, events)
	return &film.DomCassette{Events: events, Assets: assets}, nil
}

type PlaybackScripts struct {
	Clock  string
	Bundle string
}

func PlaybackScriptsOf(ctx context.Context, loaded script.Script) (PlaybackScripts, error) {
	clock, err := buildPageClock()
	if err != nil {
		return PlaybackScripts{}, err
	}
	bundle, err := bundleTemplates(ctx, loaded)
	if err != nil {
		return PlaybackScripts{}, err
	}
	return PlaybackScripts{Clock: clock, Bundle: bundle.code}, nil
}
