package stage

import (
	"context"
	"errors"
	"iter"
	"maps"
	"sync"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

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
	clock := newFrameClock(film.FrameRate(ioc.GetProvided[script.Script](ctx).Moviefilm.FramesPerSecond))
	ctx, fail := context.WithCancelCause(ioc.WithOverride(ctx, ioc.As[film.PlayClock](clock)))
	defer fail(nil)
	var played film.Played
	var camera *_Camera
	var playErr error
	for moment, err := range stage.Perform(ctx, scenePlay) {
		switch {
		case err != nil:
			playErr = err
		case moment.Kind == film.SceneSet:
			camera, playErr = stage.startFilming(clock, picture, scenePlay.Scene.Transition, fast, fail)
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
					current := stretch.Steps[scenePlay.From.Step]
					if current.Speaks && scenePlay.Captions.Burns() {
						if _, err := performance.hands.stage.call("setCaption", scenePlay.Captions.Template, current.Caption); err != nil {
							return err
						}
					}
					if err := performance.runStepPlay(current, script.Hurried); err != nil {
						return err
					}
				}
			}
			if err := performance.hands.stage.stepMainFrameClock(scenePlay.FromOffset); err != nil {
				return err
			}
		}
	}
	if err := performance.tell(film.Moment{Kind: film.SceneSet, At: performance.hands.clock.Now()}); err != nil {
		return err
	}
	endStretch := len(scenePlay.Stretches) - 1
	if scenePlay.To != nil && scenePlay.To.Stretch < len(scenePlay.Stretches) {
		endStretch = scenePlay.To.Stretch
	}
	for index := scenePlay.From.Stretch; index <= endStretch && index < len(scenePlay.Stretches); index++ {
		from := film.Position{Stretch: index}
		var fromOffset time.Duration
		if index == scenePlay.From.Stretch {
			from.Step = scenePlay.From.Step
			fromOffset = scenePlay.FromOffset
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
		stopped, err := performance.playStretch(scenePlay.Stretches[index], from, fromOffset, toStep, toOffset)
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

	stage.clearConsoleErrors()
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

	for _, state := range nextLayers {
		if !state.isOverlay || !state.visible {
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

func (performance *_Performance) playStretch(stretch film.Stretch, from film.Position, fromOffset time.Duration, toStep *int, toOffset time.Duration) (bool, error) {
	clock := performance.hands.clock
	var baseAt time.Duration
	if from.Step < len(stretch.Steps) {
		baseAt = stretch.Steps[from.Step].At + fromOffset
	}
	started := clock.Now().Add(-baseAt)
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
		} else {
			stopAt = stretch.Length + toOffset
		}
		stopDeadline := started.Add(stopAt)
		previousStop := performance.hands.stopAt
		performance.hands.stopAt = &stopDeadline
		defer func() { performance.hands.stopAt = previousStop }()
	}

	startStep := from.Step
	if fromOffset > 0 && from.Step < len(stretch.Steps) {
		startStep = from.Step + 1
	}

	for step := startStep; step < len(stretch.Steps); step++ {
		if hasStop {
			if performance.scenePlay.IncludeAtStop {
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
	if err := performance.hands.Rest(stretch.Linger); err != nil {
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
	if len(branches) == 1 {
		var branchStopped bool
		childHands := performance.hands
		childHands.stopped = &branchStopped
		childPerformance := &_Performance{hands: childHands, scenePlay: performance.scenePlay, tell: performance.tell}
		for _, step := range branches[0].Steps {
			if childHands.reachedStop() {
				break
			}
			if err := childPerformance.runSingleStep(step, pace, true); err != nil {
				return err
			}
		}
		return nil
	}
	ctx, cancel := context.WithCancel(performance.hands.ctx)
	defer cancel()
	moments := make(chan film.Moment, max(len(branches)*4, 16))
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
	for _, branch := range branches {
		waitGroup.Add(1)
		go func(branch script.Branch) {
			defer waitGroup.Done()
			var branchStopped bool
			childHands := performance.hands
			childHands.ctx = ctx
			childHands.stopped = &branchStopped
			childPerformance := &_Performance{hands: childHands, scenePlay: performance.scenePlay, tell: childTell}
			for _, step := range branch.Steps {
				if childHands.reachedStop() {
					break
				}
				if err := childPerformance.runSingleStep(step, pace, true); err != nil {
					lock.Lock()
					if firstErr == nil {
						firstErr = err
						cancel()
					}
					lock.Unlock()
					return
				}
			}
		}(branch)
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
	if tellErr != nil {
		return tellErr
	}
	return firstErr
}

func (performance *_Performance) runSingleStep(step script.Step, pace script.Pace, inBranch bool) error {
	switch {
	case step.Anchor != nil:
		return nil
	case step.Play != nil:
		if pace == script.InTime {
			sounded := film.Moment{Kind: film.ActionSounded, At: performance.hands.clock.Now(), SoundCue: step.Play.AsSoundCue()}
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
				sounded := film.Moment{Kind: film.ActionSounded, At: started.Add(since), SoundCue: *step.Type.Sound}
				if err := performance.tell(sounded); err != nil {
					return err
				}
			}
		}
		return act.PerformWith(performance.hands, pace)
	}
	return nil
}
