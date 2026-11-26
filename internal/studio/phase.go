package studio

import (
	"context"
	"maps"
	"slices"
	"sync"
)

type _Snapshot interface {
	place() _Place
	report() State
	sounding() []Event
}

type _Phase interface {
	capture() _Snapshot
	awaitStillness(ctx context.Context) error
	leave()
}

type _Place struct {
	show *_Show
	at   Position
}

func (place _Place) place() _Place { return place }

func (place _Place) stateAs(status string) State {
	return State{
		Status:   status,
		Position: place.at,
		Size:     place.show.loaded.Moviefilm.Size,
		Scenes:   place.show.sceneStates(),
		Anchors:  place.show.anchorInfos(),
		Clips:    slices.Sorted(maps.Keys(place.show.clips)),
	}
}

func (place _Place) sounding() []Event { return nil }

func (place _Place) awaitStillness(ctx context.Context) error { return ctx.Err() }

func (place _Place) leave() {}

type _Loading struct {
	_Place
	note string
}

func (loading _Loading) capture() _Snapshot { return loading }

func (loading _Loading) report() State {
	state := loading.stateAs(loadingStatus)
	state.Note = loading.note
	return state
}

type _Broken struct {
	_Place
	problem string
}

func (broken _Broken) capture() _Snapshot { return broken }

func (broken _Broken) report() State {
	state := broken.stateAs(brokenStatus)
	state.Problem = broken.problem
	return state
}

type _Showing struct {
	_Place
}

func (showing _Showing) capture() _Snapshot { return showing }

func (showing _Showing) report() State { return showing.stateAs(showingStatus) }

type _Filming struct {
	_Place
}

func (filming _Filming) capture() _Snapshot { return filming }

func (filming _Filming) report() State { return filming.stateAs(filmingStatus) }

type _RunUpdate struct {
	at      *Position
	playing *_PlayingStretch
}

type _Situation struct {
	audience       *_Audience
	transitionLock sync.Mutex
	lock           sync.Mutex
	generation     uint64
	phase          _Phase
}

func newSituation() *_Situation {
	return &_Situation{audience: newAudience(), phase: _Showing{_Place{show: &_Show{}}}}
}

func (situation *_Situation) enter(next _Phase) uint64 {
	situation.transitionLock.Lock()
	defer situation.transitionLock.Unlock()

	situation.lock.Lock()
	left := situation.phase
	situation.generation++
	situation.lock.Unlock()

	left.leave()

	situation.lock.Lock()
	situation.generation++
	generation := situation.generation
	if run, isRun := next.(*_Run); isRun {
		run.generation = generation
	}
	situation.phase = next
	state := situation.phase.capture().report()
	situation.audience.tell(Event{Kind: stateEvent, State: &state})
	situation.lock.Unlock()

	return generation
}

func (situation *_Situation) close() {
	situation.transitionLock.Lock()
	situation.lock.Lock()
	left := situation.phase
	place := left.capture().place()
	situation.generation++
	situation.lock.Unlock()

	left.leave()

	situation.lock.Lock()
	situation.generation++
	situation.phase = _Showing{_Place: place}
	situation.lock.Unlock()
	situation.transitionLock.Unlock()

	situation.audience.Close()
}

func (situation *_Situation) updateRun(generation uint64, change _RunUpdate) bool {
	situation.lock.Lock()
	defer situation.lock.Unlock()
	if situation.generation != generation {
		return false
	}
	run, isRun := situation.phase.(*_Run)
	if !isRun {
		return false
	}
	if change.at != nil {
		run.at = *change.at
	}
	if change.playing != nil {
		run.playing = change.playing
	}
	return true
}

func (situation *_Situation) finishRun(generation uint64, problem string) bool {
	situation.lock.Lock()
	defer situation.lock.Unlock()
	if situation.generation != generation {
		return false
	}
	run, isRun := situation.phase.(*_Run)
	if !isRun {
		return false
	}
	if problem != "" {
		run.problem = problem
	}
	run.ended = true
	return true
}

func (situation *_Situation) capture() _Snapshot {
	situation.lock.Lock()
	captured := situation.phase.capture()
	situation.lock.Unlock()
	return captured
}

func (situation *_Situation) awaitStillness(ctx context.Context) error {
	situation.lock.Lock()
	phase := situation.phase
	situation.lock.Unlock()
	return phase.awaitStillness(ctx)
}

func (situation *_Situation) place() _Place {
	return situation.capture().place()
}

func (situation *_Situation) state() State {
	return situation.capture().report()
}

func (situation *_Situation) snapshot() (State, _Place) {
	captured := situation.capture()
	return captured.report(), captured.place()
}

func (situation *_Situation) publish() {
	situation.lock.Lock()
	state := situation.phase.capture().report()
	situation.audience.tell(Event{Kind: stateEvent, State: &state})
	situation.lock.Unlock()
}

func (situation *_Situation) publishFor(generation uint64) {
	situation.lock.Lock()
	if situation.generation != generation {
		situation.lock.Unlock()
		return
	}
	state := situation.phase.capture().report()
	situation.audience.tell(Event{Kind: stateEvent, State: &state})
	situation.lock.Unlock()
}

func (situation *_Situation) tellFor(generation uint64, events ...Event) {
	situation.lock.Lock()
	if situation.generation != generation {
		situation.lock.Unlock()
		return
	}
	for _, event := range events {
		situation.audience.tell(event)
	}
	situation.lock.Unlock()
}

func (situation *_Situation) listen(ctx context.Context) <-chan Event {
	situation.lock.Lock()
	captured := situation.phase.capture()
	state := captured.report()
	backlog := append([]Event{{Kind: stateEvent, State: &state}, {Kind: hushEvent}}, captured.sounding()...)
	listener, watch := situation.audience.register(backlog)
	situation.lock.Unlock()
	watch(ctx)
	return listener
}
