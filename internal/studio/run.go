package studio

import (
	"context"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/stage"
)

type _Run struct {
	situation  *_Situation
	stage      *stage.Stage
	clock      *_Clock
	show       *_Show
	generation uint64
	cancel     context.CancelFunc
	done       chan struct{}

	at           Position
	startPoint   film.ResolvedPoint
	problem      string
	ended        bool
	playing      *_PlayingStretch
	activeTracks map[string]*film.Track
}

type _RunSnapshot struct {
	show    *_Show
	clock   *_Clock
	done    <-chan struct{}
	at      Position
	problem string
	ended   bool
	playing *_PlayingStretch
}

type _PlayingStretch struct {
	scene   int
	stretch int
	started time.Time
}

func (run *_Run) capture() _Snapshot {
	return _RunSnapshot{
		show:    run.show,
		clock:   run.clock,
		done:    run.done,
		at:      run.at,
		problem: run.problem,
		ended:   run.ended,
		playing: run.playing,
	}
}

func (snapshot _RunSnapshot) place() _Place { return _Place{show: snapshot.show, at: snapshot.at} }

const onItsWayNote = "going to the beat"

func (snapshot _RunSnapshot) report() State {
	status, note := playingStatus, ""
	switch {
	case snapshot.problem != "":
		status = brokenStatus
	case snapshot.ended || snapshot.hasEnded():
		status = endedStatus
	case snapshot.playing == nil:
		status, note = loadingStatus, onItsWayNote
	case snapshot.clock.paused():
		status = pausedStatus
	}
	state := snapshot.place().stateAs(status)
	state.Problem, state.Note = snapshot.problem, note
	return state
}

func (snapshot _RunSnapshot) hasEnded() bool {
	if snapshot.done == nil {
		return false
	}
	select {
	case <-snapshot.done:
		return true
	default:
		return false
	}
}

func (snapshot _RunSnapshot) sounding() []Event {
	playing := snapshot.playing
	if playing == nil || snapshot.ended || snapshot.hasEnded() || snapshot.problem != "" {
		return nil
	}
	stretchElapsed := max(snapshot.clock.Now().Sub(playing.started), 0)
	scenePlay := snapshot.show.plannedScenes[playing.scene].ScenePlay
	sceneElapsed := scenePlay.TotalLength() - scenePlay.LengthFrom(playing.stretch) + stretchElapsed
	var sounding []Event
	for _, track := range snapshot.show.plannedScenes[playing.scene].Tracks {
		sounding = append(sounding, trackEventOf(snapshot.show, playing.scene, *track, sceneElapsed))
	}
	return append(sounding, snapshot.show.heardFrom(*playing, stretchElapsed)...)
}

func (run *_Run) awaitStillness(ctx context.Context) error {
	waitCtx, cancel := context.WithTimeout(ctx, longestWaitForStillness)
	defer cancel()
	return run.clock.awaitStillness(waitCtx, run.done)
}

func (run *_Run) leave() {
	run.cancel()
	<-run.done
	run.situation.audience.tell(Event{Kind: hushEvent})
}

func (run *_Run) perform(ctx context.Context) {
	defer close(run.done)
	err := run.performFrom(ctx, run.startPoint)
	if ctx.Err() != nil {
		return
	}
	problem := ""
	if err != nil {
		run.endAllTracks()
		problem = err.Error()
	}
	if run.situation.finishRun(run.generation, problem) {
		run.situation.publishFor(run.generation)
	}
}

func (run *_Run) performFrom(ctx context.Context, from film.ResolvedPoint) error {
	show := run.show
	if len(show.plannedScenes) == 0 {
		return nil
	}
	if !from.FromLive {
		if err := run.stage.ResetApp(); err != nil {
			return err
		}
		for _, hurry := range film.BuildHurryScenes(show.loaded, from.SceneIndex) {
			if err := run.stage.HurryScene(ctx, hurry); err != nil {
				return fault.Wrapf(err, "moviefilm.scenes[%d]", hurry.SceneIndex)
			}
		}
	}
	for sceneIndex := from.SceneIndex; sceneIndex < len(show.plannedScenes); sceneIndex++ {
		scenePlay := show.plannedScenes[sceneIndex].ScenePlay
		if sceneIndex == from.SceneIndex {
			scenePlay.From = from.Position
			scenePlay.FromOffset = from.Offset
			scenePlay.FromLive = from.FromLive
			overlays, kept := film.FoldStateBefore(show.loaded, sceneIndex)
			scenePlay.Overlays = overlays
			scenePlay.KeptLayers = kept
		}
		for moment, err := range run.stage.Perform(ctx, scenePlay) {
			if err != nil {
				return fault.Wrapf(err, "moviefilm.scenes[%d]", sceneIndex)
			}
			run.follow(sceneIndex, moment)
		}
	}
	return nil
}

func (run *_Run) follow(sceneIndex int, moment film.Moment) {
	plannedScene := run.show.plannedScenes[sceneIndex]
	switch moment.Kind {
	case film.SceneSet:
		run.syncTracks(sceneIndex)
		beat := run.show.nearestBeat(sceneIndex, run.startPoint.Position)
		if sceneIndex != run.startPoint.SceneIndex {
			beat = 0
		}
		at := run.show.clamp(Position{Scene: sceneIndex, Beat: beat})
		run.situation.updateRun(run.generation, _RunUpdate{at: &at})
	case film.StretchStarted:
		playing := _PlayingStretch{scene: sceneIndex, stretch: moment.Position.Stretch, started: moment.At}
		var skipped time.Duration
		steps := plannedScene.ScenePlay.Stretches[playing.stretch].Steps
		if moment.Position.Step < len(steps) {
			skipped = steps[moment.Position.Step].At
		}
		if sceneIndex == run.startPoint.SceneIndex && moment.Position == run.startPoint.Position {
			skipped += run.startPoint.Offset
		}
		heard := run.show.heardFrom(playing, skipped)
		if run.situation.updateRun(run.generation, _RunUpdate{playing: &playing}) {
			run.situation.tellFor(run.generation, heard...)
			run.situation.publishFor(run.generation)
		}
	case film.StepStarted:
		if beat, isBeat := run.show.beatOf(sceneIndex, moment.Position); isBeat {
			at := run.show.clamp(Position{Scene: sceneIndex, Beat: beat})
			if run.situation.updateRun(run.generation, _RunUpdate{at: &at}) {
				run.situation.publishFor(run.generation)
			}
		}
	case film.ActionSounded:
		event := eventOf(plannedScene.CueOf(moment.SoundCue))
		event.Kind, event.Delay = soundEvent, max(0, moment.At.Sub(run.clock.Now())).Seconds()
		run.situation.tellFor(run.generation, event)
	}
}

func (run *_Run) syncTracks(sceneIndex int) {
	if run.activeTracks == nil {
		run.activeTracks = map[string]*film.Track{}
	}
	nextByName := map[string]*film.Track{}
	for _, track := range run.show.plannedScenes[sceneIndex].Tracks {
		nextByName[track.Name] = track
	}
	var events []Event
	for name, active := range run.activeTracks {
		if nextByName[name] != active {
			events = append(events, Event{Kind: bedEndEvent, Track: name, Fade: time.Duration(active.Fade.Out).Seconds()})
			delete(run.activeTracks, name)
		}
	}
	var elapsed time.Duration
	if sceneIndex == run.startPoint.SceneIndex {
		elapsed = run.show.plannedScenes[sceneIndex].ScenePlay.PlannedTimeAt(run.startPoint.Position) + run.startPoint.Offset
	}
	for _, track := range run.show.plannedScenes[sceneIndex].Tracks {
		if run.activeTracks[track.Name] != track {
			run.activeTracks[track.Name] = track
			events = append(events, trackEventOf(run.show, sceneIndex, *track, elapsed))
		}
	}
	run.situation.tellFor(run.generation, events...)
}

func (run *_Run) endAllTracks() {
	var events []Event
	for name, active := range run.activeTracks {
		events = append(events, Event{Kind: bedEndEvent, Track: name, Fade: time.Duration(active.Fade.Out).Seconds()})
	}
	run.activeTracks = nil
	run.situation.tellFor(run.generation, events...)
}

func (show *_Show) heardFrom(playing _PlayingStretch, skipped time.Duration) []Event {
	plannedScene := show.plannedScenes[playing.scene]
	var heardEvents []Event
	if playing.stretch < len(plannedScene.Heard) {
		heard := plannedScene.Heard[playing.stretch]
		voice := eventOf(heard.Voice)
		voice.Kind, voice.Offset = voiceEvent, skipped.Seconds()
		for _, placed := range heard.Sounds {
			if placed.At >= skipped {
				sound := eventOf(placed.Cue)
				sound.Kind, sound.Delay = soundEvent, (placed.At - skipped).Seconds()
				voice.Sounds = append(voice.Sounds, sound)
			}
		}
		if voice.Clip != "" || len(voice.Sounds) > 0 {
			heardEvents = append(heardEvents, voice)
		}
	}
	left := max(plannedScene.ScenePlay.LengthFrom(playing.stretch)-skipped, 0)
	for _, track := range plannedScene.Tracks {
		if show.endsTrack(playing.scene, track) {
			fade := min(time.Duration(track.Fade.Out), left)
			heardEvents = append(heardEvents, Event{
				Kind:  bedEndEvent,
				Track: track.Name,
				Delay: (left - fade).Seconds(),
				Fade:  fade.Seconds(),
			})
		}
	}
	return heardEvents
}

func eventOf(cue film.Cue) Event {
	return Event{Clip: keyOf(cue.Clip), Volume: cue.Volume}
}

func trackEventOf(show *_Show, sceneIndex int, track film.Track, elapsed time.Duration) Event {
	event := eventOf(track.Cue)
	event.Kind = bedEvent
	event.Track = track.Name
	event.Loop = track.Loop
	event.Fade = time.Duration(track.Fade.In).Seconds()
	clipDuration := time.Duration(show.loaded.Sounds[track.SoundName].Duration)
	if track.End == script.EndExit && clipDuration > 0 {
		var spanLength time.Duration
		for _, candidate := range show.plannedScenes[sceneIndex].Tracks {
			if candidate.Name == track.Name {
				spanLength = show.trackSpanLengthFrom(sceneIndex, candidate)
				break
			}
		}
		remaining := max(spanLength-max(elapsed, 0), 0)
		if remaining > clipDuration {
			event.Delay = (remaining - clipDuration).Seconds()
		} else if clipDuration > remaining {
			event.Offset = (clipDuration - remaining).Seconds()
		}
	}
	return event
}
