package studio

import (
	"context"
	"sync"
	"time"
)

type _Clock struct {
	lock     sync.Mutex
	isPaused bool
	pausedAt time.Time
	behind   time.Duration
	held     int
	active   int
	changed  chan struct{}
}

func newPausedClock() *_Clock {
	return &_Clock{isPaused: true, pausedAt: time.Now(), active: 1, changed: make(chan struct{})}
}

func (clock *_Clock) Now() time.Time {
	clock.lock.Lock()
	defer clock.lock.Unlock()
	return clock.now()
}

func (clock *_Clock) now() time.Time {
	if clock.isPaused {
		return clock.pausedAt.Add(-clock.behind)
	}
	return time.Now().Add(-clock.behind)
}

func (clock *_Clock) SleepUntil(ctx context.Context, at time.Time) error {
	isHeld := false
	defer func() { clock.letGo(isHeld) }()
	for {
		clock.lock.Lock()
		waiting := _Waiting{remaining: at.Sub(clock.now()), isPaused: clock.isPaused, changed: clock.changed}
		isHeld = clock.hold(isHeld, waiting.isPaused && waiting.remaining > 0)
		clock.lock.Unlock()
		if waiting.remaining <= 0 {
			return nil
		}
		if err := awaitDueOrChanged(ctx, waiting); err != nil {
			return err
		}
	}
}

func (clock *_Clock) hold(wasHeld bool, isHeld bool) bool {
	switch {
	case isHeld && !wasHeld:
		clock.held++
		clock.change()
	case wasHeld && !isHeld:
		clock.held--
	}
	return isHeld
}

func (clock *_Clock) letGo(isHeld bool) {
	clock.lock.Lock()
	defer clock.lock.Unlock()
	clock.hold(isHeld, false)
}

type _Waiting struct {
	remaining time.Duration
	isPaused  bool
	changed   chan struct{}
}

func awaitDueOrChanged(ctx context.Context, waiting _Waiting) error {
	var due <-chan time.Time
	if !waiting.isPaused {
		timer := time.NewTimer(waiting.remaining)
		defer timer.Stop()
		due = timer.C
	}
	select {
	case <-due:
		return nil
	case <-waiting.changed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (clock *_Clock) AdjustActive(delta int) {
	clock.lock.Lock()
	defer clock.lock.Unlock()
	if clock.active <= 0 {
		clock.active = 1
	}
	clock.active += delta
	if clock.active < 1 {
		clock.active = 1
	}
	if delta < 0 {
		clock.change()
	}
}

func (clock *_Clock) awaitStillness(ctx context.Context, done <-chan struct{}) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		clock.lock.Lock()
		isStill := !clock.isPaused || clock.held >= max(clock.active, 1)
		changed := clock.changed
		clock.lock.Unlock()
		if isStill {
			return nil
		}
		select {
		case <-changed:
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (clock *_Clock) pause() {
	clock.lock.Lock()
	defer clock.lock.Unlock()
	if clock.isPaused {
		return
	}
	clock.isPaused, clock.pausedAt = true, time.Now()
	clock.change()
}

func (clock *_Clock) resume() {
	clock.lock.Lock()
	defer clock.lock.Unlock()
	if !clock.isPaused {
		return
	}
	clock.behind += time.Since(clock.pausedAt)
	clock.isPaused = false
	clock.change()
}

func (clock *_Clock) change() {
	close(clock.changed)
	clock.changed = make(chan struct{})
}

func (clock *_Clock) paused() bool {
	clock.lock.Lock()
	defer clock.lock.Unlock()
	return clock.isPaused
}
