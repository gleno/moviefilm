package stage

import (
	"context"
	"encoding/base64"
	"sync"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

const filmedQuality = 100

type _FrameClock struct {
	frameRate film.FrameRate
	started   time.Time

	lock          sync.Mutex
	frames        int
	stepped       chan struct{}
	waiters       int
	active        int
	waiterArrived chan struct{}
}

func newFrameClock(frameRate film.FrameRate) *_FrameClock {
	return &_FrameClock{
		frameRate:     frameRate,
		started:       time.Now(),
		stepped:       make(chan struct{}),
		active:        1,
		waiterArrived: make(chan struct{}, 1),
	}
}

func (clock *_FrameClock) AdjustActive(delta int) {
	clock.lock.Lock()
	defer clock.lock.Unlock()
	if clock.active <= 0 {
		clock.active = 1
	}
	clock.active += delta
	if clock.active < 1 {
		clock.active = 1
	}
	if clock.waiters >= clock.active {
		select {
		case clock.waiterArrived <- struct{}{}:
		default:
		}
	}
}

func (clock *_FrameClock) Now() time.Time {
	return clock.started.Add(clock.length())
}

func (clock *_FrameClock) length() time.Duration {
	clock.lock.Lock()
	defer clock.lock.Unlock()
	return clock.frameRate.LengthOf(clock.frames)
}

func (clock *_FrameClock) SleepUntil(ctx context.Context, at time.Time) error {
	for {
		clock.lock.Lock()
		now, stepped := clock.started.Add(clock.frameRate.LengthOf(clock.frames)), clock.stepped
		if !at.After(now) {
			clock.lock.Unlock()
			return nil
		}
		if err := ctx.Err(); err != nil {
			clock.lock.Unlock()
			return err
		}
		clock.waiters++
		if clock.waiters >= max(clock.active, 1) {
			select {
			case clock.waiterArrived <- struct{}{}:
			default:
			}
		}
		clock.lock.Unlock()
		select {
		case <-stepped:
		case <-ctx.Done():
			clock.lock.Lock()
			if clock.stepped == stepped && clock.waiters > 0 {
				clock.waiters--
			}
			clock.lock.Unlock()
			return ctx.Err()
		}
	}
}

func (clock *_FrameClock) waitForSleeper(cut <-chan struct{}) bool {
	for {
		if isCut(cut) {
			return false
		}
		clock.lock.Lock()
		if clock.waiters >= max(clock.active, 1) {
			clock.lock.Unlock()
			return true
		}
		clock.lock.Unlock()
		select {
		case <-clock.waiterArrived:
		case <-cut:
			return false
		}
	}
}

func (clock *_FrameClock) step() {
	clock.lock.Lock()
	defer clock.lock.Unlock()
	clock.frames++
	clock.waiters = 0
	close(clock.stepped)
	clock.stepped = make(chan struct{})
}

type _Camera struct {
	stage          *Stage
	picture        film.Picture
	clock          *_FrameClock
	transition     *script.Transition
	fast           bool
	captureClosing bool
	maxLength      *time.Duration
	lastShot       []byte
	cut            chan struct{}
	filmed         chan error
	stopFilming    func() (time.Duration, error)
	end            func() (time.Duration, error)
}

func (stage *Stage) startFilming(clock *_FrameClock, picture film.Picture, transition *script.Transition, fast bool, maxLength *time.Duration, fail context.CancelCauseFunc) (*_Camera, error) {
	return stage.startCamera(clock, picture, transition, fast, false, maxLength, fail)
}

func (stage *Stage) startCamera(clock *_FrameClock, picture film.Picture, transition *script.Transition, fast bool, captureClosing bool, maxLength *time.Duration, fail context.CancelCauseFunc) (*_Camera, error) {
	camera := &_Camera{stage: stage, picture: picture, clock: clock, transition: transition, fast: fast, captureClosing: captureClosing, maxLength: maxLength, cut: make(chan struct{}), filmed: make(chan error, 1)}
	camera.stopFilming = sync.OnceValues(camera.cutAndJoin)
	camera.end = sync.OnceValues(camera.stop)
	if err := stage.holdPageClocks(); err != nil {
		return nil, err
	}
	if err := camera.open(); err != nil {
		return nil, fault.Coalesce(err, stage.letPageClocksLive())
	}
	go func() {
		err := camera.film()
		if err != nil {
			fail(err)
			_ = camera.stage.letPageClocksLive()
		}
		camera.filmed <- err
	}()
	return camera, nil
}

func (camera *_Camera) open() error {
	if err := camera.stage.mountCurtain(camera.transition); err != nil {
		return err
	}
	if err := camera.takeFrame(); err != nil {
		return err
	}
	return camera.stage.liftCurtain(camera.transition)
}

func (camera *_Camera) film() error {
	frameRate := camera.clock.frameRate
	for frame := 1; ; frame++ {
		if isCut(camera.cut) {
			return nil
		}
		if camera.maxLength != nil && camera.clock.length() >= *camera.maxLength {
			<-camera.cut
			return nil
		}
		if camera.picture == nil && camera.fast {
			if !camera.clock.waitForSleeper(camera.cut) {
				return nil
			}
		}
		due := time.Now().Add(frameRate.LengthOf(1))
		stopped, err := camera.stage.stepPageClocks(frameRate.LengthOf(frame)-frameRate.LengthOf(frame-1), camera.cut)
		if err != nil {
			return err
		}
		if stopped {
			return nil
		}
		camera.clock.step()
		if !camera.fast && !camera.awaits(due) {
			return nil
		}
		if camera.fast && isCut(camera.cut) {
			return nil
		}
		if err := camera.takeFrame(); err != nil {
			return err
		}
	}
}

func (camera *_Camera) takeFrame() error {
	if camera.picture == nil {
		return nil
	}
	shot, err := camera.stage.shootFrame()
	if err != nil {
		return err
	}
	camera.lastShot = shot
	at := camera.clock.length()
	return camera.picture.WriteFrame(film.Frame{Jpeg: shot, At: at})
}

func (camera *_Camera) awaits(due time.Time) bool {
	if isCut(camera.cut) {
		return false
	}
	timer := time.NewTimer(time.Until(due))
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-camera.cut:
		return false
	}
}

func (camera *_Camera) cutAndJoin() (time.Duration, error) {
	close(camera.cut)
	filmErr := <-camera.filmed
	length := camera.clock.length()
	var lastErr error
	if filmErr == nil {
		if camera.picture != nil {
			if shot, err := camera.stage.shootFrame(); err == nil {
				camera.lastShot = shot
			}
			if len(camera.lastShot) > 0 {
				lastErr = camera.picture.WriteFrame(film.Frame{Jpeg: camera.lastShot, At: length})
			}
		} else if camera.captureClosing {
			if shot, err := camera.stage.shootFrame(); err == nil {
				camera.lastShot = shot
			} else {
				lastErr = err
			}
		}
	}
	return length, fault.Coalesce(filmErr, lastErr)
}

func (camera *_Camera) stop() (time.Duration, error) {
	length, err := camera.stopFilming()
	return length, fault.Coalesce(err, camera.stage.letPageClocksLive())
}

func (stage *Stage) shootFrame() ([]byte, error) {
	answer, err := stage.devtools.Send("Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": filmedQuality})
	if err != nil {
		return nil, fault.Wrap(err, "stage: taking a frame")
	}
	fields, _ := answer.(map[string]any)
	written, _ := fields["data"].(string)
	shot, err := base64.StdEncoding.DecodeString(written)
	if err != nil || len(shot) == 0 {
		return nil, fault.Wrapf(err, "stage: taking a frame: the browser answered %d bytes", len(shot))
	}
	return shot, nil
}
