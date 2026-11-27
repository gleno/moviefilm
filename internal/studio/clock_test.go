package studio

import (
	"context"
	"testing"
	"time"
)

func TestAPausedClockStandsStillAndHoldsWhoeverSleepsOnIt(test *testing.T) {
	clock := newPausedClock()
	before := clock.Now()
	time.Sleep(30 * time.Millisecond)
	if clock.Now() != before {
		test.Errorf("a paused clock moved by %s", clock.Now().Sub(before))
	}

	woke := make(chan error, 1)
	go func() { woke <- clock.SleepUntil(test.Context(), before.Add(50*time.Millisecond)) }()
	if !clock.isStillWithin(test, time.Second) {
		test.Fatal("the clock never said that it holds a sleeper")
	}
	select {
	case <-woke:
		test.Fatal("the sleeper woke while the clock was paused")
	case <-time.After(150 * time.Millisecond):
	}

	resumed := time.Now()
	clock.resume()
	if err := <-woke; err != nil {
		test.Fatal(err)
	}
	if slept := time.Since(resumed); slept < 40*time.Millisecond || slept > 400*time.Millisecond {
		test.Errorf("after the clock resumed the sleeper slept %s of its 50ms", slept)
	}
}

func TestASleepThatIsAlreadyDueReturnsEvenWhilePaused(test *testing.T) {
	clock := newPausedClock()

	if err := clock.SleepUntil(test.Context(), clock.Now()); err != nil {
		test.Fatal(err)
	}
}

func TestPausingStopsASleepThatHadAlreadyBegun(test *testing.T) {
	clock := newPausedClock()
	clock.resume()
	woke := make(chan error, 1)
	go func() { woke <- clock.SleepUntil(test.Context(), clock.Now().Add(100*time.Millisecond)) }()
	time.Sleep(30 * time.Millisecond)

	clock.pause()

	if !clock.isStillWithin(test, time.Second) {
		test.Fatal("the clock never said that it holds the sleeper")
	}
	select {
	case <-woke:
		test.Fatal("the sleeper woke while the clock was paused")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestACancelledSleeperLeavesAPausedClock(test *testing.T) {
	clock := newPausedClock()
	ctx, cancel := context.WithCancel(test.Context())
	cancel()

	if err := clock.SleepUntil(ctx, clock.Now().Add(time.Hour)); err == nil {
		test.Error("the sleeper slept on")
	}
}

func (clock *_Clock) isStillWithin(test *testing.T, length time.Duration) bool {
	ctx, cancel := context.WithTimeout(test.Context(), length)
	defer cancel()
	return clock.awaitStillness(ctx, nil) == nil
}

func TestAPausedClockIsNotStillUntilASleeperIsHeld(test *testing.T) {
	clock := newPausedClock()

	if clock.isStillWithin(test, 100*time.Millisecond) {
		test.Fatal("a paused clock nobody sleeps on was said to be still")
	}
	go clock.SleepUntil(test.Context(), clock.Now().Add(time.Hour))
	if !clock.isStillWithin(test, time.Second) {
		test.Error("a paused clock holding a sleeper was never said to be still")
	}
}

func TestASleeperThatLeftNoLongerKeepsThePausedClockStill(test *testing.T) {
	clock := newPausedClock()
	ctx, cancel := context.WithCancel(test.Context())
	left := make(chan error, 1)
	go func() { left <- clock.SleepUntil(ctx, clock.Now().Add(time.Hour)) }()
	if !clock.isStillWithin(test, time.Second) {
		test.Fatal("a paused clock holding a sleeper was never said to be still")
	}

	cancel()
	<-left

	if clock.isStillWithin(test, 100*time.Millisecond) {
		test.Error("the clock was said to be still after its only sleeper left")
	}
}

func TestClockAwaitStillnessReturnsContextErrorWhenCancelled(test *testing.T) {
	clock := newPausedClock()
	ctx, cancel := context.WithCancel(test.Context())
	cancel()

	if err := clock.awaitStillness(ctx, nil); err != context.Canceled {
		test.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestPausedClockWithMultipleActiveBranchesIsNotStillUntilAllHoldOrFinish(test *testing.T) {
	clock := newPausedClock()
	clock.AdjustActive(1)

	firstCtx, cancelFirst := context.WithCancel(test.Context())
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		_ = clock.SleepUntil(firstCtx, clock.Now().Add(time.Hour))
	}()

	if clock.isStillWithin(test, 80*time.Millisecond) {
		test.Fatal("clock reported still with only one of two active branches held")
	}

	secondCtx, cancelSecond := context.WithCancel(test.Context())
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		_ = clock.SleepUntil(secondCtx, clock.Now().Add(time.Hour))
	}()

	if !clock.isStillWithin(test, time.Second) {
		test.Fatal("clock did not report still after both active branches held")
	}

	cancelSecond()
	<-secondDone

	if clock.isStillWithin(test, 80*time.Millisecond) {
		test.Fatal("clock reported still after second sleeper exited while two branches were active")
	}

	stillErr := make(chan error, 1)
	go func() {
		stillErr <- clock.awaitStillness(test.Context(), nil)
	}()

	select {
	case err := <-stillErr:
		test.Fatalf("awaitStillness returned before sibling branch finished: %v", err)
	case <-time.After(40 * time.Millisecond):
	}

	clock.AdjustActive(-1)

	select {
	case err := <-stillErr:
		if err != nil {
			test.Fatalf("awaitStillness returned error after sibling finished: %v", err)
		}
	case <-time.After(time.Second):
		test.Fatal("awaitStillness did not wake when AdjustActive(-1) reduced active count to held count")
	}

	clock.AdjustActive(-5)
	cancelFirst()
	<-firstDone

	if clock.isStillWithin(test, 80*time.Millisecond) {
		test.Fatal("clock reported still with zero held sleepers after negative AdjustActive clamp")
	}
}
