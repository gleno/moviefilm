package stage

import (
	"context"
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
	camera, err := opened.stage.startFilming(clock, recorded, nil, false, func(error) {})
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
