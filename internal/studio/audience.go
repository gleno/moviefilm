package studio

import (
	"context"
	"errors"
	"sync"

	"github.com/gleno/moviefilm/internal/film"
)

var errStudioClosed = errors.New("the studio is closed")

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
	closed    bool
	lastFrame _NumberedFrame
	framed    chan struct{}
	listeners map[chan Event]func() bool
}

type _NumberedFrame struct {
	jpeg   []byte
	number int
}

func newAudience() *_Audience {
	return &_Audience{framed: make(chan struct{}), listeners: map[chan Event]func() bool{}}
}

func (audience *_Audience) WriteFrame(frame film.Frame) error {
	audience.lock.Lock()
	defer audience.lock.Unlock()
	if audience.closed {
		return nil
	}
	audience.lastFrame = _NumberedFrame{jpeg: frame.Jpeg, number: audience.lastFrame.number + 1}
	close(audience.framed)
	audience.framed = make(chan struct{})
	return nil
}

func (audience *_Audience) Close() error {
	audience.lock.Lock()
	if audience.closed {
		audience.lock.Unlock()
		return nil
	}
	audience.closed = true
	close(audience.framed)
	var stops []func() bool
	for listener, stop := range audience.listeners {
		delete(audience.listeners, listener)
		close(listener)
		if stop != nil {
			stops = append(stops, stop)
		}
	}
	audience.lock.Unlock()
	for _, stop := range stops {
		stop()
	}
	return nil
}

func (audience *_Audience) frameAfter(ctx context.Context, seen int) (_NumberedFrame, error) {
	for {
		audience.lock.Lock()
		closed, lastFrame, framed := audience.closed, audience.lastFrame, audience.framed
		audience.lock.Unlock()
		if closed {
			return _NumberedFrame{}, errStudioClosed
		}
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

func (audience *_Audience) register(heard []Event) (chan Event, func(context.Context)) {
	audience.lock.Lock()
	if audience.closed {
		audience.lock.Unlock()
		closed := make(chan Event)
		close(closed)
		return closed, func(context.Context) {}
	}
	listener := make(chan Event, max(eventsKept, len(heard)))
	for _, event := range heard {
		listener <- event
	}
	audience.listeners[listener] = nil
	audience.lock.Unlock()
	return listener, func(ctx context.Context) {
		stop := context.AfterFunc(ctx, func() { audience.drop(listener) })
		audience.lock.Lock()
		_, listens := audience.listeners[listener]
		if listens {
			audience.listeners[listener] = stop
		}
		audience.lock.Unlock()
		if !listens {
			stop()
		}
	}
}

func (audience *_Audience) listenAfter(ctx context.Context, heard []Event) <-chan Event {
	listener, watch := audience.register(heard)
	watch(ctx)
	return listener
}

func (audience *_Audience) drop(listener chan Event) {
	audience.lock.Lock()
	stop, listens := audience.listeners[listener]
	if listens {
		delete(audience.listeners, listener)
		close(listener)
	}
	audience.lock.Unlock()
	if listens && stop != nil {
		stop()
	}
}

func (audience *_Audience) tell(event Event) {
	audience.lock.Lock()
	if audience.closed {
		audience.lock.Unlock()
		return
	}
	var stops []func() bool
	for listener, stop := range audience.listeners {
		select {
		case listener <- event:
		default:
			delete(audience.listeners, listener)
			close(listener)
			if stop != nil {
				stops = append(stops, stop)
			}
		}
	}
	audience.lock.Unlock()
	for _, stop := range stops {
		stop()
	}
}
