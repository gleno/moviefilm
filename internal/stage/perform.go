package stage

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"
	"github.com/gleno/jaml"
	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

func (stage *Stage) Act(ctx context.Context, act script.Act) error {
	err := act.PerformWith(stage.handsFor(ctx), script.InTime)
	return fault.Coalesce(err, stage.takePageError())
}

type _Hands struct {
	ctx    context.Context
	stage  *Stage
	script script.Script
	clock  film.PlayClock
}

func (stage *Stage) handsFor(ctx context.Context) _Hands {
	return _Hands{ctx: ctx, stage: stage, script: ioc.GetProvided[script.Script](ctx), clock: clockOf(ctx)}
}

func clockOf(ctx context.Context) film.PlayClock {
	if clock, isProvided := ioc.GetOptionalProvided[film.PlayClock](ctx); isProvided {
		return clock
	}
	return film.WallClock{}
}

func (hands _Hands) Point(selector string, glide time.Duration) error {
	box, exists, err := hands.findBox(selector)
	if err != nil {
		return err
	}
	if !exists {
		return fault.Errorf("stage: the pointer has no %s to point at", selector)
	}
	_, err = hands.stage.call("movePointer", map[string]any{"visible": true, "x": box.centerX(), "y": box.centerY(), "glide": glide.Milliseconds()})
	return err
}

func (hands _Hands) HidePointer() error {
	_, err := hands.stage.call("movePointer", map[string]any{"visible": false, "x": 0, "y": 0, "glide": 0})
	return err
}

func (hands _Hands) Click(selector string) error {
	return fault.Wrapf(hands.stage.app().Locator(selector).First().Click(), "stage: clicking %s", selector)
}

func (hands _Hands) Type(keystrokes []script.Keystroke) error {
	keyboard := hands.stage.page.Keyboard()
	due := hands.clock.Now()
	for _, keystroke := range keystrokes {
		if err := hands.clock.SleepUntil(hands.ctx, due); err != nil {
			return err
		}
		if err := keyboard.Type(string(keystroke.Character)); err != nil {
			return fault.Wrap(err, "stage: typing")
		}
		if err := hands.stage.tellOfAStruckKey(); err != nil {
			return err
		}
		due = due.Add(keystroke.Lasts)
	}
	return hands.clock.SleepUntil(hands.ctx, due)
}

func (hands _Hands) Press(key string) error {
	if err := hands.stage.page.Keyboard().Press(key); err != nil {
		return fault.Wrapf(err, "stage: pressing %s", key)
	}
	return hands.stage.tellOfAStruckKey()
}

const announceAStruckKey = `() => { window.dispatchEvent(new Event("moviefilm:key")); }`

func (stage *Stage) tellOfAStruckKey() error {
	_, err := stage.page.Evaluate(announceAStruckKey)
	return fault.Wrap(err, "stage: telling the stage page of a struck key")
}

func (hands _Hands) ScrollTo(selector string) error {
	return fault.Wrapf(hands.stage.app().Locator(selector).First().ScrollIntoViewIfNeeded(), "stage: scrolling to %s", selector)
}

func (hands _Hands) GoTo(address string) error {
	_, err := hands.stage.app().Goto(address)
	return fault.Wrapf(err, "stage: going to %s", address)
}

func (hands _Hands) Rest(length time.Duration) error {
	return hands.clock.SleepUntil(hands.ctx, hands.clock.Now().Add(length))
}

func (hands _Hands) findBox(selector string) (_Box, bool, error) {
	element := hands.stage.app().Locator(selector).First()
	if found, err := element.Count(); err != nil || found == 0 {
		return _Box{}, false, fault.Wrapf(err, "stage: looking for %s", selector)
	}
	boundingBox, err := element.BoundingBox()
	if err != nil || boundingBox == nil {
		return _Box{}, false, fault.Wrapf(err, "stage: measuring %s", selector)
	}
	return _Box{X: boundingBox.X, Y: boundingBox.Y, Width: boundingBox.Width, Height: boundingBox.Height}, true, nil
}

func (hands _Hands) AwaitReady(ready *jaml.Expression) error {
	if ready == nil {
		return nil
	}
	selector, isText, err := hands.script.ReadyText(hands.ctx, ready)
	if err != nil {
		return err
	}
	if !isText {
		return hands.awaitReadyAnswer(ready)
	}
	appeared := make(chan error, 1)
	go func() {
		waited := playwright.LocatorWaitForOptions{State: playwright.WaitForSelectorStateVisible, Timeout: playwright.Float(0)}
		appeared <- hands.stage.app().Locator(selector).First().WaitFor(waited)
	}()
	select {
	case err := <-appeared:
		return fault.Wrapf(err, "stage: waiting for %s", selector)
	case <-hands.ctx.Done():
		return hands.ctx.Err()
	}
}

const readTextAndAddressAsTheyChange = `() => {
	if (!window.moviefilmAnnounces) {
		window.moviefilmAnnounces = true;
		new MutationObserver(() => window.` + changedName + `()).observe(document, {subtree: true, childList: true, characterData: true, attributes: true});
	}
	return [document.body ? document.body.innerText : "", location.href];
}`

func (hands _Hands) awaitReadyAnswer(ready *jaml.Expression) error {
	app := hands.stage.app()
	for {
		read, err := app.Evaluate(readTextAndAddressAsTheyChange)
		if isGoingToAnotherPage(err) {
			if err := app.WaitForLoadState(); err != nil {
				return fault.Wrap(err, "stage: waiting for the page it went to")
			}
			continue
		}
		if err != nil {
			return fault.Wrap(err, "stage: reading the page")
		}
		textAndAddress := read.([]any)
		isReady, err := hands.script.IsReady(hands.ctx, ready, textAndAddress[0], textAndAddress[1])
		if err != nil || isReady {
			return err
		}
		select {
		case <-hands.stage.changed:
		case <-hands.ctx.Done():
			return hands.ctx.Err()
		}
	}
}

const leftItsDocument = "Execution context was destroyed"

func isGoingToAnotherPage(err error) bool {
	var thrown *playwright.Error
	return errors.As(err, &thrown) && strings.Contains(thrown.Message, leftItsDocument)
}
