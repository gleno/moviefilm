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

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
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
		plannedScenes: []film.PlannedScene{{SceneIndex: 0}},
		beats:         [][]film.Position{{{}}},
	}
	clock := newPausedClock()
	done := make(chan struct{})
	run := &_Run{
		situation: situation,
		clock:     clock,
		show:      show,
		cancel:    func() { close(done) },
		done:      done,
	}
	situation.enter(run)
	studio := &Studio{
		session: &_Session{
			root:      test.Context(),
			clock:     clock,
			situation: situation,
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
	if _, err := studio.Shot(cancelled, ShotRequest{}); !errors.Is(err, context.Canceled) {
		test.Fatalf("Shot expected context.Canceled, got %v", err)
	}
	if err := studio.PerformStep(cancelled, `{click: "#go"}`); !errors.Is(err, context.Canceled) {
		test.Fatalf("PerformStep expected context.Canceled, got %v", err)
	}
	situation.close()
}

func TestSessionShootRejectsOffsetOnHere(test *testing.T) {
	situation := newSituation()
	show := &_Show{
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
