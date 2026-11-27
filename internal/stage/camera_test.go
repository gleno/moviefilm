package stage

import (
	"context"
	"encoding/base64"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/film"
)

func capturedAt(at time.Time) playwright.OnFrame {
	return playwright.OnFrame{Data: []byte{1}, Timestamp: float64(at.UnixMicro()) / 1000}
}

func TestWatchedFramesKeepTheSpacingTheBrowserCapturedThemWith(test *testing.T) {
	recorded := &_RecordedPicture{}
	watcher := &_Watcher{picture: recorded}
	captured := time.Now().Add(-time.Hour)

	watcher.take(capturedAt(captured))
	watcher.take(capturedAt(captured.Add(120 * time.Millisecond)))

	frames := recorded.frames
	if len(frames) != 2 || frames[0].At != 0 || frames[1].At < 119*time.Millisecond || frames[1].At > 121*time.Millisecond {
		test.Errorf("the frames are placed at %v", atsOf(frames))
	}
}

func TestAStoppedWatcherTakesNoMoreFrames(test *testing.T) {
	recorded := &_RecordedPicture{}
	watcher := &_Watcher{picture: recorded}
	watcher.take(capturedAt(time.Now()))

	if err := watcher.stop(); err != nil {
		test.Fatal(err)
	}
	watcher.take(capturedAt(time.Now()))

	if len(recorded.frames) != 1 {
		test.Errorf("a stopped watcher wrote %d frames", len(recorded.frames))
	}
}

func atsOf(frames []film.Frame) []time.Duration {
	var ats []time.Duration
	for _, frame := range frames {
		ats = append(ats, frame.At)
	}
	return ats
}

func TestTheFilmClockStandsStillUntilAFrameIsTaken(test *testing.T) {
	clock := newFrameClock(50)
	before := clock.Now()
	time.Sleep(30 * time.Millisecond)

	if passed := clock.Now().Sub(before); passed != 0 {
		test.Errorf("with no frame taken the film clock moved by %s", passed)
	}
	clock.step()
	if passed := clock.Now().Sub(before); passed != 20*time.Millisecond {
		test.Errorf("one frame at 50 a second moved the film clock by %s", passed)
	}
}

func TestASleeperWakesWithTheFrameThatReachesItsTime(test *testing.T) {
	clock := newFrameClock(50)
	due := clock.Now().Add(50 * time.Millisecond)
	woke := make(chan int, 1)
	go func() {
		clock.SleepUntil(test.Context(), due)
		woke <- int(clock.length() / (20 * time.Millisecond))
	}()

	for range 2 {
		clock.step()
		select {
		case frames := <-woke:
			test.Fatalf("the sleeper woke after %d frames, before its time", frames)
		case <-time.After(30 * time.Millisecond):
		}
	}
	clock.step()

	select {
	case frames := <-woke:
		if frames != 3 {
			test.Errorf("the sleeper woke after %d frames", frames)
		}
	case <-time.After(2 * time.Second):
		test.Error("the sleeper never woke")
	}
}

func TestASleeperOnAFilmClockLeavesWhenItsWorkIsCancelled(test *testing.T) {
	clock := newFrameClock(50)
	ctx, cancel := context.WithCancel(test.Context())
	cancel()

	if err := clock.SleepUntil(ctx, clock.Now().Add(time.Second)); err == nil {
		test.Error("a cancelled sleeper slept on")
	}
}

func TestEndingACameraTwiceTellsTheSameLength(test *testing.T) {
	opened := openSteadyStage(test)
	clock := newFrameClock(steadyFramesPerSecond)
	recorded := &_RecordedPicture{}
	camera, err := opened.stage.startFilming(clock, recorded, nil, false, nil, func(error) {})
	if err != nil {
		test.Fatal(err)
	}
	if err := clock.SleepUntil(opened.ctx, clock.Now().Add(100*time.Millisecond)); err != nil {
		test.Fatal(err)
	}

	firstLength, firstErr := camera.end()
	secondLength, secondErr := camera.end()

	if firstErr != nil || secondErr != nil || firstLength != secondLength || firstLength < 100*time.Millisecond {
		test.Errorf("two ends told %s (%v) and %s (%v)", firstLength, firstErr, secondLength, secondErr)
	}
}

type _StubFrame struct {
	playwright.Frame
	evaluate func(expression string, arguments ...any) (any, error)
}

func (frame *_StubFrame) Evaluate(expression string, arguments ...any) (any, error) {
	if frame.evaluate == nil {
		return nil, nil
	}
	return frame.evaluate(expression, arguments...)
}

type _StubPage struct {
	playwright.Page
	main   playwright.Frame
	frames []playwright.Frame
}

func (page *_StubPage) MainFrame() playwright.Frame { return page.main }
func (page *_StubPage) Frames() []playwright.Frame  { return page.frames }

type _StubDevtools struct {
	playwright.CDPSession
	shot string
}

func (devtools *_StubDevtools) Send(method string, parameters map[string]any) (any, error) {
	return map[string]any{"data": devtools.shot}, nil
}

func TestCutPageClockStepReportsStoppedWithoutEvaluatingFrames(test *testing.T) {
	var calls atomic.Int32
	main := &_StubFrame{evaluate: func(expression string, arguments ...any) (any, error) {
		calls.Add(1)
		return nil, nil
	}}
	stage := &Stage{page: &_StubPage{main: main, frames: []playwright.Frame{main}}}
	cut := make(chan struct{})
	close(cut)

	stopped, err := stage.stepPageClocks(20*time.Millisecond, cut)
	if err != nil || !stopped {
		test.Fatalf("stepPageClocks on a cut camera returned stopped=%v err=%v", stopped, err)
	}
	if calls.Load() != 0 {
		test.Errorf("stepPageClocks evaluated %d frames after cut", calls.Load())
	}

	clock := newFrameClock(50)
	camera := &_Camera{stage: stage, clock: clock, cut: cut}
	if err := camera.film(); err != nil {
		test.Fatalf("camera.film on a cut camera failed: %v", err)
	}
	if clock.length() != 0 {
		test.Errorf("a cut camera advanced the film clock to %s", clock.length())
	}
	if calls.Load() != 0 {
		test.Errorf("a cut camera evaluated %d frames", calls.Load())
	}
}

func TestCutPageClockStepMidFlightWaitsForMainFrameBeforeReportingStopped(test *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseStep := func() { releaseOnce.Do(func() { close(release) }) }
	test.Cleanup(releaseStep)
	main := &_StubFrame{evaluate: func(expression string, arguments ...any) (any, error) {
		close(started)
		<-release
		return nil, nil
	}}
	stage := &Stage{page: &_StubPage{main: main, frames: []playwright.Frame{main}}}
	cut := make(chan struct{})

	type _StepAnswer struct {
		stopped bool
		err     error
	}
	answered := make(chan _StepAnswer, 1)
	go func() {
		stopped, err := stage.stepPageClocks(20*time.Millisecond, cut)
		answered <- _StepAnswer{stopped: stopped, err: err}
	}()

	<-started
	close(cut)

	select {
	case answer := <-answered:
		test.Fatalf("stepPageClocks returned before in-flight main frame evaluation completed: stopped=%v err=%v", answer.stopped, answer.err)
	case <-time.After(50 * time.Millisecond):
	}

	releaseStep()

	select {
	case answer := <-answered:
		if answer.err != nil || !answer.stopped {
			test.Errorf("mid-flight cut returned stopped=%v err=%v", answer.stopped, answer.err)
		}
	case <-time.After(2 * time.Second):
		test.Fatal("stepPageClocks did not stop after in-flight evaluation finished")
	}
}

func TestCameraStopFilmingWaitsForInFlightStepHeldEvaluation(test *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseStep := func() { releaseOnce.Do(func() { close(release) }) }
	test.Cleanup(releaseStep)

	main := &_StubFrame{evaluate: func(expression string, arguments ...any) (any, error) {
		if expression == stepHeldPageClock {
			close(started)
			<-release
		}
		return nil, nil
	}}
	stage := &Stage{page: &_StubPage{main: main, frames: []playwright.Frame{main}}}
	clock := newFrameClock(50)
	camera, err := stage.startFilming(clock, nil, nil, true, nil, func(error) {})
	if err != nil {
		test.Fatal(err)
	}

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		test.Fatal("camera never dispatched stepHeldPageClock")
	}

	type _StopAnswer struct {
		length time.Duration
		err    error
	}
	stopped := make(chan _StopAnswer, 1)
	go func() {
		length, stopErr := camera.stopFilming()
		stopped <- _StopAnswer{length: length, err: stopErr}
	}()

	select {
	case answer := <-stopped:
		test.Fatalf("stopFilming returned while stepHeldPageClock was still in flight: length=%s err=%v", answer.length, answer.err)
	case <-time.After(50 * time.Millisecond):
	}

	releaseStep()

	select {
	case answer := <-stopped:
		if answer.err != nil {
			test.Fatalf("stopFilming failed: %v", answer.err)
		}
		if answer.length != 0 {
			test.Errorf("stopFilming reported length %s, want 0s", answer.length)
		}
	case <-time.After(2 * time.Second):
		test.Fatal("stopFilming did not return after stepHeldPageClock completed")
	}
}

func TestCameraCutMidStepDoesNotAdvanceClockBeyondCapturedFrames(test *testing.T) {
	var stepCalls atomic.Int32
	midStep := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseStep := func() { releaseOnce.Do(func() { close(release) }) }
	test.Cleanup(releaseStep)

	main := &_StubFrame{evaluate: func(expression string, arguments ...any) (any, error) {
		if expression == stepHeldPageClock && stepCalls.Add(1) == 2 {
			close(midStep)
			<-release
		}
		return nil, nil
	}}
	stage := &Stage{
		page:     &_StubPage{main: main, frames: []playwright.Frame{main}},
		devtools: &_StubDevtools{shot: base64.StdEncoding.EncodeToString([]byte{1})},
	}
	clock := newFrameClock(50)
	recorded := &_RecordedPicture{}
	camera, err := stage.startFilming(clock, recorded, nil, true, nil, func(error) {})
	if err != nil {
		test.Fatal(err)
	}

	select {
	case <-midStep:
	case <-time.After(2 * time.Second):
		test.Fatal("the camera never entered the second clock step")
	}

	type _EndAnswer struct {
		length time.Duration
		err    error
	}
	ended := make(chan _EndAnswer, 1)
	go func() {
		length, endErr := camera.end()
		ended <- _EndAnswer{length: length, err: endErr}
	}()

	select {
	case answer := <-ended:
		test.Fatalf("camera.end returned before in-flight step completed: length=%s err=%v", answer.length, answer.err)
	case <-time.After(50 * time.Millisecond):
	}

	releaseStep()

	var length time.Duration
	select {
	case answer := <-ended:
		if answer.err != nil {
			test.Fatalf("camera.end failed: %v", answer.err)
		}
		length = answer.length
	case <-time.After(2 * time.Second):
		test.Fatal("camera.end did not return after in-flight step completed")
	}

	expectedLength := film.FrameRate(50).LengthOf(1)
	if length != expectedLength {
		test.Errorf("camera cut mid-step reported length %s, want %s", length, expectedLength)
	}
	recorded.lock.Lock()
	frames := append([]film.Frame(nil), recorded.frames...)
	recorded.lock.Unlock()
	if len(frames) != 3 {
		test.Fatalf("camera recorded %d frames at %v, want 3", len(frames), atsOf(frames))
	}
	if frames[0].At != 0 || frames[1].At != expectedLength || frames[2].At != expectedLength {
		test.Errorf("camera placed frames at %v, want [0s %s %s]", atsOf(frames), expectedLength, expectedLength)
	}
}

func TestCameraInEveryFrameWithoutMainFrameDoesNotDeadlock(test *testing.T) {
	var childCalls atomic.Int32
	main := &_StubFrame{}
	child := &_StubFrame{evaluate: func(expression string, arguments ...any) (any, error) {
		childCalls.Add(1)
		return nil, nil
	}}

	stageWithoutMain := &Stage{page: &_StubPage{main: main, frames: []playwright.Frame{child}}}
	done := make(chan error, 1)
	go func() {
		stopped, err := stageWithoutMain.inEveryFrame(nil, holdPageClock)
		if stopped {
			test.Errorf("inEveryFrame with nil cut reported stopped")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			test.Errorf("inEveryFrame without main frame failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		test.Fatal("inEveryFrame deadlocked when main frame was absent")
	}
	if childCalls.Load() != 1 {
		test.Errorf("child frame was evaluated %d times, want 1", childCalls.Load())
	}

	stageEmpty := &Stage{page: &_StubPage{main: main}}
	emptyDone := make(chan error, 1)
	go func() {
		stopped, err := stageEmpty.inEveryFrame(nil, holdPageClock)
		if stopped {
			test.Errorf("inEveryFrame on empty frames reported stopped")
		}
		emptyDone <- err
	}()
	select {
	case err := <-emptyDone:
		if err != nil {
			test.Errorf("inEveryFrame on empty frames failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		test.Fatal("inEveryFrame deadlocked on empty frames")
	}
}
