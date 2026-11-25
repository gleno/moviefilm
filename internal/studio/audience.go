package studio

import (
	"context"
	"sync"

	"github.com/gleno/moviefilm/internal/film"
)

type Event struct {
	Kind   string  `json:"kind"`
	Track  string  `json:"track,omitzero"`
	State  *State  `json:"state,omitzero"`
	Clip   string  `json:"clip,omitzero"`
	Volume float64 `json:"volume,omitzero"`
	Offset float64 `json:"offset,omitzero"`
	Delay  float64 `json:"delay,omitzero"`
	Loop   bool    `json:"loop,omitzero"`
	Fade   float64 `json:"fade,omitzero"`
	Sounds []Event `json:"sounds,omitzero"`
}

const (
	stateEvent  = "state"
	voiceEvent  = "voice"
	soundEvent  = "sound"
	bedEvent    = "bed"
	bedEndEvent = "bedEnd"
	hushEvent   = "hush"
)

const eventsKept = 256

type _Audience struct {
	lock      sync.Mutex
	lastFrame _NumberedFrame
	framed    chan struct{}
	listeners map[chan Event]struct{}
}

type _NumberedFrame struct {
	jpeg   []byte
	number int
}

func newAudience() *_Audience {
	return &_Audience{framed: make(chan struct{}), listeners: map[chan Event]struct{}{}}
}

func (audience *_Audience) WriteFrame(frame film.Frame) error {
	audience.lock.Lock()
	defer audience.lock.Unlock()
	audience.lastFrame = _NumberedFrame{jpeg: frame.Jpeg, number: audience.lastFrame.number + 1}
	close(audience.framed)
	audience.framed = make(chan struct{})
	return nil
}

func (audience *_Audience) Close() error { return nil }

func (audience *_Audience) frameAfter(ctx context.Context, seen int) (_NumberedFrame, error) {
	for {
		audience.lock.Lock()
		lastFrame, framed := audience.lastFrame, audience.framed
		audience.lock.Unlock()
		if lastFrame.number != seen && lastFrame.number > 0 {
			return lastFrame, nil
		}
		select {
		case <-framed:
		case <-ctx.Done():
			return _NumberedFrame{}, ctx.Err()
		}
	}
}

func (audience *_Audience) listenAfter(ctx context.Context, heard []Event) <-chan Event {
	listener := make(chan Event, eventsKept)
	for _, event := range heard {
		listener <- event
	}
	audience.lock.Lock()
	audience.listeners[listener] = struct{}{}
	audience.lock.Unlock()
	context.AfterFunc(ctx, func() { audience.drop(listener) })
	return listener
}

func (audience *_Audience) drop(listener chan Event) {
	audience.lock.Lock()
	defer audience.lock.Unlock()
	if _, listens := audience.listeners[listener]; listens {
		delete(audience.listeners, listener)
		close(listener)
	}
}

func (audience *_Audience) tell(event Event) {
	audience.lock.Lock()
	defer audience.lock.Unlock()
	for listener := range audience.listeners {
		select {
		case listener <- event:
		default:
			delete(audience.listeners, listener)
			close(listener)
		}
	}
}
