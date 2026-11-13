package stage

import (
	"context"
	"errors"
	"iter"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

const noInlay = -1

var errAudienceLeft = fault.Sentinel("the audience left")

type _Performance struct {
	hands      _Hands
	screenPlay film.ScreenPlay
	tell       func(film.Moment) error
	inlayStep  int
}

func (stage *Stage) PlayScreen(ctx context.Context, screenPlay film.ScreenPlay, picture film.Picture) (film.Played, error) {
	if err := stage.drawCurtain(screenPlay.OpensOn); err != nil {
		return film.Played{}, err
	}
	played, err := stage.filmPerformance(ctx, screenPlay, picture)
	return played, fault.Coalesce(err, stage.dropCurtain())
}

func (stage *Stage) filmPerformance(ctx context.Context, screenPlay film.ScreenPlay, picture film.Picture) (film.Played, error) {
	clock := newFrameClock(film.FrameRate(ioc.GetProvided[script.Script](ctx).Moviefilm.FramesPerSecond))
	ctx, fail := context.WithCancelCause(ioc.WithOverride(ctx, ioc.As[film.PlayClock](clock)))
	defer fail(nil)
	var played film.Played
	var camera *_Camera
	var playErr error
	for moment, err := range stage.Perform(ctx, screenPlay) {
		switch {
		case err != nil:
			playErr = err
		case moment.Kind == film.SceneSet:
			camera, playErr = stage.startFilming(clock, picture, fail)
		default:
			played.Note(moment, clock.started)
		}
		if playErr != nil {
			break
		}
	}
	if camera == nil {
		return played, playErr
	}
	length, filmErr := camera.end()
	played.Length = length
	played.Closing = camera.lastShot
	return played, fault.Coalesce(filmErr, playErr)
}

func (stage *Stage) Perform(ctx context.Context, screenPlay film.ScreenPlay) iter.Seq2[film.Moment, error] {
	return func(yield func(film.Moment, error) bool) {
		tell := func(moment film.Moment) error {
			if !yield(moment, nil) {
				return errAudienceLeft
			}
			return nil
		}
		performance := &_Performance{hands: stage.handsFor(ctx), screenPlay: screenPlay, tell: tell, inlayStep: noInlay}
		err := performance.play()
		if errors.Is(err, errAudienceLeft) {
			return
		}
		if err := fault.Coalesce(err, stage.takePageError()); err != nil {
			yield(film.Moment{}, err)
		}
	}
}

func (performance *_Performance) play() error {
	screenPlay := performance.screenPlay
	if err := performance.setScene(); err != nil {
		return err
	}
	if err := performance.hurryThrough(screenPlay.StepsBefore(screenPlay.From)); err != nil {
		return err
	}
	if err := performance.tell(film.Moment{Kind: film.SceneSet, At: performance.hands.clock.Now()}); err != nil {
		return err
	}
	for index := screenPlay.From.Stretch; index < len(screenPlay.Stretches); index++ {
		from := film.Position{Stretch: index}
		if index == screenPlay.From.Stretch {
			from.Step = screenPlay.From.Step
		}
		if err := performance.playStretch(screenPlay.Stretches[index], from); err != nil {
			return err
		}
	}
	if _, err := performance.hands.stage.call("caption", ""); err != nil {
		return err
	}
	return performance.showInlay(nil)
}

func (performance *_Performance) setScene() error {
	stage, screen := performance.hands.stage, performance.screenPlay.Screen
	if _, err := stage.call("caption", ""); err != nil {
		return err
	}
	if _, err := stage.call("hide", "inlay"); err != nil {
		return err
	}
	if screen.Template != nil {
		if err := performance.setTemplateScreen(screen.Template.TemplateWithSteps); err != nil {
			return err
		}
	} else if err := performance.setBrowserScreen(*screen.Browser); err != nil {
		return err
	}
	_, err := stage.call("afterPaint")
	return err
}

func (performance *_Performance) setTemplateScreen(template script.TemplateWithSteps) error {
	stage := performance.hands.stage
	if _, err := stage.call("hideApp"); err != nil {
		return err
	}
	if _, err := stage.call("hide", "frame"); err != nil {
		return err
	}
	opening := performance.screenPlay.Stretches[0].Steps[0].TemplateChange
	_, err := stage.call("show", "screen", template.Name, asShown(*opening))
	return err
}

func (performance *_Performance) setBrowserScreen(browser script.Browser) error {
	stage := performance.hands.stage
	if _, err := stage.call("hide", "screen"); err != nil {
		return err
	}
	if err := performance.setFrame(browser.Frame); err != nil {
		return err
	}
	if browser.Start != "" && stage.app().URL() != browser.Start {
		if _, err := stage.app().Goto(browser.Start); err != nil {
			return fault.Wrapf(err, "stage: going to %s", browser.Start)
		}
	}
	return performance.hands.AwaitReady(browser.Ready)
}

func (performance *_Performance) setFrame(frame *script.Frame) error {
	stage := performance.hands.stage
	if frame == nil {
		if _, err := stage.call("hide", "frame"); err != nil {
			return err
		}
		_, err := stage.call("placeApp", nil)
		return err
	}
	template := performance.hands.script.Templates[frame.Template.Name]
	opening := film.TemplateChange{Arguments: frame.Template.Arguments}
	if len(template.States) > 0 {
		opening.State = template.States[0]
	}
	if _, err := stage.call("keep", "frame", frame.Template.Name, asShown(opening)); err != nil {
		return err
	}
	_, err := stage.call("placeApp", frame.Selector)
	return err
}

func asShown(templateChange film.TemplateChange) map[string]any {
	args := templateChange.Arguments
	if args == nil {
		args = map[string]any{}
	}
	return map[string]any{"args": args, "state": templateChange.State}
}

func (performance *_Performance) hurryThrough(stepPlays []film.StepPlay) error {
	for _, stepPlay := range stepPlays {
		stepPlay.Caption = ""
		if err := performance.playStep(stepPlay, script.Hurried); err != nil {
			return err
		}
	}
	return nil
}

func (performance *_Performance) playStretch(stretch film.Stretch, from film.Position) error {
	clock := performance.hands.clock
	started := clock.Now().Add(-stretch.Steps[from.Step].At)
	if err := performance.tell(film.Moment{Kind: film.StretchStarted, At: started, Position: from}); err != nil {
		return err
	}
	for step := from.Step; step < len(stretch.Steps); step++ {
		stepPlay := stretch.Steps[step]
		if err := clock.SleepUntil(performance.hands.ctx, started.Add(stepPlay.At)); err != nil {
			return err
		}
		if err := performance.tell(film.Moment{Kind: film.StepStarted, At: clock.Now(), Position: film.Position{Stretch: from.Stretch, Step: step}}); err != nil {
			return err
		}
		if err := performance.playStep(stepPlay, script.InTime); err != nil {
			return err
		}
	}
	if err := clock.SleepUntil(performance.hands.ctx, started.Add(stretch.Length)); err != nil {
		return err
	}
	return performance.hands.Rest(stretch.Linger)
}

func (performance *_Performance) playStep(stepPlay film.StepPlay, pace script.Pace) error {
	stage := performance.hands.stage
	if performance.screenPlay.BurnCaptions {
		if _, err := stage.call("caption", stepPlay.Caption); err != nil {
			return err
		}
	}
	if stepPlay.TemplateChange != nil {
		if _, err := stage.call("change", "screen", asShown(*stepPlay.TemplateChange)); err != nil {
			return err
		}
	}
	if err := performance.showInlay(stepPlay.InlayPlay); err != nil {
		return err
	}
	for _, action := range stepPlay.Actions {
		if err := performance.perform(action, pace); err != nil {
			return err
		}
	}
	return nil
}

func (performance *_Performance) perform(action script.Action, pace script.Pace) error {
	act := action.Act()
	if action.Sound != nil && pace == script.InTime {
		started := performance.hands.clock.Now()
		for _, since := range act.SoundsAt() {
			sounded := film.Moment{Kind: film.ActionSounded, At: started.Add(since), SoundCue: *action.Sound}
			if err := performance.tell(sounded); err != nil {
				return err
			}
		}
	}
	return act.PerformWith(performance.hands, pace)
}

func (performance *_Performance) showInlay(inlayPlay *film.InlayPlay) error {
	stage := performance.hands.stage
	switch {
	case inlayPlay == nil:
		performance.inlayStep = noInlay
		_, err := stage.call("hide", "inlay")
		return err
	case inlayPlay.Step == performance.inlayStep:
		_, err := stage.call("change", "inlay", asShown(inlayPlay.TemplateChange))
		return err
	}
	surroundings := _Surroundings{stage: stage.size}
	if inlayPlay.Inlay.Selector != "" {
		anchor, exists, err := performance.hands.findBox(inlayPlay.Inlay.Selector)
		if err != nil || !exists {
			return err
		}
		surroundings.anchor = &anchor
	}
	performance.inlayStep = inlayPlay.Step
	if _, err := stage.call("placeInlay", placeInlay(inlayPlay.Inlay, surroundings)); err != nil {
		return err
	}
	_, err := stage.call("show", "inlay", inlayPlay.Inlay.Template.Name, asShown(inlayPlay.TemplateChange))
	return err
}
