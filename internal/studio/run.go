package studio

import (
	"context"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/stage"
)

type _Run struct {
	situation *_Situation
	stage     *stage.Stage
	clock     *_Clock
	show      *_Show
	cancel    context.CancelFunc
	done      chan struct{}

	at      Position
	problem string
	playing *_PlayingStretch
}

type _PlayingStretch struct {
	screen  int
	stretch int
	started time.Time
}

func (run *_Run) place() _Place { return _Place{show: run.show, at: run.at} }

const onItsWayNote = "going to the beat"

func (run *_Run) report() State {
	status, note := playingStatus, ""
	switch {
	case run.problem != "":
		status = brokenStatus
	case run.hasEnded():
		status = endedStatus
	case run.playing == nil:
		status, note = loadingStatus, onItsWayNote
	case run.clock.paused():
		status = pausedStatus
	}
	state := run.place().stateAs(status)
	state.Problem, state.Note = run.problem, note
	return state
}

func (run *_Run) hasEnded() bool {
	select {
	case <-run.done:
		return true
	default:
		return false
	}
}

func (run *_Run) sounding() []Event {
	playing := run.playing
	if playing == nil {
		return nil
	}
	var sounding []Event
	if bed := run.show.plannedScreens[playing.screen].Bed; bed != nil {
		sounding = append(sounding, bedEventOf(*bed))
	}
	return append(sounding, run.show.heardFrom(*playing, run.clock.Now().Sub(playing.started))...)
}

func (run *_Run) awaitStillness(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, longestWaitForStillness)
	defer cancel()
	run.clock.awaitStillness(ctx, run.done)
}

func (run *_Run) leave() {
	run.cancel()
	<-run.done
	run.situation.audience.tell(Event{Kind: hushEvent})
}

func (run *_Run) perform(ctx context.Context) {
	err := run.performFrom(ctx, run.at)
	if ctx.Err() != nil {
		close(run.done)
		return
	}
	if err != nil {
		run.endBed()
	}
	run.situation.lock.Lock()
	if err != nil {
		run.problem = err.Error()
	}
	close(run.done)
	run.situation.lock.Unlock()
	run.situation.publish()
}

func (run *_Run) performFrom(ctx context.Context, from Position) error {
	show := run.show
	if len(show.plannedScreens) == 0 {
		return nil
	}
	if err := run.stage.ResetApp(); err != nil {
		return err
	}
	for _, screen := range show.browserScreensToHurryBefore(from.Screen) {
		hurried := show.plannedScreens[screen].ScreenPlay
		hurried.From = hurried.End()
		for _, err := range run.stage.Perform(ctx, hurried) {
			if err != nil {
				return fault.Wrapf(err, "moviefilm.screens[%d]", screen)
			}
		}
	}
	for screen := from.Screen; screen < len(show.plannedScreens); screen++ {
		screenPlay := show.plannedScreens[screen].ScreenPlay
		if screen == from.Screen {
			screenPlay.From = show.beats[screen][from.Beat]
		}
		for moment, err := range run.stage.Perform(ctx, screenPlay) {
			if err != nil {
				return fault.Wrapf(err, "moviefilm.screens[%d]", screen)
			}
			run.follow(screen, moment)
		}
	}
	return nil
}

func (run *_Run) follow(screen int, moment film.Moment) {
	plannedScreen := run.show.plannedScreens[screen]
	switch moment.Kind {
	case film.SceneSet:
		if bed := plannedScreen.Bed; bed != nil && !run.isSounding(bed) {
			run.situation.audience.tell(bedEventOf(*bed))
		}
	case film.StretchStarted:
		playing := _PlayingStretch{screen: screen, stretch: moment.Position.Stretch, started: moment.At}
		skipped := plannedScreen.ScreenPlay.Stretches[playing.stretch].Steps[moment.Position.Step].At
		run.situation.lock.Lock()
		run.playing = &playing
		for _, event := range run.show.heardFrom(playing, skipped) {
			run.situation.audience.tell(event)
		}
		run.situation.lock.Unlock()
		run.situation.publish()
	case film.StepStarted:
		if beat, isBeat := run.show.beatOf(screen, moment.Position); isBeat {
			run.situation.lock.Lock()
			run.at = Position{Screen: screen, Beat: beat}
			run.situation.lock.Unlock()
			run.situation.publish()
		}
	case film.ActionSounded:
		event := eventOf(plannedScreen.CueOf(moment.SoundCue))
		event.Kind, event.Delay = soundEvent, max(0, moment.At.Sub(run.clock.Now())).Seconds()
		run.situation.audience.tell(event)
	}
}

func (run *_Run) isSounding(bed *film.Bed) bool {
	return run.playing != nil && run.show.plannedScreens[run.playing.screen].Bed == bed
}

func (run *_Run) endBed() {
	if run.playing == nil {
		return
	}
	if bed := run.show.plannedScreens[run.playing.screen].Bed; bed != nil {
		run.situation.audience.tell(Event{Kind: bedEndEvent, Fade: time.Duration(bed.Fade.Out).Seconds()})
	}
}

func (show *_Show) heardFrom(playing _PlayingStretch, skipped time.Duration) []Event {
	plannedScreen := show.plannedScreens[playing.screen]
	heard := plannedScreen.Heard[playing.stretch]
	voice := eventOf(heard.Voice)
	voice.Kind, voice.Offset = voiceEvent, skipped.Seconds()
	for _, placed := range heard.Sounds {
		if placed.At >= skipped {
			sound := eventOf(placed.Cue)
			sound.Kind, sound.Delay = soundEvent, (placed.At - skipped).Seconds()
			voice.Sounds = append(voice.Sounds, sound)
		}
	}
	heardEvents := []Event{voice}
	if show.endsItsBed(playing.screen) {
		left := max(plannedScreen.ScreenPlay.LengthFrom(playing.stretch)-skipped, 0)
		fade := min(time.Duration(plannedScreen.Bed.Fade.Out), left)
		heardEvents = append(heardEvents, Event{Kind: bedEndEvent, Delay: (left - fade).Seconds(), Fade: fade.Seconds()})
	}
	return heardEvents
}

func eventOf(cue film.Cue) Event {
	return Event{Clip: keyOf(cue.Clip), Volume: cue.Volume}
}

func bedEventOf(bed film.Bed) Event {
	event := eventOf(bed.Cue)
	event.Kind, event.Loop, event.Fade = bedEvent, bed.Loop, time.Duration(bed.Fade.In).Seconds()
	return event
}
