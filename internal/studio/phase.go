package studio

import (
	"context"
	"maps"
	"slices"
	"sync"
)

type _Phase interface {
	place() _Place
	report() State
	sounding() []Event
	awaitStillness(ctx context.Context)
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

func (place _Place) awaitStillness(context.Context) {}

func (place _Place) leave() {}

type _Loading struct {
	_Place
	note string
}

func (loading _Loading) report() State {
	state := loading.stateAs(loadingStatus)
	state.Note = loading.note
	return state
}

type _Broken struct {
	_Place
	problem string
}

func (broken _Broken) report() State {
	state := broken.stateAs(brokenStatus)
	state.Problem = broken.problem
	return state
}

type _Showing struct {
	_Place
}

func (showing _Showing) report() State { return showing.stateAs(showingStatus) }

type _Filming struct {
	_Place
}

func (filming _Filming) report() State { return filming.stateAs(filmingStatus) }

type _Situation struct {
	audience *_Audience
	lock     sync.Mutex
	phase    _Phase
}

func newSituation() *_Situation {
	return &_Situation{audience: newAudience(), phase: _Showing{_Place{show: &_Show{}}}}
}

func (situation *_Situation) enter(next _Phase) {
	situation.lock.Lock()
	left := situation.phase
	situation.phase = next
	situation.lock.Unlock()
	left.leave()
	situation.publish()
}

func (situation *_Situation) now() _Phase {
	situation.lock.Lock()
	defer situation.lock.Unlock()
	return situation.phase
}

func (situation *_Situation) place() _Place {
	situation.lock.Lock()
	defer situation.lock.Unlock()
	return situation.phase.place()
}

func (situation *_Situation) state() State {
	situation.lock.Lock()
	defer situation.lock.Unlock()
	return situation.phase.report()
}

func (situation *_Situation) publish() {
	state := situation.state()
	situation.audience.tell(Event{Kind: stateEvent, State: &state})
}

func (situation *_Situation) listen(ctx context.Context) <-chan Event {
	situation.lock.Lock()
	defer situation.lock.Unlock()
	state := situation.phase.report()
	backlog := append([]Event{{Kind: stateEvent, State: &state}, {Kind: hushEvent}}, situation.phase.sounding()...)
	return situation.audience.listenAfter(ctx, backlog)
}
