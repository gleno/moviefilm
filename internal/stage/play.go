package stage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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
	hands           _Hands
	scenePlay       film.ScenePlay
	tell            func(film.Moment) error
	activeParallels []*_ActiveParallel
	parallel        *_ActiveParallel
}

func (stage *Stage) HurryScene(ctx context.Context, scenePlay film.ScenePlay) error {
	if scenePlay.Taped {
		stage.startRecording().timeBy(nil)
	}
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
	if !scenePlay.Taped {
		return stage.playScene(ctx, scenePlay, picture)
	}
	recording := stage.startRecording()
	recording.timeBy(nil)
	played, err := stage.playScene(ctx, scenePlay, picture)
	cassette, cassetteErr := stage.finishAppCassette(ctx, recording)
	stage.stopRecording()
	played.Tape = recording.takeCalls()
	played.Cassette = cassette
	return played, fault.Coalesce(err, cassetteErr)
}

func (stage *Stage) playScene(ctx context.Context, scenePlay film.ScenePlay, picture film.Picture) (film.Played, error) {
	if err := stage.drawCurtain(scenePlay.OpensOn, scenePlay.Scene.Transition); err != nil {
		return film.Played{}, fault.Coalesce(err, stage.dropCurtain())
	}
	played, err := stage.filmPerformance(ctx, scenePlay, picture, false)
	if err == nil {
		report, auditErr := stage.Audit()
		report.Diagnostics = append(report.Diagnostics, played.Diagnostics...)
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
	if recording := stage.recordingNow(); recording != nil {
		recording.timeBy(clock.length)
	}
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
			if recording := stage.recordingNow(); recording != nil && stage.hasBrowserLayer() {
				if err := stage.startAppCassette(recording); err != nil {
					playErr = err
					break
				}
			}
			cameraFast := fast
			if picture == nil && !stage.hasBrowserLayer() {
				cameraFast = true
			}
			camera, playErr = stage.startCamera(clock, picture, scenePlay.Scene.Transition, cameraFast, scenePlay.CaptureClosing, maxLength, fail)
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

type _TellRequest struct {
	moment film.Moment
	ack    chan struct{}
}

func (stage *Stage) Perform(ctx context.Context, scenePlay film.ScenePlay) iter.Seq2[film.Moment, error] {
	return func(yield func(film.Moment, error) bool) {
		playCtx, cancelPlay := context.WithCancel(ctx)
		tellCh := make(chan _TellRequest)
		audienceLeft := make(chan struct{})
		closeAudience := sync.OnceFunc(func() { close(audienceLeft) })
		tell := func(moment film.Moment) error {
			ack := make(chan struct{})
			select {
			case tellCh <- _TellRequest{moment: moment, ack: ack}:
			case <-audienceLeft:
				return errAudienceLeft
			}
			select {
			case <-ack:
				return nil
			case <-audienceLeft:
				return errAudienceLeft
			}
		}
		var playErr error
		go func() {
			defer close(tellCh)
			performance := &_Performance{hands: stage.handsFor(playCtx), scenePlay: scenePlay, tell: tell}
			playErr = performance.play()
		}()
		left := false
		defer func() {
			closeAudience()
			cancelPlay()
			for range tellCh {
			}
		}()
		for req := range tellCh {
			if !yield(req.moment, nil) {
				left = true
				closeAudience()
				cancelPlay()
				break
			}
			close(req.ack)
		}
		for range tellCh {
		}
		if left || errors.Is(playErr, errAudienceLeft) {
			return
		}
		if err := fault.Coalesce(playErr, stage.takePageError()); err != nil {
			yield(film.Moment{}, err)
		}
	}
}

func (performance *_Performance) play() error {
	defer performance.cancelActiveParallels()
	scenePlay := performance.scenePlay
	var remainingBranches []_RemainingBranch
	var preActivePlan *film.ParallelPlan
	var preActiveElapsed time.Duration
	if !scenePlay.FromLive {
		if err := performance.setScene(); err != nil {
			return err
		}
		var activeLaunchPos film.Position
		var activeLaunchStep *film.StepPlay
		for stretchIndex, stretch := range scenePlay.Stretches {
			if stretchIndex > scenePlay.From.Stretch {
				break
			}
			for stepIndex := range stretch.Steps {
				pos := film.Position{Stretch: stretchIndex, Step: stepIndex}
				if !pos.Before(scenePlay.From) {
					break
				}
				stepPlay := &stretch.Steps[stepIndex]
				if stepPlay.Parallel != nil && scenePlay.From.Before(stepPlay.Parallel.JoinAt) {
					activeLaunchPos = pos
					activeLaunchStep = stepPlay
				}
			}
		}
		skipParallelId := 0
		if activeLaunchStep != nil {
			skipParallelId = activeLaunchStep.Parallel.Id
		}
		if err := performance.hurryThroughSkipping(scenePlay.StepsBefore(scenePlay.From), skipParallelId); err != nil {
			return err
		}
		if scenePlay.From.Stretch > 0 || scenePlay.From.Step > 0 {
			if err := performance.hands.stage.finishStageAnimations(); err != nil {
				return err
			}
		}
		if activeLaunchStep != nil {
			elapsed := scenePlay.PlannedTimeAt(scenePlay.From) + scenePlay.FromOffset - scenePlay.PlannedTimeAt(activeLaunchPos)
			if elapsed < 0 {
				elapsed = 0
			}
			var err error
			remainingBranches, err = performance.seekBranches(activeLaunchStep.Branches, elapsed)
			if err != nil {
				return err
			}
			preActivePlan = activeLaunchStep.Parallel
			preActiveElapsed = elapsed
		}
		if scenePlay.FromOffset > 0 {
			if scenePlay.From.Stretch < len(scenePlay.Stretches) {
				stretch := scenePlay.Stretches[scenePlay.From.Stretch]
				if scenePlay.From.Step < len(stretch.Steps) {
					current := stretch.Steps[scenePlay.From.Step]
					if activeLaunchStep == nil {
						var err error
						remainingBranches, err = performance.seekCurrentStep(current, scenePlay.FromOffset)
						if err != nil {
							return err
						}
						if current.Parallel != nil {
							preActivePlan = current.Parallel
							preActiveElapsed = scenePlay.FromOffset
						}
					} else if current.Speaks && scenePlay.Captions.Burns() {
						if _, err := performance.hands.stage.call("setCaption", scenePlay.Captions.Template, current.Caption); err != nil {
							return err
						}
					}
				} else if activeLaunchStep == nil {
					if err := performance.hands.stage.stepMainFrameClock(scenePlay.FromOffset); err != nil {
						return err
					}
				}
			} else if activeLaunchStep == nil {
				if err := performance.hands.stage.stepMainFrameClock(scenePlay.FromOffset); err != nil {
					return err
				}
			}
		}
	}
	sceneSetAt := performance.hands.clock.Now()
	if err := performance.tell(film.Moment{Kind: film.SceneSet, At: sceneSetAt}); err != nil {
		return err
	}
	if preActivePlan != nil && len(remainingBranches) > 0 {
		performance.launchRemainingParallel(*preActivePlan, remainingBranches, sceneSetAt.Add(-preActiveElapsed))
		remainingBranches = nil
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
	return performance.hurryThroughSkipping(stepPlays, 0)
}

func (performance *_Performance) hurryThroughSkipping(stepPlays []film.StepPlay, skipParallelId int) error {
	for _, stepPlay := range stepPlays {
		stepPlay.Caption = ""
		if stepPlay.Parallel != nil && skipParallelId != 0 && stepPlay.Parallel.Id == skipParallelId {
			if err := performance.runSingleStep(stepPlay.Step, script.Hurried, false); err != nil {
				return err
			}
			continue
		}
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

func (performance *_Performance) seekBranches(branches []script.Branch, fromOffset time.Duration) ([]_RemainingBranch, error) {
	var preActions []_ScheduledAction
	var remainingBranches []_RemainingBranch
	for _, branch := range branches {
		actions, remaining := performance.splitStepsAtOffset(branch.Steps, fromOffset, true)
		preActions = append(preActions, actions...)
		if remaining != nil {
			remainingBranches = append(remainingBranches, *remaining)
		}
	}
	if err := performance.runPreActions(preActions, fromOffset); err != nil {
		return nil, err
	}
	return remainingBranches, nil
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
		if current.Parallel != nil && (current.Step.Act() != nil || current.Step.Play != nil) {
			actions, _ := performance.splitStepsAtOffset([]script.Step{current.Step}, fromOffset, false)
			preActions = append(preActions, actions...)
		}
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
	if err := performance.runPreActions(preActions, fromOffset); err != nil {
		return nil, err
	}
	return remainingBranches, nil
}

func (performance *_Performance) runPreActions(preActions []_ScheduledAction, fromOffset time.Duration) error {
	slices.SortStableFunc(preActions, func(left _ScheduledAction, right _ScheduledAction) int {
		return cmp.Compare(left.at, right.at)
	})
	var clockAt time.Duration
	for _, action := range preActions {
		if delta := action.at - clockAt; delta > 0 {
			if err := performance.hands.stage.stepMainFrameClock(delta); err != nil {
				return err
			}
			clockAt = action.at
		}
		if err := action.run(); err != nil {
			return err
		}
	}
	if delta := fromOffset - clockAt; delta > 0 {
		if err := performance.hands.stage.stepMainFrameClock(delta); err != nil {
			return err
		}
	}
	return nil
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
	performance.signalStretchCues(from.Stretch, started)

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
		if err := performance.joinParallelsAt(film.Position{Stretch: from.Stretch, Step: step}); err != nil {
			return false, err
		}
		if err := performance.tell(film.Moment{Kind: film.StepStarted, At: clock.Now(), Position: film.Position{Stretch: from.Stretch, Step: step}}); err != nil {
			return false, err
		}
		if stepPlay.Parallel != nil {
			if err := performance.runParallelLaunch(stepPlay, due); err != nil {
				return false, err
			}
		} else if err := performance.runStepPlay(stepPlay, script.InTime); err != nil {
			return false, err
		}
	}

	if hasStop {
		if err := clock.SleepUntil(performance.hands.ctx, started.Add(stopAt)); err != nil {
			return false, err
		}
		if err := performance.finishParallelsAtStop(); err != nil {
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
	if err := performance.joinParallelsEndingAtStretch(from.Stretch); err != nil {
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
	if stepPlay.Parallel != nil {
		if err := performance.runSingleStep(stepPlay.Step, pace, false); err != nil {
			return err
		}
		return performance.runBranches(stepPlay.Branches, pace)
	}
	if len(stepPlay.Branches) > 0 {
		return performance.runBranches(stepPlay.Branches, pace)
	}
	return performance.runSingleStep(stepPlay.Step, pace, false)
}

type _CueLatch struct {
	ready chan struct{}
	once  sync.Once
	at    time.Time
}

type _ActiveParallel struct {
	plan          film.ParallelPlan
	parallelStart time.Time
	hasStop       bool
	ctx           context.Context
	cancel        context.CancelFunc
	done          chan struct{}

	lock        sync.Mutex
	running     int
	mainWaiting bool
	firstErr    error
	anyStopped  bool
	cues        map[string]*_CueLatch
	tracker     _ActiveTracker
}

func (active *_ActiveParallel) parkWaiter() {
	if active.tracker != nil {
		active.tracker.AdjustActive(-1)
	}
}

func (active *_ActiveParallel) unparkWaiter() {
	if active.tracker != nil {
		active.tracker.AdjustActive(1)
	}
}

func (active *_ActiveParallel) signalStretch(stretchIndex int, started time.Time) {
	for name, timing := range active.plan.Cues {
		if !timing.Static && timing.Stretch == stretchIndex {
			if latch := active.cues[name]; latch != nil {
				latch.once.Do(func() {
					latch.at = started.Add(timing.InStretch)
					close(latch.ready)
				})
			}
		}
	}
}

func (active *_ActiveParallel) join() (bool, error) {
	active.lock.Lock()
	if active.running > 0 {
		active.mainWaiting = true
		if active.tracker != nil {
			active.tracker.AdjustActive(-1)
		}
	}
	active.lock.Unlock()
	<-active.done
	active.lock.Lock()
	defer active.lock.Unlock()
	return active.anyStopped, active.firstErr
}

func (active *_ActiveParallel) cancelAndJoin() {
	active.cancel()
	_, _ = active.join()
}

func (performance *_Performance) startActiveParallel(plan film.ParallelPlan, parallelStart time.Time, runners []func(child *_Performance) error) {
	if len(runners) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(performance.hands.ctx)
	cues := make(map[string]*_CueLatch, len(plan.Cues))
	for name, timing := range plan.Cues {
		latch := &_CueLatch{ready: make(chan struct{})}
		if timing.Static {
			latch.at = parallelStart.Add(timing.At)
			close(latch.ready)
		}
		cues[name] = latch
	}
	tracker, _ := performance.hands.clock.(_ActiveTracker)
	active := &_ActiveParallel{
		plan:          plan,
		parallelStart: parallelStart,
		hasStop:       performance.hands.stopAt != nil,
		ctx:           ctx,
		cancel:        cancel,
		done:          make(chan struct{}),
		running:       len(runners),
		cues:          cues,
		tracker:       tracker,
	}
	if tracker != nil {
		tracker.AdjustActive(len(runners))
	}
	baseHands := performance.hands
	baseScenePlay := performance.scenePlay
	baseTell := performance.tell
	var waitGroup sync.WaitGroup
	for _, run := range runners {
		waitGroup.Add(1)
		go func(run func(child *_Performance) error) {
			defer waitGroup.Done()
			var branchStopped bool
			childHands := baseHands
			childHands.ctx = ctx
			childHands.stopped = &branchStopped
			childPerformance := &_Performance{
				hands:     childHands,
				scenePlay: baseScenePlay,
				tell:      baseTell,
				parallel:  active,
			}
			err := run(childPerformance)
			active.lock.Lock()
			if err != nil && active.firstErr == nil {
				active.firstErr = err
				cancel()
			}
			if branchStopped {
				active.anyStopped = true
			}
			active.running--
			shouldRelease := active.running > 0 || !active.mainWaiting
			if shouldRelease && active.tracker != nil {
				active.tracker.AdjustActive(-1)
			}
			active.lock.Unlock()
		}(run)
	}
	go func() {
		waitGroup.Wait()
		cancel()
		close(active.done)
	}()
	performance.activeParallels = append(performance.activeParallels, active)
}

func (performance *_Performance) runParallelLaunch(stepPlay film.StepPlay, parallelStart time.Time) error {
	if stepPlay.Speaks && performance.scenePlay.Captions.Burns() {
		if _, err := performance.hands.stage.call("setCaption", performance.scenePlay.Captions.Template, stepPlay.Caption); err != nil {
			return err
		}
	}
	runners := make([]func(child *_Performance) error, len(stepPlay.Branches))
	for index, branch := range stepPlay.Branches {
		currentBranch := branch
		runners[index] = func(child *_Performance) error {
			for _, step := range currentBranch.Steps {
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
	performance.startActiveParallel(*stepPlay.Parallel, parallelStart, runners)
	if stepPlay.Step.Act() != nil || stepPlay.Step.Play != nil {
		return performance.runSingleStep(stepPlay.Step, script.InTime, false)
	}
	return nil
}

func (performance *_Performance) launchRemainingParallel(plan film.ParallelPlan, branches []_RemainingBranch, parallelStart time.Time) {
	runners := make([]func(child *_Performance) error, len(branches))
	for index, branch := range branches {
		currentBranch := branch
		runners[index] = func(child *_Performance) error {
			return child.runSingleRemainingBranch(currentBranch)
		}
	}
	performance.startActiveParallel(plan, parallelStart, runners)
}

func (performance *_Performance) signalStretchCues(stretchIndex int, started time.Time) {
	for _, active := range performance.activeParallels {
		active.signalStretch(stretchIndex, started)
	}
}

func (performance *_Performance) joinParallelsAt(position film.Position) error {
	var remaining []*_ActiveParallel
	var firstErr error
	for _, active := range performance.activeParallels {
		if !position.Before(active.plan.JoinAt) {
			stopped, err := active.join()
			if stopped {
				performance.hands.markStopped()
			}
			if err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		remaining = append(remaining, active)
	}
	performance.activeParallels = remaining
	return firstErr
}

func (performance *_Performance) joinParallelsEndingAtStretch(stretchIndex int) error {
	var remaining []*_ActiveParallel
	var firstErr error
	for _, active := range performance.activeParallels {
		if active.plan.JoinAt.Stretch <= stretchIndex {
			stopped, err := active.join()
			if stopped {
				performance.hands.markStopped()
			}
			if err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		remaining = append(remaining, active)
	}
	performance.activeParallels = remaining
	return firstErr
}

func (performance *_Performance) finishParallelsAtStop() error {
	var firstErr error
	for _, active := range performance.activeParallels {
		if active.hasStop {
			stopped, err := active.join()
			if stopped {
				performance.hands.markStopped()
			}
			if err != nil && firstErr == nil {
				firstErr = err
			}
		} else {
			active.cancelAndJoin()
		}
	}
	performance.activeParallels = nil
	return firstErr
}

func (performance *_Performance) cancelActiveParallels() {
	for _, active := range performance.activeParallels {
		active.cancelAndJoin()
	}
	performance.activeParallels = nil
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

func (performance *_Performance) runSingleRemainingBranch(currentBranch _RemainingBranch) error {
	if currentBranch.leadDelay > 0 {
		if err := performance.hands.Rest(currentBranch.leadDelay); err != nil {
			return err
		}
	}
	if !performance.hands.reachedStop() && currentBranch.leadReady != nil {
		if err := performance.hands.AwaitReady(currentBranch.leadReady); err != nil {
			return err
		}
	}
	if !performance.hands.reachedStop() && currentBranch.leadType != nil {
		if currentBranch.leadType.sound != nil {
			started := performance.hands.clock.Now()
			since := currentBranch.leadType.after
			for _, keystroke := range currentBranch.leadType.keystrokes {
				at := started.Add(since)
				if performance.hands.stopAt != nil && at.After(*performance.hands.stopAt) {
					break
				}
				sounded := film.Moment{Kind: film.ActionSounded, At: at, SoundCue: *currentBranch.leadType.sound}
				if err := performance.tell(sounded); err != nil {
					return err
				}
				since += keystroke.Lasts
			}
		}
		if err := performance.hands.Rest(currentBranch.leadType.after); err != nil {
			return err
		}
		if err := performance.hands.Type(currentBranch.leadType.keystrokes); err != nil {
			return err
		}
	}
	for _, step := range currentBranch.steps {
		if performance.hands.reachedStop() {
			break
		}
		if err := performance.runSingleStep(step, script.InTime, true); err != nil {
			return err
		}
	}
	return nil
}

func (performance *_Performance) runRemainingBranches(branches []_RemainingBranch) error {
	if len(branches) == 0 {
		return nil
	}
	runners := make([]func(child *_Performance) error, len(branches))
	for index, branch := range branches {
		currentBranch := branch
		runners[index] = func(child *_Performance) error {
			return child.runSingleRemainingBranch(currentBranch)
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

func (performance *_Performance) waitForCueLatch(latch *_CueLatch) (time.Time, bool, error) {
	select {
	case <-latch.ready:
		return latch.at, true, nil
	default:
	}
	if performance.parallel != nil {
		performance.parallel.parkWaiter()
		defer performance.parallel.unparkWaiter()
	}
	if performance.hands.stopAt == nil {
		select {
		case <-latch.ready:
			return latch.at, true, nil
		case <-performance.hands.ctx.Done():
			return time.Time{}, false, performance.hands.ctx.Err()
		}
	}
	stopCtx, cancelStop := context.WithCancel(performance.hands.ctx)
	defer cancelStop()
	stopReached := make(chan struct{})
	go func() {
		defer close(stopReached)
		_ = performance.hands.clock.SleepUntil(stopCtx, *performance.hands.stopAt)
	}()
	select {
	case <-latch.ready:
		return latch.at, true, nil
	case <-stopReached:
		performance.hands.markStopped()
		return time.Time{}, false, nil
	case <-performance.hands.ctx.Done():
		return time.Time{}, false, performance.hands.ctx.Err()
	}
}

func (performance *_Performance) runSingleStep(step script.Step, pace script.Pace, inBranch bool) error {
	if pace == script.InTime && performance.hands.reachedStop() {
		return nil
	}
	switch {
	case step.Anchor != nil:
		return nil
	case step.Wait != nil && step.ResolvedWait() != nil && step.ResolvedWait().Cue != "":
		wait := step.ResolvedWait()
		if pace == script.Hurried {
			if wait.Ready != nil {
				return performance.hands.AwaitReady(wait.Ready)
			}
			return nil
		}
		if performance.parallel != nil {
			if latch := performance.parallel.cues[wait.Cue]; latch != nil {
				deadline, ok, err := performance.waitForCueLatch(latch)
				if err != nil || !ok {
					return err
				}
				now := performance.hands.clock.Now()
				if now.After(deadline) {
					if !wait.BoundCue() {
						overrun := film.Moment{
							Kind: film.DiagnosticNoted,
							At:   now,
							Diagnostic: film.Diagnostic{
								Severity: "warning",
								Code:     "cue-overrun",
								Detail:   fmt.Sprintf("wait for cue %q arrived %s after cue", wait.Cue, now.Sub(deadline)),
							},
						}
						if err := performance.tell(overrun); err != nil {
							return err
						}
					}
				} else if deadline.After(now) {
					if err := performance.hands.Rest(deadline.Sub(now)); err != nil {
						return err
					}
				}
				if !performance.hands.reachedStop() && wait.Ready != nil {
					return performance.hands.AwaitReady(wait.Ready)
				}
				return nil
			}
		}
		return step.Act().PerformWith(performance.hands, pace)
	case step.Layer != nil && step.Layer.Until != "":
		update := *step.Layer
		if pace == script.Hurried {
			return performance.hands.UpdateLayer(update, 0)
		}
		var remaining time.Duration
		if performance.parallel != nil {
			if latch := performance.parallel.cues[update.Until]; latch != nil {
				deadline, ok, err := performance.waitForCueLatch(latch)
				if err != nil || !ok {
					return err
				}
				now := performance.hands.clock.Now()
				remaining = deadline.Sub(now)
				if remaining < 0 {
					overrun := film.Moment{
						Kind: film.DiagnosticNoted,
						At:   now,
						Diagnostic: film.Diagnostic{
							Severity: "warning",
							Code:     "cue-overrun",
							Layer:    update.Name,
							Detail:   fmt.Sprintf("layer %q until cue %q arrived %s after cue", update.Name, update.Until, now.Sub(deadline)),
						},
					}
					if err := performance.tell(overrun); err != nil {
						return err
					}
					remaining = 0
				}
			}
		}
		return performance.hands.UpdateLayer(update, remaining)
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
