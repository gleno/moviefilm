package studio

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/gleno/moviefilm/internal/film"
)

type _ObservedPhase struct {
	_Place
	status  string
	onLeave func()
}

func (phase _ObservedPhase) capture() _Snapshot { return phase }

func (phase _ObservedPhase) report() State { return phase.stateAs(phase.status) }

func (phase _ObservedPhase) leave() {
	if phase.onLeave != nil {
		phase.onLeave()
	}
}

func TestSituationLeavesOutgoingPhaseBeforeInstallingNext(test *testing.T) {
	situation := newSituation()
	show := &_Show{}
	var order []string
	var statusDuringLeave string

	outgoing := _ObservedPhase{
		_Place: _Place{show: show},
		status: playingStatus,
		onLeave: func() {
			statusDuringLeave = situation.state().Status
			order = append(order, "left")
		},
	}
	situation.enter(outgoing)

	events := situation.listen(test.Context())
	<-events
	<-events

	situation.enter(_Showing{_Place: _Place{show: show}})
	order = append(order, "entered")

	if statusDuringLeave != playingStatus {
		test.Fatalf("expected outgoing phase %q during leave(), saw %q", playingStatus, statusDuringLeave)
	}
	if len(order) != 2 || order[0] != "left" || order[1] != "entered" {
		test.Fatalf("unexpected leave/enter order: %v", order)
	}
	if got := situation.state().Status; got != showingStatus {
		test.Fatalf("expected status %q after enter, got %q", showingStatus, got)
	}

	select {
	case event := <-events:
		if event.Kind != stateEvent || event.State == nil || event.State.Status != showingStatus {
			test.Fatalf("expected %q state event, got %+v", showingStatus, event)
		}
	case <-time.After(time.Second):
		test.Fatal("timed out waiting for next phase state event")
	}

	runCtx, cancelRun := context.WithCancel(test.Context())
	runDone := make(chan struct{})
	runExited := false
	run := &_Run{
		situation: situation,
		clock:     newPausedClock(),
		show:      show,
		cancel:    cancelRun,
		done:      runDone,
	}
	situation.enter(run)
	go func() {
		<-runCtx.Done()
		runExited = true
		close(runDone)
	}()

	<-events
	situation.enter(_Filming{_Place: _Place{show: show}})

	if !runExited {
		test.Fatal("outgoing run did not finish before next phase was installed")
	}
	first := <-events
	second := <-events
	if first.Kind != hushEvent {
		test.Fatalf("expected hush event from leave() before next state event, got %+v", first)
	}
	if second.Kind != stateEvent || second.State == nil || second.State.Status != filmingStatus {
		test.Fatalf("expected filming state event after hush, got %+v", second)
	}
}

func TestSituationGenerationFencingIgnoresStaleRunUpdates(test *testing.T) {
	situation := newSituation()
	show := &_Show{}
	events := situation.listen(test.Context())
	<-events
	<-events

	done1 := make(chan struct{})
	close(done1)
	run1 := &_Run{
		situation: situation,
		clock:     newPausedClock(),
		show:      show,
		cancel:    func() {},
		done:      done1,
	}
	generation1 := situation.enter(run1)
	<-events

	updatedAt := Position{Scene: 1, Beat: 2}
	if !situation.updateRun(generation1, _RunUpdate{at: &updatedAt}) {
		test.Fatal("expected current generation updateRun to succeed")
	}
	if got := situation.place().at; got != updatedAt {
		test.Fatalf("expected position %+v, got %+v", updatedAt, got)
	}

	done2 := make(chan struct{})
	close(done2)
	run2 := &_Run{
		situation: situation,
		clock:     newPausedClock(),
		show:      show,
		at:        Position{Scene: 3, Beat: 4},
		cancel:    func() {},
		done:      done2,
	}
	generation2 := situation.enter(run2)
	<-events
	<-events

	staleAt := Position{Scene: 9, Beat: 9}
	if situation.updateRun(generation1, _RunUpdate{at: &staleAt}) {
		test.Fatal("expected stale generation updateRun to be ignored")
	}
	if situation.finishRun(generation1, "stale failure") {
		test.Fatal("expected stale generation finishRun to be ignored")
	}
	situation.tellFor(generation1, Event{Kind: soundEvent, Clip: "stale.mp3"})
	situation.publishFor(generation1)

	state, place := situation.snapshot()
	if place.at != (Position{Scene: 3, Beat: 4}) {
		test.Fatalf("stale update mutated active run position to %+v", place.at)
	}
	if state.Problem != "" {
		test.Fatalf("stale finishRun polluted active state problem: %q", state.Problem)
	}

	select {
	case unexpected := <-events:
		test.Fatalf("stale generation emitted event: %+v", unexpected)
	default:
	}

	nextAt := Position{Scene: 5, Beat: 1}
	if !situation.updateRun(generation2, _RunUpdate{at: &nextAt}) {
		test.Fatal("expected active generation updateRun to succeed")
	}
	if !situation.finishRun(generation2, "real failure") {
		test.Fatal("expected active generation finishRun to succeed")
	}
	situation.publishFor(generation2)

	state, place = situation.snapshot()
	if place.at != nextAt || state.Status != brokenStatus || state.Problem != "real failure" {
		test.Fatalf("active run finish produced unexpected snapshot: state=%+v place=%+v", state, place)
	}
	select {
	case event := <-events:
		if event.Kind != stateEvent || event.State == nil || event.State.Problem != "real failure" {
			test.Fatalf("unexpected published event: %+v", event)
		}
	case <-time.After(time.Second):
		test.Fatal("timed out waiting for active generation publish")
	}
}

func TestSituationConcurrentSnapshotAndListenHaveNoDataRaces(test *testing.T) {
	situation := newSituation()
	show := &_Show{}
	clock := newPausedClock()

	var group sync.WaitGroup
	stop := make(chan struct{})

	group.Add(1)
	go func() {
		defer group.Done()
		for index := range 40 {
			done := make(chan struct{})
			close(done)
			run := &_Run{
				situation: situation,
				clock:     clock,
				show:      show,
				at:        Position{Scene: index},
				cancel:    func() {},
				done:      done,
			}
			generation := situation.enter(run)
			at := Position{Scene: index, Beat: 1}
			situation.updateRun(generation, _RunUpdate{at: &at})
			situation.publishFor(generation)
			situation.finishRun(generation, "")
		}
		close(stop)
	}()

	for range 3 {
		group.Add(1)
		go func() {
			defer group.Done()
			for {
				select {
				case <-stop:
					return
				default:
					state, place := situation.snapshot()
					if state.Position != place.at {
						test.Errorf("inconsistent snapshot: state=%+v place=%+v", state.Position, place.at)
					}
					ctx, cancel := context.WithCancel(test.Context())
					channel := situation.listen(ctx)
					<-channel
					cancel()
				}
			}
		}()
	}

	group.Wait()
	situation.close()
}

func TestAudienceCloseUnblocksListenAfterAndFrameAfter(test *testing.T) {
	audience := newAudience()
	backlog := []Event{{Kind: hushEvent}}
	listenerOne := audience.listenAfter(context.Background(), backlog)
	listenerTwo := audience.listenAfter(context.Background(), nil)

	frameErr := make(chan error, 1)
	go func() {
		_, err := audience.frameAfter(context.Background(), 0)
		frameErr <- err
	}()

	time.Sleep(10 * time.Millisecond)
	if err := audience.Close(); err != nil {
		test.Fatalf("Close returned unexpected error: %v", err)
	}

	select {
	case err := <-frameErr:
		if err == nil {
			test.Fatal("expected frameAfter to return error on audience Close")
		}
	case <-time.After(time.Second):
		test.Fatal("frameAfter remained blocked after audience Close")
	}

	event, isOpen := <-listenerOne
	if !isOpen || event.Kind != hushEvent {
		test.Fatalf("expected buffered backlog event before close, got %+v (open=%v)", event, isOpen)
	}
	if _, stillOpen := <-listenerOne; stillOpen {
		test.Fatal("listenerOne was not closed after audience Close")
	}
	if _, stillOpen := <-listenerTwo; stillOpen {
		test.Fatal("listenerTwo was not closed after audience Close")
	}

	afterClose := audience.listenAfter(context.Background(), backlog)
	if _, stillOpen := <-afterClose; stillOpen {
		test.Fatal("listenAfter after Close did not return a closed channel")
	}
	if _, err := audience.frameAfter(context.Background(), 0); err == nil {
		test.Fatal("frameAfter after Close did not return an error")
	}
	if err := audience.WriteFrame(film.Frame{Jpeg: []byte{1, 2, 3}}); err != nil {
		test.Fatalf("WriteFrame after Close returned error: %v", err)
	}
	audience.tell(Event{Kind: hushEvent})
	if err := audience.Close(); err != nil {
		test.Fatalf("second Close returned error: %v", err)
	}
}

func TestAudienceListenAfterHandlesLargeBacklogWithoutBlocking(test *testing.T) {
	audience := newAudience()
	total := eventsKept + 100
	backlog := make([]Event, total)
	for index := range total {
		backlog[index] = Event{Kind: soundEvent, Delay: float64(index)}
	}

	done := make(chan (<-chan Event), 1)
	go func() {
		done <- audience.listenAfter(test.Context(), backlog)
	}()

	var listener <-chan Event
	select {
	case listener = <-done:
	case <-time.After(time.Second):
		test.Fatal("listenAfter blocked on backlog larger than eventsKept")
	}

	for index := range total {
		event := <-listener
		if event.Kind != soundEvent || event.Delay != float64(index) {
			test.Fatalf("backlog event %d mismatch: got %+v", index, event)
		}
	}

	audience.tell(Event{Kind: hushEvent})
	select {
	case event := <-listener:
		if event.Kind != hushEvent {
			test.Fatalf("expected live event after large backlog, got %+v", event)
		}
	case <-time.After(time.Second):
		test.Fatal("timed out waiting for live event after large backlog")
	}
}

func TestSessionReloadInvalidatesFilmedScenes(test *testing.T) {
	situation := newSituation()
	session := &_Session{
		opening:      Opening{ScriptPath: filepath.Join(test.TempDir(), "missing.jaml")},
		root:         test.Context(),
		clock:        newPausedClock(),
		situation:    situation,
		filmedScenes: map[int]film.FilmedScene{0: {}, 1: {}},
	}

	session.reload()

	if len(session.filmedScenes) != 0 {
		test.Fatalf("expected reload to clear filmedScenes, found %d entries", len(session.filmedScenes))
	}
	if _, err := session.assemble(test.Context(), ""); err == nil {
		test.Fatal("expected assemble to fail after reload cleared filmedScenes")
	}
}

func TestWatcherAwaitChangeExitsWhenClosedAndDrainsErrors(test *testing.T) {
	closedEvents := make(chan fsnotify.Event)
	close(closedEvents)
	closedWatcher := &fsnotify.Watcher{Events: closedEvents, Errors: make(chan error)}

	done := make(chan bool, 1)
	go func() {
		done <- awaitChangeThenQuiet(test.Context(), closedWatcher)
	}()

	select {
	case changed := <-done:
		if changed {
			test.Fatal("expected awaitChangeThenQuiet to return false for closed watcher")
		}
	case <-time.After(time.Second):
		test.Fatal("awaitChangeThenQuiet hung on closed watcher")
	}

	events := make(chan fsnotify.Event)
	errs := make(chan error)
	active := &fsnotify.Watcher{Events: events, Errors: errs}

	stopped := make(chan bool, 1)
	go func() {
		stopped <- awaitChangeThenQuiet(test.Context(), active)
	}()

	select {
	case errs <- errors.New("watch error"):
	case <-time.After(time.Second):
		test.Fatal("awaitChangeThenQuiet did not drain watcher.Errors before change")
	}

	select {
	case events <- fsnotify.Event{Name: "script.jaml"}:
	case <-time.After(time.Second):
		test.Fatal("awaitChangeThenQuiet did not read watcher.Events")
	}

	select {
	case errs <- errors.New("quiet watch error"):
	case <-time.After(time.Second):
		test.Fatal("awaitChangeThenQuiet did not drain watcher.Errors during quiet wait")
	}

	close(events)
	select {
	case changed := <-stopped:
		if changed {
			test.Fatal("expected awaitChangeThenQuiet to return false when Events closes during quiet wait")
		}
	case <-time.After(time.Second):
		test.Fatal("awaitChangeThenQuiet hung when Events closed during quiet wait")
	}
}
