package stage

import (
	"context"
	"encoding/json/v2"
	"errors"
	"maps"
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

func (hands _Hands) UpdateLayer(update script.LayerUpdate, over time.Duration) error {
	state := hands.stage.liveLayers[update.Name]
	if state == nil {
		if update.Name == script.BuiltinPointer {
			state = &_LayerState{
				name:      script.BuiltinPointer,
				template:  builtinPointer,
				arguments: map[string]any{},
				zIndex:    1500,
				isOverlay: true,
			}
			hands.stage.liveLayers[update.Name] = state
		} else {
			return fault.Errorf("stage: no layer named %q", update.Name)
		}
	}
	if len(update.Arguments) > 0 {
		if state.arguments == nil {
			state.arguments = map[string]any{}
		}
		maps.Copy(state.arguments, update.Arguments)
	}
	if update.State != "" {
		state.state = update.State
	}
	if update.Show != nil {
		state.visible = *update.Show
	}
	if update.At != "" {
		state.at = update.At
	}
	if !state.visible {
		_, err := hands.stage.call("hideLayer", state.name)
		return fault.Coalesce(err, hands.stage.takePageError())
	}
	var containerBox any
	if state.place != nil {
		box, err := hands.resolvePlace(*state.place, state.name)
		if err != nil {
			return err
		}
		containerBox = box
	}
	shown := map[string]any{
		"args":  nonNilMap(state.arguments),
		"state": state.state,
	}
	if state.at != "" {
		targetBox, err := hands.findTargetBox(state.at, state.name)
		if err != nil {
			return err
		}
		shown["at"] = targetBox
	}
	if over > 0 {
		shown["over"] = over.Milliseconds()
	}
	var err error
	if !state.mounted {
		_, err = hands.stage.call("mountLayer", state.name, state.template, shown, containerBox, state.zIndex)
		state.mounted = err == nil
	} else {
		_, err = hands.stage.call("updateLayer", state.name, shown, containerBox)
	}
	if err != nil {
		return err
	}
	if err := hands.stage.takePageError(); err != nil {
		return err
	}
	if over > 0 {
		return hands.Rest(over)
	}
	return nil
}

func (hands _Hands) resolvePlace(place script.Place, layerName string) (_Box, error) {
	surroundings := _Surroundings{stage: hands.stage.size}
	if place.Popover != nil {
		anchor, err := hands.findTargetBox(place.Popover.Of, layerName)
		if err != nil {
			return _Box{}, err
		}
		surroundings.anchor = &anchor
	}
	return placeBox(place, surroundings), nil
}

func (hands _Hands) findTargetBox(target string, forLayer string) (_Box, error) {
	targetLayer, selector, ok := script.SplitTarget(target)
	if !ok {
		return _Box{}, fault.Errorf("stage: layer %q target %q is not \"<layer> <selector>\"", forLayer, target)
	}
	if targetLayer == hands.stage.browserLayerName || targetLayer == "app" {
		return hands.findAppBox(targetLayer, selector, forLayer)
	}
	raw, err := hands.stage.call("measureInLayer", targetLayer, selector)
	if err != nil {
		return _Box{}, err
	}
	if raw == nil {
		return _Box{}, fault.Errorf("stage: layer %q could not find visible %q in layer %q", forLayer, selector, targetLayer)
	}
	box, err := decodeBox(raw)
	if err != nil || box.Width <= 0 || box.Height <= 0 {
		return _Box{}, fault.Errorf("stage: layer %q target %q in layer %q has 0x0 size", forLayer, selector, targetLayer)
	}
	return box, nil
}

func (hands _Hands) findAppBox(targetLayer string, selector string, forLayer string) (_Box, error) {
	appFrame := hands.stage.app()
	if appFrame == nil {
		return _Box{}, fault.Errorf("stage: layer %q cannot target %q because no browser layer is active", forLayer, selector)
	}
	element := appFrame.Locator(selector).First()
	count, err := element.Count()
	if err != nil {
		return _Box{}, fault.Wrapf(err, "stage: looking for %s in %s", selector, targetLayer)
	}
	if count == 0 {
		return _Box{}, fault.Errorf("stage: layer %q target %q not found in layer %q", forLayer, selector, targetLayer)
	}
	boundingBox, err := element.BoundingBox()
	if err != nil {
		return _Box{}, fault.Wrapf(err, "stage: measuring %s in %s", selector, targetLayer)
	}
	if boundingBox == nil || boundingBox.Width <= 0 || boundingBox.Height <= 0 {
		return _Box{}, fault.Errorf("stage: layer %q target %q in layer %q is hidden or 0x0", forLayer, selector, targetLayer)
	}
	box := _Box{X: boundingBox.X, Y: boundingBox.Y, Width: boundingBox.Width, Height: boundingBox.Height}
	rawAppBox, err := hands.stage.call("appBox")
	if err == nil && rawAppBox != nil {
		if frameBox, err := decodeBox(rawAppBox); err == nil && !box.intersects(frameBox) {
			return _Box{}, fault.Errorf("stage: layer %q target %q in layer %q is scrolled outside the visible app viewport", forLayer, selector, targetLayer)
		}
	}
	return box, nil
}

func decodeBox(raw any) (_Box, error) {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return _Box{}, err
	}
	var box _Box
	return box, json.Unmarshal(encoded, &box)
}

func nonNilMap(values map[string]any) map[string]any {
	if values == nil {
		return map[string]any{}
	}
	return values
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

func (hands _Hands) Open(address string, ready *jaml.Expression) error {
	if _, err := hands.stage.app().Goto(address); err != nil {
		return fault.Wrapf(err, "stage: going to %s", address)
	}
	return hands.AwaitReady(ready)
}

func (hands _Hands) Rest(length time.Duration) error {
	if length <= 0 {
		return nil
	}
	return hands.clock.SleepUntil(hands.ctx, hands.clock.Now().Add(length))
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
