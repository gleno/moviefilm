package studio

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/stage"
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

func TestSituationListenNeverMissesConcurrentTransitions(test *testing.T) {
	situation := newSituation()
	show := &_Show{}
	const totalTransitions = 120
	const listenerCount = 24

	var group sync.WaitGroup
	start := make(chan struct{})
	group.Add(1)
	go func() {
		defer group.Done()
		<-start
		for step := 1; step <= totalTransitions; step++ {
			situation.enter(_Showing{_Place: _Place{show: show, at: Position{Scene: step}}})
		}
	}()

	for index := range listenerCount {
		group.Add(1)
		go func(slot int) {
			defer group.Done()
			<-start
			ctx, cancel := context.WithCancel(test.Context())
			defer cancel()
			channel := situation.listen(ctx)
			first := <-channel
			if first.Kind != stateEvent || first.State == nil {
				test.Errorf("listener %d expected initial state event, got %+v", slot, first)
				return
			}
			lastScene := first.State.Position.Scene
			deadline := time.After(3 * time.Second)
			for lastScene < totalTransitions {
				select {
				case event, isOpen := <-channel:
					if !isOpen {
						test.Errorf("listener %d closed at scene %d before %d", slot, lastScene, totalTransitions)
						return
					}
					if event.Kind != stateEvent || event.State == nil {
						continue
					}
					nextScene := event.State.Position.Scene
					if nextScene != lastScene+1 {
						test.Errorf("listener %d missed transition: jumped from %d to %d", slot, lastScene, nextScene)
						return
					}
					lastScene = nextScene
				case <-deadline:
					test.Errorf("listener %d stalled at scene %d before reaching %d", slot, lastScene, totalTransitions)
					return
				}
			}
		}(index)
	}

	close(start)
	group.Wait()
	situation.close()
}

func TestSessionReloadRecoversAfterSetupCrashAndCleansUpSetupWatch(test *testing.T) {
	root, cancelRoot := context.WithCancel(test.Context())
	defer cancelRoot()
	showRoot, cancelShows := context.WithCancelCause(root)

	stopSetupCalled := 0
	stopWatchCalled := 0
	situation := newSituation()
	session := &_Session{
		opening:      Opening{ScriptPath: filepath.Join(test.TempDir(), "missing.jaml")},
		root:         root,
		showRoot:     showRoot,
		cancelShows:  cancelShows,
		clock:        newPausedClock(),
		situation:    situation,
		filmedScenes: map[int]film.FilmedScene{},
		stopSetup: func() {
			stopSetupCalled++
		},
		stopSetupWatch: func() bool {
			stopWatchCalled++
			return true
		},
	}

	cancelShows(errors.New("served app crashed"))
	if session.showRoot.Err() == nil {
		test.Fatal("expected showRoot to be cancelled before reload")
	}

	session.reload()

	if stopWatchCalled != 1 {
		test.Errorf("expected stopSetupWatch called once on crash recovery reload, got %d", stopWatchCalled)
	}
	if stopSetupCalled != 1 {
		test.Errorf("expected stopSetup called once on crash recovery reload, got %d", stopSetupCalled)
	}
	if session.stopSetup != nil || session.stopSetupWatch != nil {
		test.Errorf("expected stopSetup and stopSetupWatch to be cleared after crash recovery")
	}
	if session.showRoot == nil || session.showRoot.Err() != nil {
		test.Fatalf("expected fresh uncancelled showRoot after reload, got err=%v", session.showRoot.Err())
	}

	var closeOrder []string
	session.stopSetupWatch = func() bool {
		closeOrder = append(closeOrder, "watch")
		return true
	}
	session.stopSetup = func() {
		closeOrder = append(closeOrder, "setup")
	}
	session.clearSetup()
	if len(closeOrder) != 2 || closeOrder[0] != "watch" || closeOrder[1] != "setup" {
		test.Fatalf("expected clearSetup to stop watch before setup, got %v", closeOrder)
	}
}

func TestRunTrackEventOfAndSoundingScheduleEndExitAgainstRemainingSceneTime(test *testing.T) {
	clip := sound.Clip{Audio: []byte("sting-audio"), Format: "wav"}
	exitTrack := &film.Track{
		Name:      "exit_sting",
		SoundName: "sting",
		Cue:       film.Cue{Clip: clip, Volume: 0.8},
		End:       script.EndExit,
	}
	show := &_Show{
		loaded: script.Script{
			Sounds: map[string]script.Sound{
				"sting": {Duration: script.Duration(time.Second)},
			},
		},
		plannedScenes: []film.PlannedScene{
			{
				SceneIndex: 0,
				ScenePlay: film.ScenePlay{
					Stretches: []film.Stretch{
						{Length: 2 * time.Second, Steps: []film.StepPlay{{At: 0}}},
						{Length: 3 * time.Second, Steps: []film.StepPlay{{At: 0}, {At: 500 * time.Millisecond}}},
					},
				},
				Tracks: []*film.Track{exitTrack},
			},
		},
		beats: [][]film.Position{{{}}},
	}

	atStart := trackEventOf(show, 0, *exitTrack, 0)
	if math.Abs(atStart.Delay-4.0) > 1e-6 || atStart.Offset != 0 {
		test.Fatalf("at elapsed=0 expected delay=4 offset=0, got delay=%v offset=%v", atStart.Delay, atStart.Offset)
	}

	midScene := trackEventOf(show, 0, *exitTrack, 2500*time.Millisecond)
	if math.Abs(midScene.Delay-1.5) > 1e-6 || midScene.Offset != 0 {
		test.Fatalf("at elapsed=2.5s expected delay=1.5 offset=0, got delay=%v offset=%v", midScene.Delay, midScene.Offset)
	}

	nearEnd := trackEventOf(show, 0, *exitTrack, 4400*time.Millisecond)
	if nearEnd.Delay != 0 || math.Abs(nearEnd.Offset-0.4) > 1e-6 {
		test.Fatalf("at elapsed=4.4s expected delay=0 offset=0.4, got delay=%v offset=%v", nearEnd.Delay, nearEnd.Offset)
	}

	situation := newSituation()
	events := situation.listen(test.Context())
	<-events
	<-events
	done := make(chan struct{})
	run := &_Run{
		situation:  situation,
		clock:      newPausedClock(),
		show:       show,
		startPoint: film.ResolvedPoint{SceneIndex: 0, Position: film.Position{Stretch: 1, Step: 1}, Offset: 500 * time.Millisecond},
		cancel:     func() {},
		done:       done,
	}
	situation.enter(run)
	<-events
	run.syncTracks(0)
	synced := <-events
	if synced.Kind != bedEvent || synced.Track != "exit_sting" || math.Abs(synced.Delay-1.0) > 1e-6 {
		test.Fatalf("syncTracks from 3s into 5s scene expected delay=1.0, got %+v", synced)
	}

	clock := newPausedClock()
	snapshot := _RunSnapshot{
		show:    show,
		clock:   clock,
		done:    done,
		playing: &_PlayingStretch{scene: 0, stretch: 1, started: clock.Now().Add(-1 * time.Second)},
	}
	sounding := snapshot.sounding()
	if len(sounding) == 0 || sounding[0].Track != "exit_sting" || math.Abs(sounding[0].Delay-1.0) > 1e-6 {
		test.Fatalf("late SSE join at 3s into 5s scene expected exit_sting delay=1.0, got %+v", sounding)
	}

	endedSnapshot := snapshot
	endedSnapshot.ended = true
	if got := endedSnapshot.sounding(); got != nil {
		test.Fatalf("ended run snapshot should return nil sounding, got %+v", got)
	}

	brokenSnapshot := snapshot
	brokenSnapshot.problem = "boom"
	if got := brokenSnapshot.sounding(); got != nil {
		test.Fatalf("broken run snapshot should return nil sounding, got %+v", got)
	}

	close(done)
	if got := snapshot.sounding(); got != nil {
		test.Fatalf("closed done run snapshot should return nil sounding, got %+v", got)
	}
}

func TestSessionCommandContextBridgesCallerAndShowParentCancellation(test *testing.T) {
	type _ValueKey struct{}
	root, cancelRoot := context.WithCancel(test.Context())
	defer cancelRoot()
	showRoot, cancelShows := context.WithCancelCause(root)
	session := &_Session{root: root, showRoot: showRoot, cancelShows: cancelShows}
	showCtx := context.WithValue(showRoot, _ValueKey{}, "kept-value")

	callerCtx, cancelCaller := context.WithCancel(test.Context())
	bridged, cleanup := session.commandContext(callerCtx, showCtx)
	if bridged.Value(_ValueKey{}) != "kept-value" {
		test.Fatalf("bridged context lost show value: %v", bridged.Value(_ValueKey{}))
	}
	cancelCaller()
	select {
	case <-bridged.Done():
	case <-time.After(time.Second):
		test.Fatal("bridged context did not cancel when caller cancelled")
	}
	cleanup()

	alreadyCancelled, cancelNow := context.WithCancel(test.Context())
	cancelNow()
	immediate, cleanupImmediate := session.commandContext(alreadyCancelled, showCtx)
	if immediate.Err() == nil {
		test.Fatal("expected already-cancelled caller to produce immediately cancelled commandContext")
	}
	cleanupImmediate()

	bridgedParent, cleanupParent := session.commandContext(test.Context(), showCtx)
	cancelShows(errors.New("setup died"))
	select {
	case <-bridgedParent.Done():
	case <-time.After(time.Second):
		test.Fatal("bridged context did not cancel when showParent cancelled")
	}
	cleanupParent()
}

func TestStudioInspectAuditShootAndPerformStepRespectCancelledContext(test *testing.T) {
	situation := newSituation()
	show := &_Show{
		ctx: test.Context(),
		plannedScenes: []film.PlannedScene{
			{SceneIndex: 0, ScenePlay: film.ScenePlay{Scene: script.Scene{Id: "intro"}}},
		},
		beats: [][]film.Position{{{}}},
	}
	clock := newPausedClock()
	done := make(chan struct{})
	runCancelled := false
	run := &_Run{
		situation: situation,
		clock:     clock,
		show:      show,
		cancel:    func() { runCancelled = true; close(done) },
		done:      done,
	}
	situation.enter(run)
	initialState := situation.state()
	studio := &Studio{
		session: &_Session{
			root:         test.Context(),
			clock:        clock,
			situation:    situation,
			filmedScenes: map[int]film.FilmedScene{0: {}},
		},
		situation: situation,
	}

	cancelled, cancel := context.WithCancel(test.Context())
	cancel()

	if _, err := studio.Inspect(cancelled, Question{Selector: "body"}); !errors.Is(err, context.Canceled) {
		test.Fatalf("Inspect expected context.Canceled, got %v", err)
	}
	if _, err := studio.Audit(cancelled); !errors.Is(err, context.Canceled) {
		test.Fatalf("Audit expected context.Canceled, got %v", err)
	}
	if _, err := studio.PeekAudit(cancelled); !errors.Is(err, context.Canceled) {
		test.Fatalf("PeekAudit expected context.Canceled, got %v", err)
	}
	if err := studio.Goto(cancelled, "0", false); !errors.Is(err, context.Canceled) {
		test.Fatalf("Goto(paused) expected context.Canceled, got %v", err)
	}
	if err := studio.Goto(cancelled, "0", true); !errors.Is(err, context.Canceled) {
		test.Fatalf("Goto(play) expected context.Canceled, got %v", err)
	}
	if _, err := studio.Shot(cancelled, ShotRequest{}); !errors.Is(err, context.Canceled) {
		test.Fatalf("Shot(here) expected context.Canceled, got %v", err)
	}
	if _, err := studio.Shot(cancelled, ShotRequest{At: "0"}); !errors.Is(err, context.Canceled) {
		test.Fatalf("Shot(At) expected context.Canceled, got %v", err)
	}
	if _, err := studio.Shot(cancelled, ShotRequest{Only: "intro"}); !errors.Is(err, context.Canceled) {
		test.Fatalf("Shot(Only) expected context.Canceled, got %v", err)
	}
	if _, err := studio.Film(cancelled, FilmRequest{Only: "intro"}); !errors.Is(err, context.Canceled) {
		test.Fatalf("Film(Only) expected context.Canceled, got %v", err)
	}
	if _, err := studio.Assemble(cancelled, ""); !errors.Is(err, context.Canceled) {
		test.Fatalf("Assemble expected context.Canceled, got %v", err)
	}
	if err := studio.PerformStep(cancelled, `{click: "#go"}`); !errors.Is(err, context.Canceled) {
		test.Fatalf("PerformStep expected context.Canceled, got %v", err)
	}
	if runCancelled {
		test.Fatal("cancelled command cancelled the active run")
	}
	if !clock.paused() {
		test.Fatal("cancelled command mutated the clock")
	}
	afterState := situation.state()
	if afterState.Status != initialState.Status || afterState.Position != initialState.Position || afterState.Problem != initialState.Problem {
		test.Fatalf("cancelled command mutated state from %+v to %+v", initialState, afterState)
	}
	situation.close()
}

func TestSessionShootRejectsOffsetOnHere(test *testing.T) {
	situation := newSituation()
	show := &_Show{
		ctx:           test.Context(),
		plannedScenes: []film.PlannedScene{{SceneIndex: 0}},
		beats:         [][]film.Position{{{}}},
	}
	situation.enter(_Showing{_Place: _Place{show: show}})
	session := &_Session{
		root:      test.Context(),
		clock:     newPausedClock(),
		situation: situation,
	}

	_, err := session.shoot(test.Context(), ShotRequest{At: "here+1s"})
	if err == nil || !strings.Contains(err.Error(), "offset") {
		test.Fatalf("expected clear offset error for here+1s, got %v", err)
	}
}

func TestSessionGotoRejectsOffsetOnHere(test *testing.T) {
	situation := newSituation()
	show := &_Show{
		ctx:           test.Context(),
		plannedScenes: []film.PlannedScene{{SceneIndex: 0}},
		beats:         [][]film.Position{{{}}},
	}
	situation.enter(_Showing{_Place: _Place{show: show}})
	session := &_Session{
		root:      test.Context(),
		clock:     newPausedClock(),
		situation: situation,
	}

	for _, address := range []string{"here-1s", "here+1s"} {
		err := session.gotoAddress(test.Context(), address, false)
		if err == nil || !strings.Contains(err.Error(), "offset") {
			test.Fatalf("gotoAddress(%q) expected clear offset error, got %v", address, err)
		}
		if state := situation.state(); state.Status != showingStatus {
			test.Fatalf("gotoAddress(%q) mutated phase to %+v", address, state)
		}
	}
}

func TestIsCanonicalFilmedSceneRejectsSlicedLiveAndOverriddenTakes(test *testing.T) {
	densityOne := 1.0
	densityTwo := 2.0
	canonical := script.Moviefilm{FramesPerSecond: 30, Density: &densityOne}
	fullScene := film.ScenePlay{}

	if !isCanonicalFilmedScene(fullScene, FilmRequest{}, canonical, canonical, false) {
		test.Fatal("expected full non-live scene at canonical fps/density to be canonical")
	}
	if isCanonicalFilmedScene(fullScene, FilmRequest{}, canonical, canonical, true) {
		test.Fatal("expected live take scene not to be canonical")
	}
	if isCanonicalFilmedScene(film.ScenePlay{FromLive: true}, FilmRequest{}, canonical, canonical, false) {
		test.Fatal("expected FromLive scene not to be canonical")
	}
	if isCanonicalFilmedScene(film.ScenePlay{From: film.Position{Stretch: 1}}, FilmRequest{}, canonical, canonical, false) {
		test.Fatal("expected sliced From scene not to be canonical")
	}
	if isCanonicalFilmedScene(film.ScenePlay{FromOffset: time.Second}, FilmRequest{}, canonical, canonical, false) {
		test.Fatal("expected sliced FromOffset scene not to be canonical")
	}
	stopPos := film.Position{Stretch: 1}
	if isCanonicalFilmedScene(film.ScenePlay{To: &stopPos}, FilmRequest{}, canonical, canonical, false) {
		test.Fatal("expected sliced To scene not to be canonical")
	}
	stopOffset := time.Second
	if isCanonicalFilmedScene(film.ScenePlay{ToOffset: &stopOffset}, FilmRequest{}, canonical, canonical, false) {
		test.Fatal("expected sliced ToOffset scene not to be canonical")
	}
	if isCanonicalFilmedScene(fullScene, FilmRequest{Fps: 15}, canonical, script.Moviefilm{FramesPerSecond: 15, Density: &densityOne}, false) {
		test.Fatal("expected fps-overridden scene not to be canonical")
	}
	if isCanonicalFilmedScene(fullScene, FilmRequest{Density: 2}, canonical, script.Moviefilm{FramesPerSecond: 30, Density: &densityTwo}, false) {
		test.Fatal("expected density-overridden scene not to be canonical")
	}
}

func TestSessionPlayRefusesInitialLoadFailureSetupCrashBrokenReloadAndCancelledShow(test *testing.T) {
	initialSituation := newSituation()
	initialSession := &_Session{
		opening:      Opening{ScriptPath: filepath.Join(test.TempDir(), "missing.jaml")},
		root:         test.Context(),
		clock:        newPausedClock(),
		situation:    initialSituation,
		filmedScenes: map[int]film.FilmedScene{},
	}
	initialSession.reload()
	if state := initialSituation.state(); state.Status != brokenStatus || state.Problem == "" {
		test.Fatalf("expected broken state after missing script reload, got %+v", state)
	}
	if err := initialSession.play(); err == nil {
		test.Fatal("expected play after initial load failure to return an error")
	}
	if state := initialSituation.state(); state.Status != brokenStatus || state.Problem == "" {
		test.Fatalf("play after initial load failure clobbered broken state: %+v", state)
	}
	if !initialSession.clock.paused() {
		test.Fatal("play after initial load failure resumed the clock")
	}

	root, cancelRoot := context.WithCancel(test.Context())
	defer cancelRoot()
	showRoot, cancelShows := context.WithCancelCause(root)
	crashedShow := &_Show{
		ctx:           showRoot,
		plannedScenes: []film.PlannedScene{{SceneIndex: 0}},
		beats:         [][]film.Position{{{}}},
	}
	crashSituation := newSituation()
	crashSession := &_Session{
		root:         root,
		showRoot:     showRoot,
		cancelShows:  cancelShows,
		clock:        newPausedClock(),
		situation:    crashSituation,
		filmedScenes: map[int]film.FilmedScene{},
	}
	cancelShows(errors.New("served app crashed"))
	crashSituation.enter(_Broken{_Place: _Place{show: crashedShow}, problem: "served app crashed"})
	if err := crashSession.play(); err == nil || !strings.Contains(err.Error(), "served app crashed") {
		test.Fatalf("expected play after setup crash to return setup crash error, got %v", err)
	}
	if state := crashSituation.state(); state.Status != brokenStatus || state.Problem != "served app crashed" {
		test.Fatalf("play after setup crash clobbered broken state: %+v", state)
	}
	if !crashSession.clock.paused() {
		test.Fatal("play after setup crash resumed the clock")
	}

	raceSituation := newSituation()
	raceSituation.enter(_Showing{_Place: _Place{show: crashedShow}})
	raceSession := &_Session{
		root:         root,
		showRoot:     showRoot,
		cancelShows:  cancelShows,
		clock:        newPausedClock(),
		situation:    raceSituation,
		filmedScenes: map[int]film.FilmedScene{},
	}
	if err := raceSession.play(); err == nil || !strings.Contains(err.Error(), "served app crashed") {
		test.Fatalf("expected play with cancelled show context to return cause, got %v", err)
	}
	if state := raceSituation.state(); state.Status != showingStatus {
		test.Fatalf("play with cancelled show context changed phase to %+v", state)
	}

	validShow := &_Show{
		ctx:           test.Context(),
		plannedScenes: []film.PlannedScene{{SceneIndex: 0}},
		beats:         [][]film.Position{{{}}},
	}
	brokenReloadSituation := newSituation()
	brokenReloadSituation.enter(_Broken{_Place: _Place{show: validShow}, problem: "syntax error on line 3"})
	brokenReloadSession := &_Session{
		root:         test.Context(),
		clock:        newPausedClock(),
		situation:    brokenReloadSituation,
		filmedScenes: map[int]film.FilmedScene{},
	}
	if err := brokenReloadSession.play(); err == nil || !strings.Contains(err.Error(), "syntax error on line 3") {
		test.Fatalf("expected play after broken reload to return reload problem, got %v", err)
	}
	if state := brokenReloadSituation.state(); state.Status != brokenStatus || state.Problem != "syntax error on line 3" {
		test.Fatalf("play after broken reload clobbered broken state: %+v", state)
	}
	if !brokenReloadSession.clock.paused() {
		test.Fatal("play after broken reload resumed the clock")
	}

	unloadedSituation := newSituation()
	unloadedSession := &_Session{
		root:         test.Context(),
		clock:        newPausedClock(),
		situation:    unloadedSituation,
		filmedScenes: map[int]film.FilmedScene{},
	}
	if err := unloadedSession.play(); err == nil {
		test.Fatal("expected play before script is loaded to return an error")
	}
}

func TestRunFollowStretchStartedAddsStartPointOffsetToSkippedAudioAndBedEnd(test *testing.T) {
	voiceZero := sound.Clip{Audio: []byte("voice-zero"), Format: "wav"}
	voiceOne := sound.Clip{Audio: []byte("voice-one"), Format: "wav"}
	voiceSceneTwo := sound.Clip{Audio: []byte("voice-scene-two"), Format: "wav"}
	earlyClick := sound.Clip{Audio: []byte("early-click"), Format: "wav"}
	lateClick := sound.Clip{Audio: []byte("late-click"), Format: "wav"}
	nextClick := sound.Clip{Audio: []byte("next-click"), Format: "wav"}
	bedTrack := &film.Track{
		Name: "music",
		Fade: script.Fade{Out: script.Duration(500 * time.Millisecond)},
	}
	show := &_Show{
		plannedScenes: []film.PlannedScene{
			{
				SceneIndex: 0,
				ScenePlay: film.ScenePlay{
					Stretches: []film.Stretch{
						{
							Length: 4 * time.Second,
							Steps: []film.StepPlay{
								{At: 0},
								{At: time.Second},
							},
						},
						{
							Length: 2 * time.Second,
							Steps: []film.StepPlay{
								{At: 0},
							},
						},
					},
				},
				Heard: []film.Heard{
					{
						Voice: film.Cue{Clip: voiceZero, Volume: 1},
						Sounds: []film.PlacedCue{
							{At: 1200 * time.Millisecond, Cue: film.Cue{Clip: earlyClick, Volume: 0.7}},
							{At: 2 * time.Second, Cue: film.Cue{Clip: lateClick, Volume: 0.9}},
						},
					},
					{
						Voice: film.Cue{Clip: voiceOne, Volume: 1},
						Sounds: []film.PlacedCue{
							{At: 500 * time.Millisecond, Cue: film.Cue{Clip: nextClick, Volume: 0.8}},
						},
					},
				},
				Tracks: []*film.Track{bedTrack},
			},
			{
				SceneIndex: 1,
				ScenePlay: film.ScenePlay{
					Stretches: []film.Stretch{
						{
							Length: 2 * time.Second,
							Steps:  []film.StepPlay{{At: 0}},
						},
					},
				},
				Heard: []film.Heard{
					{
						Voice: film.Cue{Clip: voiceSceneTwo, Volume: 1},
					},
				},
			},
		},
		beats: [][]film.Position{{{Stretch: 0, Step: 0}, {Stretch: 0, Step: 1}}, {{Stretch: 0, Step: 0}}},
	}

	situation := newSituation()
	events := situation.listen(test.Context())
	<-events
	<-events

	clock := newPausedClock()
	done := make(chan struct{})
	defer close(done)
	run := &_Run{
		situation: situation,
		clock:     clock,
		show:      show,
		startPoint: film.ResolvedPoint{
			SceneIndex: 0,
			Position:   film.Position{Stretch: 0, Step: 1},
			Offset:     500 * time.Millisecond,
		},
		cancel: func() {},
		done:   done,
	}
	situation.enter(run)
	<-events

	run.follow(0, film.Moment{
		Kind:     film.StretchStarted,
		Position: film.Position{Stretch: 0, Step: 1},
		At:       clock.Now().Add(-1500 * time.Millisecond),
	})

	voiceEventSeen := <-events
	bedEndEventSeen := <-events
	<-events

	if voiceEventSeen.Kind != voiceEvent || math.Abs(voiceEventSeen.Offset-1.5) > 1e-6 {
		test.Fatalf("expected voice offset 1.5s including startPoint.Offset, got %+v", voiceEventSeen)
	}
	if len(voiceEventSeen.Sounds) != 1 || voiceEventSeen.Sounds[0].Clip != keyOf(lateClick) || math.Abs(voiceEventSeen.Sounds[0].Delay-0.5) > 1e-6 {
		test.Fatalf("expected only lateClick at delay 0.5s after skipped 1.5s, got %+v", voiceEventSeen.Sounds)
	}
	if bedEndEventSeen.Kind != bedEndEvent || bedEndEventSeen.Track != "music" || math.Abs(bedEndEventSeen.Delay-4.0) > 1e-6 || math.Abs(bedEndEventSeen.Fade-0.5) > 1e-6 {
		test.Fatalf("expected bedEnd delay 4.0s and fade 0.5s after skipped 1.5s, got %+v", bedEndEventSeen)
	}

	run.follow(0, film.Moment{
		Kind:     film.StretchStarted,
		Position: film.Position{Stretch: 1, Step: 0},
		At:       clock.Now(),
	})

	nextStretchVoice := <-events
	nextStretchBedEnd := <-events
	<-events

	if nextStretchVoice.Kind != voiceEvent || nextStretchVoice.Offset != 0 {
		test.Fatalf("subsequent stretch should not add startPoint.Offset, got %+v", nextStretchVoice)
	}
	if len(nextStretchVoice.Sounds) != 1 || math.Abs(nextStretchVoice.Sounds[0].Delay-0.5) > 1e-6 {
		test.Fatalf("subsequent stretch sound delay mismatch: %+v", nextStretchVoice.Sounds)
	}
	if nextStretchBedEnd.Kind != bedEndEvent || math.Abs(nextStretchBedEnd.Delay-1.5) > 1e-6 {
		test.Fatalf("subsequent stretch bedEnd delay mismatch: %+v", nextStretchBedEnd)
	}

	run.follow(1, film.Moment{
		Kind:     film.StretchStarted,
		Position: film.Position{Stretch: 0, Step: 0},
		At:       clock.Now(),
	})

	nextSceneVoice := <-events
	<-events

	if nextSceneVoice.Kind != voiceEvent || nextSceneVoice.Offset != 0 {
		test.Fatalf("subsequent scene should not add startPoint.Offset, got %+v", nextSceneVoice)
	}
}

func TestSessionGotoRefusesInitialLoadFailureSetupCrashBrokenReloadAndCancelledShow(test *testing.T) {
	initialSituation := newSituation()
	initialSession := &_Session{
		opening:      Opening{ScriptPath: filepath.Join(test.TempDir(), "missing.jaml")},
		root:         test.Context(),
		clock:        newPausedClock(),
		situation:    initialSituation,
		filmedScenes: map[int]film.FilmedScene{},
	}
	initialSession.reload()
	if err := initialSession.gotoAddress(test.Context(), "0", false); err == nil {
		test.Fatal("expected gotoAddress after initial load failure to return an error")
	}
	if state := initialSituation.state(); state.Status != brokenStatus || state.Problem == "" {
		test.Fatalf("gotoAddress after initial load failure clobbered broken state: %+v", state)
	}

	root, cancelRoot := context.WithCancel(test.Context())
	defer cancelRoot()
	showRoot, cancelShows := context.WithCancelCause(root)
	crashedShow := &_Show{
		ctx:           showRoot,
		plannedScenes: []film.PlannedScene{{SceneIndex: 0}},
		beats:         [][]film.Position{{{}}},
	}
	crashSituation := newSituation()
	crashSession := &_Session{
		root:         root,
		showRoot:     showRoot,
		cancelShows:  cancelShows,
		clock:        newPausedClock(),
		situation:    crashSituation,
		filmedScenes: map[int]film.FilmedScene{},
	}
	cancelShows(errors.New("served app crashed"))
	crashSituation.enter(_Broken{_Place: _Place{show: crashedShow}, problem: "served app crashed"})
	if err := crashSession.gotoAddress(test.Context(), "0", true); err == nil || !strings.Contains(err.Error(), "served app crashed") {
		test.Fatalf("expected gotoAddress after setup crash to return setup crash error, got %v", err)
	}
	if state := crashSituation.state(); state.Status != brokenStatus || state.Problem != "served app crashed" {
		test.Fatalf("gotoAddress after setup crash clobbered broken state: %+v", state)
	}
	if !crashSession.clock.paused() {
		test.Fatal("gotoAddress after setup crash resumed the clock")
	}

	raceSituation := newSituation()
	raceSituation.enter(_Showing{_Place: _Place{show: crashedShow}})
	raceSession := &_Session{
		root:         root,
		showRoot:     showRoot,
		cancelShows:  cancelShows,
		clock:        newPausedClock(),
		situation:    raceSituation,
		filmedScenes: map[int]film.FilmedScene{},
	}
	if err := raceSession.gotoAddress(test.Context(), "0", true); err == nil || !strings.Contains(err.Error(), "served app crashed") {
		test.Fatalf("expected gotoAddress with cancelled show context to return cause, got %v", err)
	}
	if state := raceSituation.state(); state.Status != showingStatus {
		test.Fatalf("gotoAddress with cancelled show context changed phase to %+v", state)
	}
	if _, err := raceSession.shoot(test.Context(), ShotRequest{}); err == nil || !strings.Contains(err.Error(), "served app crashed") {
		test.Fatalf("expected shoot with cancelled show context to return cause, got %v", err)
	}
	if _, err := raceSession.filmRange(test.Context(), FilmRequest{}); err == nil || !strings.Contains(err.Error(), "served app crashed") {
		test.Fatalf("expected filmRange with cancelled show context to return cause, got %v", err)
	}
	if err := raceSession.performStep(test.Context(), `{click: "#go"}`); err == nil || !strings.Contains(err.Error(), "served app crashed") {
		test.Fatalf("expected performStep with cancelled show context to return cause, got %v", err)
	}

	validShow := &_Show{
		ctx:           test.Context(),
		plannedScenes: []film.PlannedScene{{SceneIndex: 0}},
		beats:         [][]film.Position{{{}}},
	}
	brokenReloadSituation := newSituation()
	brokenReloadSituation.enter(_Broken{_Place: _Place{show: validShow}, problem: "syntax error on line 3"})
	brokenReloadSession := &_Session{
		root:         test.Context(),
		clock:        newPausedClock(),
		situation:    brokenReloadSituation,
		filmedScenes: map[int]film.FilmedScene{},
	}
	if err := brokenReloadSession.gotoAddress(test.Context(), "0", true); err == nil || !strings.Contains(err.Error(), "syntax error on line 3") {
		test.Fatalf("expected gotoAddress after broken reload to return reload problem, got %v", err)
	}
	if state := brokenReloadSituation.state(); state.Status != brokenStatus || state.Problem != "syntax error on line 3" {
		test.Fatalf("gotoAddress after broken reload clobbered broken state: %+v", state)
	}
	if !brokenReloadSession.clock.paused() {
		test.Fatal("gotoAddress after broken reload resumed the clock")
	}

	unloadedSituation := newSituation()
	unloadedSession := &_Session{
		root:         test.Context(),
		clock:        newPausedClock(),
		situation:    unloadedSituation,
		filmedScenes: map[int]film.FilmedScene{},
	}
	if err := unloadedSession.gotoAddress(test.Context(), "0", false); err == nil {
		test.Fatal("expected gotoAddress before script is loaded to return an error")
	}
	if _, err := unloadedSession.shoot(test.Context(), ShotRequest{}); err == nil {
		test.Fatal("expected shoot before script is loaded to return an error")
	}
	if _, err := unloadedSession.filmRange(test.Context(), FilmRequest{}); err == nil {
		test.Fatal("expected filmRange before script is loaded to return an error")
	}
	if err := unloadedSession.performStep(test.Context(), `{click: "#go"}`); err == nil {
		test.Fatal("expected performStep before script is loaded to return an error")
	}
}

func TestSessionWithStillStagePausesPlayingRunWaitsForHoldOrDoneAndResumes(test *testing.T) {
	situation := newSituation()
	clock := newPausedClock()
	clock.resume()
	done := make(chan struct{})
	run := &_Run{
		situation: situation,
		clock:     clock,
		show:      &_Show{ctx: test.Context()},
		cancel:    func() { close(done) },
		done:      done,
	}
	situation.enter(run)
	session := &_Session{
		root:      test.Context(),
		clock:     clock,
		situation: situation,
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- session.withStillStage(test.Context(), func() error {
			clock.lock.Lock()
			pausedInside := clock.isPaused
			heldInside := clock.held
			clock.lock.Unlock()
			if !pausedInside || heldInside <= 0 {
				return errors.New("stage callback ran while clock was not paused and held")
			}
			close(entered)
			<-release
			return nil
		})
	}()

	select {
	case <-entered:
		test.Fatal("withStillStage ran callback while unpaused run had held == 0")
	case <-time.After(30 * time.Millisecond):
	}
	if !clock.paused() {
		test.Fatal("expected withStillStage to pause playing clock while awaiting stillness")
	}

	sleepCtx, cancelSleep := context.WithCancel(test.Context())
	sleepDone := make(chan struct{})
	go func() {
		defer close(sleepDone)
		_ = clock.SleepUntil(sleepCtx, clock.Now().Add(time.Hour))
	}()

	select {
	case <-entered:
	case <-time.After(time.Second):
		test.Fatal("withStillStage did not run callback after playing run entered held sleep")
	}

	close(release)
	select {
	case err := <-finished:
		if err != nil {
			test.Fatalf("withStillStage returned unexpected error: %v", err)
		}
	case <-time.After(time.Second):
		test.Fatal("withStillStage did not return after callback finished")
	}
	if clock.paused() {
		test.Fatal("expected withStillStage to resume clock that was playing")
	}
	cancelSleep()
	<-sleepDone

	doneSecond := make(chan struct{})
	runSecond := &_Run{
		situation: situation,
		clock:     clock,
		show:      &_Show{ctx: test.Context()},
		cancel:    func() {},
		done:      doneSecond,
	}
	situation.enter(runSecond)
	enteredSecond := make(chan struct{})
	finishedSecond := make(chan error, 1)
	go func() {
		finishedSecond <- session.withStillStage(test.Context(), func() error {
			close(enteredSecond)
			return nil
		})
	}()
	select {
	case <-enteredSecond:
		test.Fatal("withStillStage ran callback before run closed done")
	case <-time.After(30 * time.Millisecond):
	}
	close(doneSecond)
	select {
	case err := <-finishedSecond:
		if err != nil {
			test.Fatalf("withStillStage after run done returned error: %v", err)
		}
	case <-time.After(time.Second):
		test.Fatal("withStillStage did not unblock after run closed done")
	}
	if clock.paused() {
		test.Fatal("expected clock to resume after run done path")
	}

	doneThird := make(chan struct{})
	runThird := &_Run{
		situation: situation,
		clock:     clock,
		show:      &_Show{ctx: test.Context()},
		cancel:    func() { close(doneThird) },
		done:      doneThird,
	}
	situation.enter(runThird)
	waitCtx, cancelWait := context.WithCancel(test.Context())
	cancelledResult := make(chan error, 1)
	go func() {
		cancelledResult <- session.withStillStage(waitCtx, func() error {
			return errors.New("callback must not run on cancelled wait")
		})
	}()
	time.Sleep(20 * time.Millisecond)
	cancelWait()
	select {
	case err := <-cancelledResult:
		if !errors.Is(err, context.Canceled) {
			test.Fatalf("expected context.Canceled from cancelled withStillStage wait, got %v", err)
		}
	case <-time.After(time.Second):
		test.Fatal("withStillStage did not exit on context cancel")
	}
	if clock.paused() {
		test.Fatal("expected cancelled withStillStage to resume previously playing clock")
	}

	clock.pause()
	situation.enter(_Showing{_Place: _Place{show: &_Show{ctx: test.Context()}}})
	ranPaused := false
	if err := session.withStillStage(test.Context(), func() error {
		ranPaused = true
		return nil
	}); err != nil {
		test.Fatalf("withStillStage on paused session returned error: %v", err)
	}
	if !ranPaused {
		test.Fatal("withStillStage on paused session did not invoke callback")
	}
	if !clock.paused() {
		test.Fatal("withStillStage resumed an already-paused session")
	}
	situation.close()
}

func TestPrepareSceneForFilmMarksNonCanonicalAndLiveTakeFlags(test *testing.T) {
	densityOne := 1.0
	canonicalMovie := script.Moviefilm{FramesPerSecond: 30, Density: &densityOne}
	planned := film.PlannedScene{
		SceneIndex: 0,
		ScenePlay:  film.ScenePlay{Scene: script.Scene{Id: "intro"}},
	}

	preparedCanonical, isCanonical := prepareSceneForFilm(planned, film.FilmedScene{}, FilmRequest{}, canonicalMovie, canonicalMovie, false)
	if !isCanonical || preparedCanonical.ScenePlay.NonCanonical || preparedCanonical.ScenePlay.LiveTake {
		test.Fatalf("canonical scene prepared as canonical=%v nonCanonical=%v liveTake=%v", isCanonical, preparedCanonical.ScenePlay.NonCanonical, preparedCanonical.ScenePlay.LiveTake)
	}

	preparedMatchingFps, isCanonical := prepareSceneForFilm(planned, film.FilmedScene{}, FilmRequest{Fps: 30}, canonicalMovie, canonicalMovie, false)
	if isCanonical || !preparedMatchingFps.ScenePlay.NonCanonical || preparedMatchingFps.ScenePlay.LiveTake {
		test.Fatalf("matching fps override prepared as canonical=%v nonCanonical=%v liveTake=%v", isCanonical, preparedMatchingFps.ScenePlay.NonCanonical, preparedMatchingFps.ScenePlay.LiveTake)
	}

	liveFirst := planned
	liveFirst.ScenePlay.FromLive = true
	preparedLiveFirst, isCanonical := prepareSceneForFilm(liveFirst, film.FilmedScene{}, FilmRequest{}, canonicalMovie, canonicalMovie, true)
	if isCanonical || !preparedLiveFirst.ScenePlay.NonCanonical || !preparedLiveFirst.ScenePlay.LiveTake {
		test.Fatalf("live first scene prepared as canonical=%v nonCanonical=%v liveTake=%v", isCanonical, preparedLiveFirst.ScenePlay.NonCanonical, preparedLiveFirst.ScenePlay.LiveTake)
	}

	liveFollowUp := film.PlannedScene{
		SceneIndex: 1,
		ScenePlay:  film.ScenePlay{Scene: script.Scene{Id: "next"}},
	}
	preparedLiveFollowUp, isCanonical := prepareSceneForFilm(liveFollowUp, film.FilmedScene{}, FilmRequest{}, canonicalMovie, canonicalMovie, true)
	if isCanonical || !preparedLiveFollowUp.ScenePlay.NonCanonical || !preparedLiveFollowUp.ScenePlay.LiveTake {
		test.Fatalf("live follow-up scene prepared as canonical=%v nonCanonical=%v liveTake=%v", isCanonical, preparedLiveFollowUp.ScenePlay.NonCanonical, preparedLiveFollowUp.ScenePlay.LiveTake)
	}
}

func TestSessionPerformStepPausesPlayingRunWaitsForStillnessAndResumesOnCancel(test *testing.T) {
	situation := newSituation()
	clock := newPausedClock()
	clock.resume()
	doneFirst := make(chan struct{})
	runFirstCancelled := false
	showFirst := &_Show{
		ctx:           test.Context(),
		plannedScenes: []film.PlannedScene{{SceneIndex: 0}},
		beats:         [][]film.Position{{{}}},
	}
	runFirst := &_Run{
		situation: situation,
		clock:     clock,
		show:      showFirst,
		cancel:    func() { runFirstCancelled = true; close(doneFirst) },
		done:      doneFirst,
	}
	situation.enter(runFirst)
	session := &_Session{
		root:      test.Context(),
		clock:     clock,
		situation: situation,
	}

	if err := session.performStep(test.Context(), `{say: "not an action"}`); err == nil {
		test.Fatal("expected non-action step to be rejected")
	}
	if clock.paused() {
		test.Fatal("rejected step paused the playing clock")
	}

	waitCtx, cancelWait := context.WithCancel(test.Context())
	cancelledErr := make(chan error, 1)
	go func() {
		cancelledErr <- session.performStep(waitCtx, `{click: "#go"}`)
	}()

	select {
	case err := <-cancelledErr:
		test.Fatalf("performStep returned while playing run had held == 0: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if !clock.paused() {
		test.Fatal("expected performStep to pause playing clock while awaiting stillness")
	}
	if runFirstCancelled {
		test.Fatal("performStep cancelled active run before stillness")
	}

	cancelWait()
	select {
	case err := <-cancelledErr:
		if !errors.Is(err, context.Canceled) {
			test.Fatalf("expected context.Canceled from cancelled performStep wait, got %v", err)
		}
	case <-time.After(time.Second):
		test.Fatal("performStep did not exit on context cancel")
	}
	if clock.paused() {
		test.Fatal("expected cancelled performStep to resume previously playing clock")
	}
	if runFirstCancelled {
		test.Fatal("cancelled performStep killed active run")
	}

	showHoldCtx, cancelShowHold := context.WithCancelCause(test.Context())
	doneHold := make(chan struct{})
	showHold := &_Show{
		ctx:           showHoldCtx,
		plannedScenes: []film.PlannedScene{{SceneIndex: 0}},
		beats:         [][]film.Position{{{}}},
	}
	runHold := &_Run{
		situation: situation,
		clock:     clock,
		show:      showHold,
		cancel:    func() { close(doneHold) },
		done:      doneHold,
	}
	situation.enter(runHold)

	holdErr := make(chan error, 1)
	go func() {
		holdErr <- session.performStep(test.Context(), `{click: "#go"}`)
	}()

	select {
	case err := <-holdErr:
		test.Fatalf("performStep returned before held sleep: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if !clock.paused() {
		test.Fatal("expected performStep to pause clock before held sleep")
	}
	cancelShowHold(errors.New("settled-after-hold"))
	select {
	case err := <-holdErr:
		test.Fatalf("performStep returned before held sleep even after show context cancelled: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	sleepCtx, cancelSleep := context.WithCancel(test.Context())
	sleepDone := make(chan struct{})
	go func() {
		defer close(sleepDone)
		_ = clock.SleepUntil(sleepCtx, clock.Now().Add(time.Hour))
	}()

	select {
	case err := <-holdErr:
		if err == nil || !strings.Contains(err.Error(), "settled-after-hold") {
			test.Fatalf("expected settled-after-hold error after held sleep, got %v", err)
		}
	case <-time.After(time.Second):
		test.Fatal("performStep did not unblock after run entered held sleep")
	}
	cancelSleep()
	<-sleepDone

	clock.resume()
	doneEnd := make(chan struct{})
	showEnd := &_Show{
		ctx:           test.Context(),
		plannedScenes: []film.PlannedScene{{SceneIndex: 0}},
		beats:         [][]film.Position{{{}}},
	}
	runEnd := &_Run{
		situation: situation,
		clock:     clock,
		show:      showEnd,
		cancel:    func() {},
		done:      doneEnd,
	}
	generationEnd := situation.enter(runEnd)

	endErr := make(chan error, 1)
	go func() {
		endErr <- session.performStep(test.Context(), `{click: "#go"}`)
	}()

	select {
	case err := <-endErr:
		test.Fatalf("performStep returned before run closed done: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	situation.finishRun(generationEnd, "run-failed-before-step")
	close(doneEnd)

	select {
	case err := <-endErr:
		if err == nil || !strings.Contains(err.Error(), "run-failed-before-step") {
			test.Fatalf("expected run-failed-before-step error after done closed, got %v", err)
		}
	case <-time.After(time.Second):
		test.Fatal("performStep did not unblock after run closed done")
	}
	situation.close()
}

func TestSessionLiveRangeShootAndFilmPausePlayingRunWaitForStillnessAndResumeOnCancel(test *testing.T) {
	makeTwoSceneShow := func(ctx context.Context) *_Show {
		return &_Show{
			ctx: ctx,
			plannedScenes: []film.PlannedScene{
				{
					SceneIndex: 0,
					ScenePlay: film.ScenePlay{
						Scene:     script.Scene{Id: "intro"},
						Stretches: []film.Stretch{{Length: time.Second, Steps: []film.StepPlay{{At: 0}}}},
					},
				},
				{
					SceneIndex: 1,
					ScenePlay: film.ScenePlay{
						Scene:     script.Scene{Id: "tail"},
						Stretches: []film.Stretch{{Length: 0, Steps: []film.StepPlay{{At: 0}}}},
					},
				},
			},
			beats: [][]film.Position{{{}}, {{}}},
		}
	}

	verifyLiveRange := func(name string, call func(session *_Session, ctx context.Context) error) {
		test.Run(name, func(subtest *testing.T) {
			situation := newSituation()
			clock := newPausedClock()
			clock.resume()
			show := makeTwoSceneShow(subtest.Context())
			doneFirst := make(chan struct{})
			runCancelled := false
			runFirst := &_Run{
				situation: situation,
				clock:     clock,
				show:      show,
				at:        show.clamp(Position{Scene: 0}),
				cancel:    func() { runCancelled = true; close(doneFirst) },
				done:      doneFirst,
			}
			situation.enter(runFirst)
			session := &_Session{
				opening: Opening{
					Provide: func(ctx context.Context, _ script.Script) context.Context { return ctx },
				},
				root:      subtest.Context(),
				stage:     &stage.Stage{},
				clock:     clock,
				situation: situation,
			}

			waitCtx, cancelWait := context.WithCancel(subtest.Context())
			cancelledErr := make(chan error, 1)
			go func() {
				cancelledErr <- call(session, waitCtx)
			}()

			select {
			case err := <-cancelledErr:
				subtest.Fatalf("%s returned while playing run had held == 0: %v", name, err)
			case <-time.After(30 * time.Millisecond):
			}
			if !clock.paused() {
				subtest.Fatalf("expected %s to pause playing clock while awaiting stillness", name)
			}
			if runCancelled {
				subtest.Fatalf("%s cancelled active run before stillness", name)
			}

			cancelWait()
			select {
			case err := <-cancelledErr:
				if !errors.Is(err, context.Canceled) {
					subtest.Fatalf("%s expected context.Canceled, got %v", name, err)
				}
			case <-time.After(time.Second):
				subtest.Fatalf("%s did not exit on context cancel", name)
			}
			if clock.paused() {
				subtest.Fatalf("expected cancelled %s to resume playing clock", name)
			}
			if runCancelled {
				subtest.Fatalf("cancelled %s killed active run", name)
			}

			doneHold := make(chan struct{})
			runHold := &_Run{
				situation: situation,
				clock:     clock,
				show:      show,
				at:        show.clamp(Position{Scene: 0}),
				cancel:    func() { close(doneHold) },
				done:      doneHold,
			}
			generationHold := situation.enter(runHold)

			holdErr := make(chan error, 1)
			go func() {
				holdErr <- call(session, subtest.Context())
			}()

			select {
			case err := <-holdErr:
				subtest.Fatalf("%s returned before held sleep: %v", name, err)
			case <-time.After(30 * time.Millisecond):
			}
			if !clock.paused() {
				subtest.Fatalf("expected %s to pause clock before held sleep", name)
			}

			movedToTail := show.clamp(Position{Scene: 1})
			situation.updateRun(generationHold, _RunUpdate{at: &movedToTail})
			sleepCtx, cancelSleep := context.WithCancel(subtest.Context())
			sleepDone := make(chan struct{})
			go func() {
				defer close(sleepDone)
				_ = clock.SleepUntil(sleepCtx, clock.Now().Add(time.Hour))
			}()

			select {
			case err := <-holdErr:
				if err == nil || !strings.Contains(err.Error(), "empty or reversed") {
					subtest.Fatalf("%s expected empty or reversed error from refreshed tail position, got %v", name, err)
				}
			case <-time.After(time.Second):
				subtest.Fatalf("%s did not unblock after run entered held sleep", name)
			}
			if clock.paused() {
				subtest.Fatalf("expected %s to resume playing clock when live range planning failed", name)
			}
			cancelSleep()
			<-sleepDone

			doneEnd := make(chan struct{})
			runEnd := &_Run{
				situation: situation,
				clock:     clock,
				show:      show,
				at:        show.clamp(Position{Scene: 1}),
				cancel:    func() {},
				done:      doneEnd,
			}
			situation.enter(runEnd)

			endErr := make(chan error, 1)
			go func() {
				endErr <- call(session, subtest.Context())
			}()

			select {
			case err := <-endErr:
				subtest.Fatalf("%s returned before run closed done: %v", name, err)
			case <-time.After(30 * time.Millisecond):
			}
			close(doneEnd)

			select {
			case err := <-endErr:
				if err == nil || !strings.Contains(err.Error(), "empty or reversed") {
					subtest.Fatalf("%s expected empty or reversed error after done closed, got %v", name, err)
				}
			case <-time.After(time.Second):
				subtest.Fatalf("%s did not unblock after run closed done", name)
			}
			if clock.paused() {
				subtest.Fatalf("expected %s to resume playing clock after plan failure on done path", name)
			}
			situation.close()
		})
	}

	verifyLiveRange("shoot", func(session *_Session, ctx context.Context) error {
		_, err := session.shoot(ctx, ShotRequest{Only: "here..end"})
		return err
	})
	verifyLiveRange("filmRange", func(session *_Session, ctx context.Context) error {
		_, err := session.filmRange(ctx, FilmRequest{Only: "here..end"})
		return err
	})

	situation := newSituation()
	clock := newPausedClock()
	clock.resume()
	show := makeTwoSceneShow(test.Context())
	doneGuard := make(chan struct{})
	runGuard := &_Run{
		situation: situation,
		clock:     clock,
		show:      show,
		at:        show.clamp(Position{Scene: 0}),
		cancel:    func() { close(doneGuard) },
		done:      doneGuard,
	}
	situation.enter(runGuard)
	session := &_Session{
		root:      test.Context(),
		clock:     clock,
		situation: situation,
	}
	if _, err := session.shoot(test.Context(), ShotRequest{Only: "here..end", Every: "1ms"}); err == nil {
		test.Fatal("expected invalid Every to be rejected upfront")
	}
	if clock.paused() {
		test.Fatal("invalid Every on live shoot paused the playing clock")
	}
	if _, err := session.filmRange(test.Context(), FilmRequest{Only: "here..end", Density: 2}); err == nil {
		test.Fatal("expected Density override on live filmRange to be rejected upfront")
	}
	if clock.paused() {
		test.Fatal("rejected Density override on live filmRange paused the playing clock")
	}
	situation.close()
}

func TestSessionLiveGotoHerePausesPlayingRunWaitsForStillnessRefreshesPlaceAndResumesOnCancel(test *testing.T) {
	situation := newSituation()
	clock := newPausedClock()
	clock.resume()
	showCtx := ioc.WithProvided(test.Context(), script.Script{}, ioc.As[film.PlayClock](clock))
	show := &_Show{
		ctx: showCtx,
		plannedScenes: []film.PlannedScene{
			{
				SceneIndex: 0,
				ScenePlay: film.ScenePlay{
					Scene:     script.Scene{Id: "intro"},
					Stretches: []film.Stretch{{Length: time.Second, Steps: []film.StepPlay{{At: 0}}}},
				},
			},
			{
				SceneIndex: 1,
				ScenePlay: film.ScenePlay{
					Scene:     script.Scene{Id: "tail"},
					Stretches: []film.Stretch{{Length: time.Second, Steps: []film.StepPlay{{At: 0}}}},
				},
			},
		},
		beats: [][]film.Position{{{}}, {{}}},
	}

	doneFirst := make(chan struct{})
	runFirstCancelled := false
	runFirst := &_Run{
		situation: situation,
		clock:     clock,
		show:      show,
		at:        show.clamp(Position{Scene: 0}),
		cancel:    func() { runFirstCancelled = true; close(doneFirst) },
		done:      doneFirst,
	}
	situation.enter(runFirst)
	session := &_Session{
		root:      test.Context(),
		stage:     &stage.Stage{},
		clock:     clock,
		situation: situation,
	}

	waitCtx, cancelWait := context.WithCancel(test.Context())
	cancelledErr := make(chan error, 1)
	go func() {
		cancelledErr <- session.gotoAddress(waitCtx, "here", false)
	}()

	select {
	case err := <-cancelledErr:
		test.Fatalf("gotoAddress(here) returned while playing run had held == 0: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if !clock.paused() {
		test.Fatal("expected gotoAddress(here) to pause playing clock while awaiting stillness")
	}
	if runFirstCancelled {
		test.Fatal("gotoAddress(here) cancelled active run before stillness")
	}

	cancelWait()
	select {
	case err := <-cancelledErr:
		if !errors.Is(err, context.Canceled) {
			test.Fatalf("gotoAddress(here) expected context.Canceled, got %v", err)
		}
	case <-time.After(time.Second):
		test.Fatal("gotoAddress(here) did not exit on context cancel")
	}
	if clock.paused() {
		test.Fatal("expected cancelled gotoAddress(here) to resume previously playing clock")
	}
	if runFirstCancelled {
		test.Fatal("cancelled gotoAddress(here) killed active run")
	}

	sleepCtx, cancelSleep := context.WithCancel(test.Context())
	sleepDone := make(chan struct{})
	doneHold := make(chan struct{})
	runHoldCancelled := false
	runHold := &_Run{
		situation: situation,
		clock:     clock,
		show:      show,
		at:        show.clamp(Position{Scene: 0}),
		cancel: func() {
			runHoldCancelled = true
			cancelSleep()
			<-sleepDone
			close(doneHold)
		},
		done: doneHold,
	}
	generationHold := situation.enter(runHold)

	gotoErr := make(chan error, 1)
	go func() {
		gotoErr <- session.gotoAddress(test.Context(), "here", false)
	}()

	select {
	case err := <-gotoErr:
		test.Fatalf("gotoAddress(here) returned before active run held on clock: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if !clock.paused() {
		test.Fatal("expected gotoAddress(here) to pause clock while waiting for stillness")
	}
	if runHoldCancelled {
		test.Fatal("gotoAddress(here) cancelled active run before stillness was reached")
	}

	movedToTail := show.clamp(Position{Scene: 1})
	situation.updateRun(generationHold, _RunUpdate{at: &movedToTail})
	go func() {
		defer close(sleepDone)
		_ = clock.SleepUntil(sleepCtx, clock.Now().Add(time.Hour))
	}()

	select {
	case err := <-gotoErr:
		if err != nil {
			test.Fatalf("gotoAddress(here) returned unexpected error after stillness: %v", err)
		}
	case <-time.After(time.Second):
		test.Fatal("gotoAddress(here) did not finish after active run reached stillness")
	}

	state := situation.state()
	if state.Status != pausedStatus || state.Problem != "" {
		test.Fatalf("expected paused state without problem after gotoAddress(here, false), got %+v", state)
	}
	if state.Position.Scene != 1 || state.Position.SceneId != "tail" {
		test.Fatalf("gotoAddress(here) did not refresh place.at to tail scene: got %+v", state.Position)
	}
	if !clock.paused() {
		test.Fatal("expected clock to remain paused after gotoAddress(here, false)")
	}
	situation.close()
}

func TestShowNearestBeatAdvancesPastAnchorsAcrossStepsAndStretches(test *testing.T) {
	show := &_Show{}
	show.rehearse([]film.PlannedScene{
		{
			SceneIndex: 0,
			ScenePlay: film.ScenePlay{
				Scene: script.Scene{Id: "intro"},
				Stretches: []film.Stretch{
					{
						Steps: []film.StepPlay{
							{Anchor: "start_mark"},
							{Caption: "first"},
							{Caption: "second"},
							{Anchor: "mid_mark"},
							{Caption: "third"},
							{Anchor: "stretch_end_mark"},
						},
					},
					{
						Steps: []film.StepPlay{
							{Anchor: "next_stretch_mark"},
							{Caption: "fourth"},
							{Anchor: "tail_mark"},
						},
					},
				},
			},
		},
	})

	cases := []struct {
		name     string
		position film.Position
		expected int
	}{
		{name: "leading anchor", position: film.Position{Stretch: 0, Step: 0}, expected: 0},
		{name: "mid-stretch anchor", position: film.Position{Stretch: 0, Step: 3}, expected: 2},
		{name: "end-of-stretch anchor before next stretch", position: film.Position{Stretch: 0, Step: 5}, expected: 3},
		{name: "stretch-start anchor", position: film.Position{Stretch: 1, Step: 0}, expected: 3},
		{name: "trailing end-of-scene anchor", position: film.Position{Stretch: 1, Step: 2}, expected: 3},
		{name: "scene end position", position: film.Position{Stretch: 2, Step: 0}, expected: 3},
	}

	for _, testCase := range cases {
		if got := show.nearestBeat(0, testCase.position); got != testCase.expected {
			test.Errorf("%s: nearestBeat(%+v) = %d, want %d", testCase.name, testCase.position, got, testCase.expected)
		}
	}
}
