package stage

import (
	"cmp"
	"context"
	"errors"
	"iter"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"
	"github.com/gleno/jaml"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

var errAudienceLeft = fault.Sentinel("the audience left")

type _Performance struct {
	hands     _Hands
	scenePlay film.ScenePlay
	tell      func(film.Moment) error
}

func (stage *Stage) HurryScene(ctx context.Context, scenePlay film.ScenePlay) error {
	performance := &_Performance{
		hands:     stage.handsFor(ctx),
		scenePlay: scenePlay,
		tell:      func(film.Moment) error { return nil },
	}
	if err := performance.setScene(); err != nil {
		return err
	}
	var allSteps []film.StepPlay
	for _, stretch := range scenePlay.Stretches {
		allSteps = append(allSteps, stretch.Steps...)
	}
	return performance.hurryThrough(allSteps)
}

func (stage *Stage) PlayScene(ctx context.Context, scenePlay film.ScenePlay, picture film.Picture) (film.Played, error) {
	if err := stage.drawCurtain(scenePlay.OpensOn, scenePlay.Scene.Transition); err != nil {
		return film.Played{}, fault.Coalesce(err, stage.dropCurtain())
	}
	played, err := stage.filmPerformance(ctx, scenePlay, picture, false)
	if err == nil {
		report, auditErr := stage.Audit()
		played.Diagnostics = report.Diagnostics
		if auditErr != nil {
			err = auditErr
		} else if hard := report.HardError(); hard != nil {
			err = hard
		} else if scenePlay.Strict {
			err = report.WarningError()
		}
	}
	return played, fault.Coalesce(err, stage.dropCurtain())
}

func (stage *Stage) filmPerformance(ctx context.Context, scenePlay film.ScenePlay, picture film.Picture, fast bool) (film.Played, error) {
	return stage.filmPerformanceWhileHeld(ctx, scenePlay, picture, fast, nil)
}

func (stage *Stage) filmPerformanceWhileHeld(ctx context.Context, scenePlay film.ScenePlay, picture film.Picture, fast bool, whileHeld func() error) (film.Played, error) {
	clock := newFrameClock(film.FrameRate(ioc.GetProvided[script.Script](ctx).Moviefilm.FramesPerSecond))
	ctx, fail := context.WithCancelCause(ioc.WithOverride(ctx, ioc.As[film.PlayClock](clock)))
	defer fail(nil)
	var maxLength *time.Duration
	if picture == nil && scenePlay.To != nil && scenePlay.From == *scenePlay.To && scenePlay.ToOffset != nil {
		limit := max(*scenePlay.ToOffset-scenePlay.FromOffset, 0)
		maxLength = &limit
	}
	var played film.Played
	var camera *_Camera
	var playErr error
	for moment, err := range stage.Perform(ctx, scenePlay) {
		switch {
		case err != nil:
			playErr = err
		case moment.Kind == film.SceneSet:
			camera, playErr = stage.startFilming(clock, picture, scenePlay.Scene.Transition, fast, maxLength, fail)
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
	defer func() {
		if stage.areClocksHeld() {
			_ = stage.letPageClocksLive()
		}
	}()
	length, filmErr := camera.stopFilming()
	played.Length = length
	played.Closing = camera.lastShot
	var heldErr error
	if filmErr == nil && playErr == nil && whileHeld != nil {
		heldErr = whileHeld()
	}
	releaseErr := stage.letPageClocksLive()
	return played, fault.Coalesce(filmErr, playErr, heldErr, releaseErr)
}

func (stage *Stage) Perform(ctx context.Context, scenePlay film.ScenePlay) iter.Seq2[film.Moment, error] {
	return func(yield func(film.Moment, error) bool) {
		tell := func(moment film.Moment) error {
			if !yield(moment, nil) {
				return errAudienceLeft
			}
			return nil
		}
		performance := &_Performance{hands: stage.handsFor(ctx), scenePlay: scenePlay, tell: tell}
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
	scenePlay := performance.scenePlay
	var remainingBranches []_RemainingBranch
	if !scenePlay.FromLive {
		if err := performance.setScene(); err != nil {
			return err
		}
		if err := performance.hurryThrough(scenePlay.StepsBefore(scenePlay.From)); err != nil {
			return err
		}
		if scenePlay.From.Stretch > 0 || scenePlay.From.Step > 0 {
			if err := performance.hands.stage.finishStageAnimations(); err != nil {
				return err
			}
		}
		if scenePlay.FromOffset > 0 {
			if scenePlay.From.Stretch < len(scenePlay.Stretches) {
				stretch := scenePlay.Stretches[scenePlay.From.Stretch]
				if scenePlay.From.Step < len(stretch.Steps) {
					var err error
					remainingBranches, err = performance.seekCurrentStep(stretch.Steps[scenePlay.From.Step], scenePlay.FromOffset)
					if err != nil {
						return err
					}
				} else if err := performance.hands.stage.stepMainFrameClock(scenePlay.FromOffset); err != nil {
					return err
				}
			} else if err := performance.hands.stage.stepMainFrameClock(scenePlay.FromOffset); err != nil {
				return err
			}
		}
	}
	sceneSetAt := performance.hands.clock.Now()
	if err := performance.tell(film.Moment{Kind: film.SceneSet, At: sceneSetAt}); err != nil {
		return err
	}
	endStretch := len(scenePlay.Stretches) - 1
	if scenePlay.To != nil && scenePlay.To.Stretch < len(scenePlay.Stretches) {
		endStretch = scenePlay.To.Stretch
	}
	for index := scenePlay.From.Stretch; index <= endStretch && index < len(scenePlay.Stretches); index++ {
		from := film.Position{Stretch: index}
		var fromOffset time.Duration
		var stretchRemaining []_RemainingBranch
		var startAt *time.Time
		if index == scenePlay.From.Stretch {
			from.Step = scenePlay.From.Step
			fromOffset = scenePlay.FromOffset
			stretchRemaining = remainingBranches
			startAt = &sceneSetAt
		}
		var toStep *int
		var toOffset time.Duration
		if scenePlay.To != nil && index == scenePlay.To.Stretch {
			stepLimit := scenePlay.To.Step
			toStep = &stepLimit
			if scenePlay.ToOffset != nil {
				toOffset = *scenePlay.ToOffset
			}
		}
		stopped, err := performance.playStretch(scenePlay.Stretches[index], from, fromOffset, toStep, toOffset, stretchRemaining, startAt)
		if err != nil {
			return err
		}
		if stopped {
			break
		}
	}
	if scenePlay.To == nil {
		if _, err := performance.hands.stage.call("setCaption", scenePlay.Captions.Template, ""); err != nil {
			return err
		}
	}
	return nil
}

func (performance *_Performance) setScene() error {
	stage := performance.hands.stage
	scenePlay := performance.scenePlay
	scene := scenePlay.Scene
	loaded := performance.hands.script

	stage.clearErrors()
	if _, err := stage.call("setCaption", scenePlay.Captions.Template, ""); err != nil {
		return err
	}

	previousLayers, previousBrowserLayerName := stage.snapshotLayerState()
	nextLayers := map[string]*_LayerState{}
	keepDomNames := []string{}

	sceneOverridesPointer := false
	for _, layer := range scene.Layers {
		if layer.LayerName() == script.BuiltinPointer {
			sceneOverridesPointer = true
			break
		}
	}

	hasExplicitOverlays := len(scenePlay.Overlays) > 0
	overlayList := scenePlay.Overlays
	if !hasExplicitOverlays {
		overlayList = defaultOverlaysOf(loaded)
	}
	for index, overlay := range overlayList {
		if sceneOverridesPointer && overlay.Name == script.BuiltinPointer {
			continue
		}
		zIndex := 1000 + index
		if overlay.Name == script.BuiltinPointer && overlay.Template == "" {
			zIndex = 1500
		}
		templateName := overlay.Template
		if templateName == "" && overlay.Name == script.BuiltinPointer {
			templateName = builtinPointer
		}
		existing := previousLayers[overlay.Name]
		var state *_LayerState
		if !hasExplicitOverlays && existing != nil && existing.isOverlay {
			state = cloneLayer(existing)
			state.zIndex = zIndex
			state.isOverlay = true
			if state.mounted {
				keepDomNames = append(keepDomNames, overlay.Name)
			}
		} else {
			state = &_LayerState{
				name:      overlay.Name,
				template:  templateName,
				arguments: maps.Clone(overlay.Arguments),
				state:     overlay.State,
				visible:   overlay.Visible,
				place:     overlay.Place,
				zIndex:    zIndex,
				isOverlay: true,
				at:        overlay.At,
			}
			if existing != nil && existing.isOverlay && existing.template == templateName {
				state.mounted = existing.mounted
				if existing.mounted {
					keepDomNames = append(keepDomNames, overlay.Name)
				}
			}
		}
		nextLayers[overlay.Name] = state
	}

	var browserLayer *script.Layer
	browserZ := 20
	for index := range scene.Layers {
		layer := scene.Layers[index]
		zIndex := 10 + index
		if layer.Keep != "" {
			existing := previousLayers[layer.Keep]
			if folded, ok := scenePlay.KeptLayers[layer.Keep]; ok {
				name := folded.Name
				if name == "" {
					name = layer.Keep
				}
				state := &_LayerState{
					name:      name,
					template:  folded.Template,
					arguments: maps.Clone(folded.Arguments),
					state:     folded.State,
					visible:   folded.Visible,
					place:     folded.Place,
					zIndex:    zIndex,
					at:        folded.At,
				}
				applyLayerOverrides(state, layer)
				if existing != nil && existing.mounted && existing.template == state.template {
					state.mounted = true
					keepDomNames = append(keepDomNames, layer.Keep)
				}
				nextLayers[layer.Keep] = state
				continue
			}
			if existing != nil {
				copied := cloneLayer(existing)
				copied.zIndex = zIndex
				copied.isOverlay = false
				applyLayerOverrides(copied, layer)
				nextLayers[layer.Keep] = copied
				if copied.mounted {
					keepDomNames = append(keepDomNames, layer.Keep)
				}
				continue
			}
			if layer.Keep == previousBrowserLayerName || (scene.BrowserLayer() == nil && layer.Browser == nil && layer.Template == "") {
				copyLayer := layer
				browserLayer = &copyLayer
				browserZ = zIndex
				continue
			}
			continue
		}
		if layer.Browser != nil {
			copyLayer := layer
			browserLayer = &copyLayer
			browserZ = zIndex
			continue
		}
		stateName := layer.State
		if stateName == "" {
			if states := loaded.Templates[layer.Template].States; len(states) > 0 {
				stateName = states[0]
			}
		}
		nextLayers[layer.Name] = &_LayerState{
			name:      layer.Name,
			template:  layer.Template,
			arguments: maps.Clone(layer.Arguments),
			state:     stateName,
			visible:   layer.Visible(),
			place:     layer.Place,
			zIndex:    zIndex,
		}
	}

	if _, err := stage.call("clearLayers", keepDomNames); err != nil {
		return err
	}
	stage.replaceLiveLayers(nextLayers)
	for _, name := range keepDomNames {
		if state := nextLayers[name]; state != nil && !state.visible {
			if _, err := stage.call("hideLayer", name); err != nil {
				return err
			}
		}
	}

	for _, layer := range scene.Layers {
		name := layer.LayerName()
		if browserLayer != nil && browserLayer.LayerName() == name {
			continue
		}
		state := nextLayers[name]
		if state == nil || !state.visible || isAnchoredLayer(*state) {
			continue
		}
		if err := performance.mountVisibleLayer(*state); err != nil {
			return err
		}
	}

	for _, overlay := range overlayList {
		state := nextLayers[overlay.Name]
		if state == nil || !state.isOverlay || !state.visible || isAnchoredLayer(*state) {
			continue
		}
		if err := performance.mountVisibleLayer(*state); err != nil {
			return err
		}
	}

	if browserLayer == nil {
		stage.clearBrowserState()
		if _, err := stage.call("hideApp"); err != nil {
			return err
		}
	} else {
		browserIn := stage.setBrowserState(browserLayer.LayerName(), browserLayer.Keep != "", browserLayer.In)
		frameLayer, frameSelector := "", ""
		if browserIn != "" {
			frameLayer, frameSelector, _ = script.SplitTarget(browserIn)
		}
		if _, err := stage.call("placeApp", frameLayer, frameSelector, browserZ); err != nil {
			return err
		}
		if browserLayer.Browser != nil && browserLayer.Browser.Url != "" {
			app, err := stage.requireApp()
			if err != nil {
				return err
			}
			if _, err := app.Goto(browserLayer.Browser.Url); err != nil {
				return fault.Wrapf(err, "stage: going to %s", browserLayer.Browser.Url)
			}
		}
		if browserLayer.Browser != nil {
			if err := performance.hands.AwaitReady(browserLayer.Browser.Ready); err != nil {
				return err
			}
		}
		if browserLayer.Ready != nil {
			if err := performance.hands.AwaitReady(browserLayer.Ready); err != nil {
				return err
			}
		}
	}

	for _, layer := range scene.Layers {
		name := layer.LayerName()
		if browserLayer != nil && browserLayer.LayerName() == name {
			continue
		}
		state := nextLayers[name]
		if state == nil || !state.visible || !isAnchoredLayer(*state) {
			continue
		}
		if err := performance.mountVisibleLayer(*state); err != nil {
			return err
		}
	}

	for _, overlay := range overlayList {
		state := nextLayers[overlay.Name]
		if state == nil || !state.isOverlay || !state.visible || !isAnchoredLayer(*state) {
			continue
		}
		if err := performance.mountVisibleLayer(*state); err != nil {
			return err
		}
	}

	_, err := stage.call("afterPaint")
	return fault.Coalesce(err, stage.takePageError())
}

func applyLayerOverrides(target *_LayerState, layer script.Layer) {
	if len(layer.Arguments) > 0 {
		if target.arguments == nil {
			target.arguments = map[string]any{}
		}
		maps.Copy(target.arguments, layer.Arguments)
	}
	if layer.State != "" {
		target.state = layer.State
	}
	if layer.Show != nil {
		target.visible = *layer.Show
	}
	if layer.Place != nil {
		target.place = layer.Place
	}
}

func isAnchoredLayer(state _LayerState) bool {
	return (state.place != nil && state.place.Popover != nil) || state.at != ""
}

func (performance *_Performance) mountVisibleLayer(state _LayerState) error {
	var box any
	if state.place != nil {
		placed, err := performance.hands.resolvePlace(*state.place, state.name)
		if err != nil {
			return err
		}
		box = placed
	}
	shown := map[string]any{
		"args":  nonNilMap(state.arguments),
		"state": state.state,
	}
	if state.at != "" {
		targetBox, err := performance.hands.findTargetBox(state.at, state.name)
		if err != nil {
			return err
		}
		shown["at"] = targetBox
	}
	_, err := performance.hands.stage.call("mountLayer", state.name, state.template, shown, box, state.zIndex)
	if err == nil {
		performance.hands.stage.markLayerMounted(state.name)
	}
	return err
}

func defaultOverlaysOf(loaded script.Script) []film.FoldedLayer {
	overlays, _ := film.FoldStateBefore(loaded, 0)
	return overlays
}

func (performance *_Performance) hurryThrough(stepPlays []film.StepPlay) error {
	for _, stepPlay := range stepPlays {
		stepPlay.Caption = ""
		if err := performance.runStepPlay(stepPlay, script.Hurried); err != nil {
			return err
		}
	}
	return nil
}

type _ScheduledAction struct {
	at  time.Duration
	run func() error
}

type _RemainingType struct {
	after      time.Duration
	keystrokes []script.Keystroke
	sound      *script.SoundCue
}

type _RemainingBranch struct {
	leadDelay time.Duration
	leadReady *jaml.Expression
	leadType  *_RemainingType
	steps     []script.Step
}

func (performance *_Performance) seekCurrentStep(current film.StepPlay, fromOffset time.Duration) ([]_RemainingBranch, error) {
	if current.Speaks && performance.scenePlay.Captions.Burns() {
		if _, err := performance.hands.stage.call("setCaption", performance.scenePlay.Captions.Template, current.Caption); err != nil {
			return nil, err
		}
	}
	var preActions []_ScheduledAction
	var remainingBranches []_RemainingBranch
	if len(current.Branches) > 0 {
		for _, branch := range current.Branches {
			actions, remaining := performance.splitStepsAtOffset(branch.Steps, fromOffset, true)
			preActions = append(preActions, actions...)
			if remaining != nil {
				remainingBranches = append(remainingBranches, *remaining)
			}
		}
	} else {
		actions, remaining := performance.splitStepsAtOffset([]script.Step{current.Step}, fromOffset, false)
		preActions = append(preActions, actions...)
		if remaining != nil {
			remainingBranches = append(remainingBranches, *remaining)
		}
	}
	slices.SortStableFunc(preActions, func(left _ScheduledAction, right _ScheduledAction) int {
		return cmp.Compare(left.at, right.at)
	})
	var clockAt time.Duration
	for _, action := range preActions {
		if delta := action.at - clockAt; delta > 0 {
			if err := performance.hands.stage.stepMainFrameClock(delta); err != nil {
				return nil, err
			}
			clockAt = action.at
		}
		if err := action.run(); err != nil {
			return nil, err
		}
	}
	if delta := fromOffset - clockAt; delta > 0 {
		if err := performance.hands.stage.stepMainFrameClock(delta); err != nil {
			return nil, err
		}
	}
	return remainingBranches, nil
}

func (performance *_Performance) splitStepsAtOffset(steps []script.Step, fromOffset time.Duration, inBranch bool) ([]_ScheduledAction, *_RemainingBranch) {
	var actions []_ScheduledAction
	var cursor time.Duration
	for index, step := range steps {
		switch {
		case step.Anchor != nil:
		case step.Wait != nil:
			wait := step.ResolvedWait()
			var duration time.Duration
			var ready *jaml.Expression
			if wait != nil {
				duration = time.Duration(wait.Duration)
				ready = wait.Ready
			}
			if cursor+duration <= fromOffset {
				cursor += duration
				if ready != nil {
					readyExpr := ready
					actions = append(actions, _ScheduledAction{
						at: cursor,
						run: func() error {
							return performance.hands.AwaitReady(readyExpr)
						},
					})
				}
			} else {
				return actions, &_RemainingBranch{
					leadDelay: cursor + duration - fromOffset,
					leadReady: ready,
					steps:     steps[index+1:],
				}
			}
		case step.Play != nil:
			if inBranch && step.Play.Wait {
				duration := time.Duration(performance.hands.script.Sounds[step.Play.Sound].Duration)
				if cursor+duration <= fromOffset {
					cursor += duration
				} else {
					return actions, &_RemainingBranch{
						leadDelay: cursor + duration - fromOffset,
						steps:     steps[index+1:],
					}
				}
			}
		case step.Layer != nil:
			update := *step.Layer
			over := time.Duration(update.Over)
			actions = append(actions, _ScheduledAction{
				at: cursor,
				run: func() error {
					_, err := performance.hands.applyLayerStep(update, over)
					return err
				},
			})
			if cursor+over <= fromOffset {
				cursor += over
			} else {
				if index+1 < len(steps) {
					return actions, &_RemainingBranch{
						leadDelay: cursor + over - fromOffset,
						steps:     steps[index+1:],
					}
				}
				return actions, nil
			}
		case step.Type != nil:
			typeText, ok := step.Act().(script.TypeText)
			if !ok {
				copied := step
				actions = append(actions, _ScheduledAction{
					at: cursor,
					run: func() error {
						return performance.runSingleStep(copied, script.Hurried, inBranch)
					},
				})
				continue
			}
			keyAt := cursor + typeText.After
			var before []script.Keystroke
			var after []script.Keystroke
			var afterStarts time.Duration
			for _, keystroke := range typeText.Keystrokes {
				if keyAt <= fromOffset {
					before = append(before, script.Keystroke{Character: keystroke.Character})
				} else {
					if len(after) == 0 {
						afterStarts = keyAt
					}
					after = append(after, keystroke)
				}
				keyAt += keystroke.Lasts
			}
			endAt := keyAt
			if len(before) > 0 {
				typed := before
				actions = append(actions, _ScheduledAction{
					at: min(cursor+typeText.After, fromOffset),
					run: func() error {
						return performance.hands.Type(typed)
					},
				})
			}
			if len(after) > 0 {
				return actions, &_RemainingBranch{
					leadType: &_RemainingType{
						after:      afterStarts - fromOffset,
						keystrokes: after,
						sound:      step.Type.Sound,
					},
					steps: steps[index+1:],
				}
			}
			if endAt > fromOffset {
				if index+1 < len(steps) {
					return actions, &_RemainingBranch{
						leadDelay: endAt - fromOffset,
						steps:     steps[index+1:],
					}
				}
				return actions, nil
			}
			cursor = endAt
		case step.Act() != nil:
			copied := step
			actions = append(actions, _ScheduledAction{
				at: cursor,
				run: func() error {
					return performance.runSingleStep(copied, script.Hurried, inBranch)
				},
			})
		}
	}
	return actions, nil
}

func (performance *_Performance) playStretch(stretch film.Stretch, from film.Position, fromOffset time.Duration, toStep *int, toOffset time.Duration, remainingBranches []_RemainingBranch, startAt *time.Time) (bool, error) {
	clock := performance.hands.clock
	var baseAt time.Duration
	if from.Step < len(stretch.Steps) {
		baseAt = stretch.Steps[from.Step].At + fromOffset
	} else if len(stretch.Steps) == 0 {
		baseAt = fromOffset
	} else {
		baseAt = stretch.Length + fromOffset
	}
	now := clock.Now()
	if startAt != nil {
		now = *startAt
	}
	started := now.Add(-baseAt)
	if err := performance.tell(film.Moment{Kind: film.StretchStarted, At: started, Position: from}); err != nil {
		return false, err
	}

	limit := len(stretch.Steps)
	if toStep != nil && *toStep < limit {
		limit = *toStep
	}

	var stopAt time.Duration
	hasStop := toStep != nil
	if hasStop {
		if *toStep < len(stretch.Steps) {
			stopAt = stretch.Steps[*toStep].At + toOffset
		} else if len(stretch.Steps) == 0 {
			stopAt = toOffset
		} else {
			stopAt = stretch.Length + toOffset
		}
		stopDeadline := started.Add(stopAt)
		var stretchStopped bool
		previousStop, previousStopped := performance.hands.stopAt, performance.hands.stopped
		performance.hands.stopAt = &stopDeadline
		performance.hands.stopped = &stretchStopped
		defer func() {
			performance.hands.stopAt = previousStop
			performance.hands.stopped = previousStopped
		}()
	}

	if len(remainingBranches) > 0 {
		if err := performance.runRemainingBranches(remainingBranches); err != nil {
			return false, err
		}
	}

	startStep := from.Step
	if fromOffset > 0 && from.Step < len(stretch.Steps) {
		startStep = from.Step + 1
	}

	for step := startStep; step < len(stretch.Steps); step++ {
		if performance.hands.reachedStop() {
			break
		}
		if hasStop {
			if performance.scenePlay.IncludeAtStop {
				if toOffset == 0 && step > limit {
					break
				}
				if stretch.Steps[step].At > stopAt {
					break
				}
			} else {
				if toOffset == 0 && step >= limit {
					break
				}
				if toOffset > 0 && stretch.Steps[step].At >= stopAt {
					break
				}
			}
		}
		stepPlay := stretch.Steps[step]
		due := started.Add(stepPlay.At)
		if err := clock.SleepUntil(performance.hands.ctx, due); err != nil {
			return false, err
		}
		if err := performance.tell(film.Moment{Kind: film.StepStarted, At: clock.Now(), Position: film.Position{Stretch: from.Stretch, Step: step}}); err != nil {
			return false, err
		}
		if err := performance.runStepPlay(stepPlay, script.InTime); err != nil {
			return false, err
		}
	}

	if hasStop {
		if err := clock.SleepUntil(performance.hands.ctx, started.Add(stopAt)); err != nil {
			return false, err
		}
		if err := performance.tell(film.Moment{Kind: film.StretchEnded, At: clock.Now(), Position: film.Position{Stretch: from.Stretch, Step: *toStep}}); err != nil {
			return false, err
		}
		return true, nil
	}

	if err := clock.SleepUntil(performance.hands.ctx, started.Add(stretch.Length)); err != nil {
		return false, err
	}
	linger := stretch.Linger
	if baseAt > stretch.Length {
		linger = max(stretch.Length+stretch.Linger-baseAt, 0)
	}
	if err := performance.hands.Rest(linger); err != nil {
		return false, err
	}
	if err := performance.tell(film.Moment{Kind: film.StretchEnded, At: clock.Now(), Position: film.Position{Stretch: from.Stretch, Step: len(stretch.Steps)}}); err != nil {
		return false, err
	}
	return false, nil
}

func (performance *_Performance) runStepPlay(stepPlay film.StepPlay, pace script.Pace) error {
	if stepPlay.Speaks && performance.scenePlay.Captions.Burns() && pace == script.InTime {
		if _, err := performance.hands.stage.call("setCaption", performance.scenePlay.Captions.Template, stepPlay.Caption); err != nil {
			return err
		}
	}
	if len(stepPlay.Branches) > 0 {
		return performance.runBranches(stepPlay.Branches, pace)
	}
	return performance.runSingleStep(stepPlay.Step, pace, false)
}

func (performance *_Performance) runBranches(branches []script.Branch, pace script.Pace) error {
	if len(branches) == 0 {
		return nil
	}
	runners := make([]func(child *_Performance) error, len(branches))
	for index, branch := range branches {
		currentBranch := branch
		runners[index] = func(child *_Performance) error {
			for _, step := range currentBranch.Steps {
				if child.hands.reachedStop() {
					break
				}
				if err := child.runSingleStep(step, pace, true); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return performance.runConcurrentBranches(runners)
}

func (performance *_Performance) runRemainingBranches(branches []_RemainingBranch) error {
	if len(branches) == 0 {
		return nil
	}
	runners := make([]func(child *_Performance) error, len(branches))
	for index, branch := range branches {
		currentBranch := branch
		runners[index] = func(child *_Performance) error {
			if currentBranch.leadDelay > 0 {
				if err := child.hands.Rest(currentBranch.leadDelay); err != nil {
					return err
				}
			}
			if !child.hands.reachedStop() && currentBranch.leadReady != nil {
				if err := child.hands.AwaitReady(currentBranch.leadReady); err != nil {
					return err
				}
			}
			if !child.hands.reachedStop() && currentBranch.leadType != nil {
				if currentBranch.leadType.sound != nil {
					started := child.hands.clock.Now()
					since := currentBranch.leadType.after
					for _, keystroke := range currentBranch.leadType.keystrokes {
						at := started.Add(since)
						if child.hands.stopAt != nil && at.After(*child.hands.stopAt) {
							break
						}
						sounded := film.Moment{Kind: film.ActionSounded, At: at, SoundCue: *currentBranch.leadType.sound}
						if err := child.tell(sounded); err != nil {
							return err
						}
						since += keystroke.Lasts
					}
				}
				if err := child.hands.Rest(currentBranch.leadType.after); err != nil {
					return err
				}
				if err := child.hands.Type(currentBranch.leadType.keystrokes); err != nil {
					return err
				}
			}
			for _, step := range currentBranch.steps {
				if child.hands.reachedStop() {
					break
				}
				if err := child.runSingleStep(step, script.InTime, true); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return performance.runConcurrentBranches(runners)
}

type _ActiveTracker interface {
	AdjustActive(int)
}

func (performance *_Performance) runConcurrentBranches(runners []func(child *_Performance) error) error {
	if len(runners) == 0 {
		return nil
	}
	if len(runners) == 1 {
		var branchStopped bool
		childHands := performance.hands
		childHands.stopped = &branchStopped
		childPerformance := &_Performance{hands: childHands, scenePlay: performance.scenePlay, tell: performance.tell}
		err := runners[0](childPerformance)
		if branchStopped {
			performance.hands.markStopped()
		}
		return err
	}
	tracker, tracksActive := performance.hands.clock.(_ActiveTracker)
	var remaining atomic.Int32
	if tracksActive {
		tracker.AdjustActive(len(runners) - 1)
		remaining.Store(int32(len(runners)))
	}
	ctx, cancel := context.WithCancel(performance.hands.ctx)
	defer cancel()
	moments := make(chan film.Moment, max(len(runners)*4, 16))
	childTell := func(moment film.Moment) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case moments <- moment:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var waitGroup sync.WaitGroup
	var lock sync.Mutex
	var firstErr error
	var anyStopped atomic.Bool
	for _, run := range runners {
		waitGroup.Add(1)
		go func(run func(child *_Performance) error) {
			defer waitGroup.Done()
			if tracksActive {
				defer func() {
					if remaining.Add(-1) > 0 {
						tracker.AdjustActive(-1)
					}
				}()
			}
			var branchStopped bool
			childHands := performance.hands
			childHands.ctx = ctx
			childHands.stopped = &branchStopped
			childPerformance := &_Performance{hands: childHands, scenePlay: performance.scenePlay, tell: childTell}
			if err := run(childPerformance); err != nil {
				lock.Lock()
				if firstErr == nil {
					firstErr = err
					cancel()
				}
				lock.Unlock()
			}
			if branchStopped {
				anyStopped.Store(true)
			}
		}(run)
	}
	go func() {
		waitGroup.Wait()
		close(moments)
	}()
	var tellErr error
	for moment := range moments {
		if tellErr != nil {
			continue
		}
		if err := performance.tell(moment); err != nil {
			tellErr = err
			cancel()
		}
	}
	if anyStopped.Load() {
		performance.hands.markStopped()
	}
	if tellErr != nil {
		return tellErr
	}
	return firstErr
}

func (performance *_Performance) runSingleStep(step script.Step, pace script.Pace, inBranch bool) error {
	if pace == script.InTime && performance.hands.reachedStop() {
		return nil
	}
	switch {
	case step.Anchor != nil:
		return nil
	case step.Play != nil:
		if pace == script.InTime {
			now := performance.hands.clock.Now()
			if performance.hands.stopAt != nil && now.After(*performance.hands.stopAt) {
				performance.hands.markStopped()
				return nil
			}
			sounded := film.Moment{Kind: film.ActionSounded, At: now, SoundCue: step.Play.AsSoundCue()}
			if err := performance.tell(sounded); err != nil {
				return err
			}
			if inBranch && step.Play.Wait {
				if duration := time.Duration(performance.hands.script.Sounds[step.Play.Sound].Duration); duration > 0 {
					return performance.hands.Rest(duration)
				}
			}
		}
		return nil
	case step.Act() != nil:
		act := step.Act()
		if step.Type != nil && step.Type.Sound != nil && pace == script.InTime {
			started := performance.hands.clock.Now()
			for _, since := range act.SoundsAt() {
				at := started.Add(since)
				if performance.hands.stopAt != nil && at.After(*performance.hands.stopAt) {
					break
				}
				sounded := film.Moment{Kind: film.ActionSounded, At: at, SoundCue: *step.Type.Sound}
				if err := performance.tell(sounded); err != nil {
					return err
				}
			}
		}
		return act.PerformWith(performance.hands, pace)
	}
	return nil
}
