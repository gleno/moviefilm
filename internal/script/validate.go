package script

import (
	"context"
	"maps"
	"math"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/jaml"
	"go.yaml.in/yaml/v3"
)

var identifierPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

func IsReservedIdentifier(name string) bool {
	return name == "start" || name == "end" || name == "here"
}

type _Check struct {
	ctx     context.Context
	script  *Script
	sandbox *jaml.Sandbox
}

type _SceneLayer struct {
	name       string
	template   string
	isBrowser  bool
	isPointer  bool
	visible    bool
	arguments  map[string]any
	hasOverlay bool
	in         string
	place      *Place
	at         string
}

type _SceneCheck struct {
	hasBrowser      bool
	layers          map[string]_SceneLayer
	layerCandidates map[string][]_SceneLayer
	hiddenArgs      map[string]map[string]any
	revealed        map[string]bool
	seenMarks       map[string]string
}

func (script *Script) validate(ctx context.Context, sandbox *jaml.Sandbox, written *yaml.Node) error {
	var problems []string
	root := _Place{problems: &problems}
	check := _Check{ctx: ctx, script: script, sandbox: sandbox}

	reportUnknownKeys(root, _Written{node: written, shape: reflect.TypeFor[Script]()})
	check.setup(root.key("setup"), findMappingValue(written, "setup"))
	check.voices(root.key("voices"))
	check.sounds(root.key("sounds"))
	check.templates(root.key("templates"))
	check.moviefilm(root.key("moviefilm"), findMappingValue(written, "moviefilm"))

	if len(problems) == 0 {
		return nil
	}
	return fault.Errorf("script: %d problems\n  %s", len(problems), strings.Join(problems, "\n  "))
}

func (check _Check) setup(place _Place, setupNode *yaml.Node) {
	for index, command := range check.script.Setup {
		place := place.index(index)
		place.requireText("cmd", command.CommandLine)
		if command.Ready != nil {
			if !command.Serve {
				place.report("ready is for a command with serve")
			} else {
				check.ready(place.key("ready"), command.Ready, findMappingValue(findSequenceItem(setupNode, index), "ready"))
			}
		}
	}
}

func (check _Check) ready(place _Place, expression *jaml.Expression, written *yaml.Node) {
	written = derefNode(written)
	if written != nil {
		if written.Kind != yaml.ScalarNode || written.Tag != "!!str" {
			place.report("ready must be a non-empty text or a function")
			return
		}
		if code, isWholeCode := extractJamlCode(written.Value); isWholeCode {
			if isFunctionLiteral(check.ctx, check.sandbox, code) {
				check.script.readyForms.markFunction(expression)
				return
			}
		}
	}
	answer, err := jaml.Resolve[any](withConfig(check.ctx, check.script.config), expression)
	if err != nil {
		if written == nil && isThrownFromFunction(check.ctx, err) {
			check.script.readyForms.markFunction(expression)
			return
		}
		place.report("%v", err)
		return
	}
	text, isString := answer.(string)
	if !isString {
		place.report("ready must be a non-empty text or a function")
		return
	}
	if text == "" {
		place.report("ready text is empty")
	}
}

const loudestVoice = 4.0

func (check _Check) voices(place _Place) {
	var defaults []string
	for _, name := range slices.Sorted(maps.Keys(check.script.Voices)) {
		voice := check.script.Voices[name]
		place := place.key(name)
		place.requireText("provider", voice.Provider)
		place.requireText("model", voice.Model)
		place.requireText("id", voice.Id)
		if voice.Volume != nil && (math.IsNaN(*voice.Volume) || math.IsInf(*voice.Volume, 0) || *voice.Volume <= 0 || *voice.Volume > loudestVoice) {
			place.key("volume").report("is not above 0 and at most %v", loudestVoice)
		}
		if voice.Default {
			defaults = append(defaults, name)
		}
	}
	if len(defaults) > 1 {
		place.report("%s are both the default", strings.Join(defaults, " and "))
	}
}

func (check _Check) hasDefaultVoice() bool {
	for _, voice := range check.script.Voices {
		if voice.Default {
			return true
		}
	}
	return false
}

const (
	shortestSound = 500 * time.Millisecond
	longestSound  = 30 * time.Second
)

func (check _Check) sounds(place _Place) {
	for _, name := range slices.Sorted(maps.Keys(check.script.Sounds)) {
		sound := check.script.Sounds[name]
		place := place.key(name)
		if !wholeSoundName.MatchString(name) {
			place.report("a name is letters, digits, - and _")
		}
		place.requireText("description", sound.Description)
		if length := time.Duration(sound.Duration); length < shortestSound || length > longestSound {
			place.key("duration").report("is not between %s and %s", shortestSound, longestSound)
		}
	}
}

func (check _Check) sound(place _Place, name string) {
	if _, isDeclared := check.script.Sounds[name]; !isDeclared {
		place.report("no sound named %q", name)
	}
}

func (check _Check) soundMarks(place _Place, say string) []CueMark {
	said, err := ReadSay(say)
	if err != nil {
		place.report("%v", err)
	}
	var cues []CueMark
	for _, part := range said.Parts {
		for _, soundMark := range part.SoundMarks {
			check.sound(place, soundMark.Sound)
		}
		cues = append(cues, part.CueMarks...)
	}
	return cues
}

func (check _Check) templates(place _Place) {
	for _, name := range slices.Sorted(maps.Keys(check.script.Templates)) {
		template := check.script.Templates[name]
		place := place.key(name)
		place.requireText("jsx", template.Jsx)
		if _, err := os.Stat(template.Jsx); template.Jsx != "" && err != nil {
			place.key("jsx").report("no file at %s", template.Jsx)
		}
	}
}

func (check _Check) overlayTemplate(name string) string {
	for _, overlay := range check.script.Moviefilm.Overlays {
		if overlay.Name == name {
			return overlay.Template
		}
	}
	return ""
}

func (check _Check) moviefilm(place _Place, moviefilmNode *yaml.Node) {
	moviefilm := &check.script.Moviefilm
	place.requirePositive("fps", moviefilm.FramesPerSecond)
	check.size(place.key("size"), moviefilm.Size)
	checkPicture(place, *moviefilm)
	if moviefilm.Captions.Template != "" {
		check.templateNamed(place.key("captions").key("template"), moviefilm.Captions.Template)
	}
	overlays := check.overlays(place.key("overlays"), moviefilm.Overlays)
	check.audioMap(place.key("audio"), moviefilm.Audio, false)
	if len(moviefilm.Scenes) == 0 {
		place.report("scenes are missing")
		return
	}
	scenesNode := findMappingValue(moviefilmNode, "scenes")
	seenMarks := map[string]string{}
	var previousLayers map[string]_SceneLayer
	for index := range moviefilm.Scenes {
		scene := &moviefilm.Scenes[index]
		scenePlace := place.key("scenes").index(index)
		previousLayers = check.scene(scenePlace, scene, findSequenceItem(scenesNode, index), overlays, previousLayers, seenMarks)
	}
}

func (check _Check) overlays(place _Place, overlays []Layer) map[string]_SceneLayer {
	declared := map[string]_SceneLayer{
		BuiltinPointer: {name: BuiltinPointer, isPointer: true, visible: false, hasOverlay: true},
	}
	seen := map[string]bool{}
	for index, overlay := range overlays {
		itemPlace := place.index(index)
		if overlay.Keep != "" {
			itemPlace.key("keep").report("an overlay does not use keep")
		}
		if overlay.Browser != nil {
			itemPlace.key("browser").report("an overlay is a template, not a browser")
		}
		if overlay.In != nil {
			itemPlace.key("in").report("in is for a browser layer")
		}
		if overlay.Ready != nil {
			itemPlace.key("ready").report("ready is for a browser layer")
		}
		itemPlace.requireText("name", overlay.Name)
		if overlay.Name != "" {
			if overlay.Name == BuiltinCaption {
				itemPlace.key("name").report("%q is a reserved layer name", overlay.Name)
			}
			if seen[overlay.Name] {
				itemPlace.key("name").report("duplicate overlay %q", overlay.Name)
			}
			seen[overlay.Name] = true
		}
		itemPlace.requireText("template", overlay.Template)
		if template, ok := check.templateNamed(itemPlace.key("template"), overlay.Template); ok {
			check.givenArguments(itemPlace.key("args"), template, overlay.Arguments)
			if overlay.Visible() {
				check.requiredArguments(itemPlace.key("args"), template, overlay.Arguments)
			}
			if overlay.State != "" && !slices.Contains(template.States, overlay.State) {
				itemPlace.key("state").report("the template declares no state %q", overlay.State)
			}
		}
		if overlay.Place != nil {
			check.place(itemPlace.key("place"), *overlay.Place, nil)
		}
		if overlay.Name != "" {
			declared[overlay.Name] = _SceneLayer{
				name:       overlay.Name,
				template:   overlay.Template,
				isPointer:  overlay.Name == BuiltinPointer,
				visible:    overlay.Visible(),
				arguments:  maps.Clone(overlay.Arguments),
				hasOverlay: true,
				place:      overlay.Place,
			}
		}
	}
	return declared
}

func (check _Check) audioMap(place _Place, tracks map[string]AudioSetting, allowSceneOptions bool) {
	for _, name := range slices.Sorted(maps.Keys(tracks)) {
		setting := tracks[name]
		trackPlace := place.key(name)
		if setting.Muted {
			if !allowSceneOptions {
				trackPlace.report("film audio cannot be false")
			}
			continue
		}
		if setting.Track == nil {
			trackPlace.report("track is empty")
			continue
		}
		track := *setting.Track
		check.sound(trackPlace.key("sound"), track.Sound)
		if loudness := track.Loudness(); math.IsNaN(loudness) || math.IsInf(loudness, 0) || loudness <= 0 || loudness > 1 {
			trackPlace.key("volume").report("is not above 0 and at most 1")
		}
		if track.End != "" {
			if !allowSceneOptions {
				trackPlace.key("end").report("end is only for scene audio")
			} else if track.End != EndExit {
				trackPlace.key("end").report("%q is not exit", track.End)
			} else if sound, ok := check.script.Sounds[track.Sound]; ok && track.Loops(sound) {
				trackPlace.key("end").report("an exit cue cannot loop")
			}
		}
	}
}

func (check _Check) identifier(place _Place, name string, seenMarks map[string]string) {
	if !identifierPattern.MatchString(name) {
		place.report("%q must start with a letter and use only letters, digits, - and _", name)
		return
	}
	if IsReservedIdentifier(name) {
		place.report("%q is a reserved name", name)
		return
	}
	if _, _, hasOffset := splitAnchorOffset(name); hasOffset {
		place.report("%q cannot end with a duration offset such as -2s or -500ms", name)
		return
	}
	if previous, exists := seenMarks[name]; exists {
		place.report("duplicate identifier %q (already used at %s)", name, previous)
		return
	}
	seenMarks[name] = place.path
}

func (check _Check) scene(place _Place, scene *Scene, sceneNode *yaml.Node, overlays map[string]_SceneLayer, previousLayers map[string]_SceneLayer, seenMarks map[string]string) map[string]_SceneLayer {
	if scene.Id != "" {
		check.identifier(place.key("id"), scene.Id, seenMarks)
	}
	if scene.Transition != nil {
		check.transition(place.key("transition"), *scene.Transition)
	}
	check.audioMap(place.key("audio"), scene.Audio, true)

	layersNode := findMappingValue(sceneNode, "layers")
	sceneLayers := map[string]_SceneLayer{}
	resolvedLayers := make([]_SceneLayer, len(scene.Layers))
	hasResolved := make([]bool, len(scene.Layers))
	seenInScene := map[string]bool{}
	browserCount := 0

	for index, layer := range scene.Layers {
		layerPlace := place.key("layers").index(index)
		resolved, ok := check.layerDeclaration(layerPlace, layer, findSequenceItem(layersNode, index), overlays, previousLayers, seenInScene)
		if !ok {
			continue
		}
		if resolved.isBrowser {
			browserCount++
		}
		resolvedLayers[index] = resolved
		hasResolved[index] = true
		sceneLayers[resolved.name] = resolved
	}
	if browserCount > 1 {
		place.key("layers").report("a scene declares at most one browser layer")
	}

	allLayers := maps.Clone(overlays)
	maps.Copy(allLayers, sceneLayers)
	hiddenArgs := map[string]map[string]any{}
	for name, layer := range allLayers {
		if !layer.isBrowser && !layer.visible && layer.template != "" {
			hiddenArgs[name] = maps.Clone(layer.arguments)
		}
	}

	for index, layer := range scene.Layers {
		layerPlace := place.key("layers").index(index)
		effectiveIn := ""
		if layer.In != nil {
			effectiveIn = *layer.In
		} else if hasResolved[index] && resolvedLayers[index].isBrowser {
			effectiveIn = resolvedLayers[index].in
		}
		if effectiveIn != "" {
			targetLayer, _, ok := SplitTarget(effectiveIn)
			if !ok {
				layerPlace.key("in").report("%q is not \"<layer> <selector>\"", effectiveIn)
			} else if target, exists := sceneLayers[targetLayer]; !exists || target.isBrowser {
				layerPlace.key("in").report("no template layer named %q in this scene", targetLayer)
			} else if !target.visible {
				layerPlace.key("in").report("target layer %q must be visible", targetLayer)
			}
		}
		if layer.Place != nil {
			check.place(layerPlace.key("place"), *layer.Place, allLayers)
		} else if hasResolved[index] && resolvedLayers[index].place != nil && resolvedLayers[index].place.Popover != nil {
			if targetLayer, _, ok := SplitTarget(resolvedLayers[index].place.Popover.Of); ok {
				if _, exists := allLayers[targetLayer]; !exists {
					layerPlace.key("place").key("popover").key("of").report("no layer named %q in this scene", targetLayer)
				}
			}
		}
		if hasResolved[index] && resolvedLayers[index].visible && resolvedLayers[index].at != "" {
			if targetLayer, _, ok := SplitTarget(resolvedLayers[index].at); ok {
				if _, exists := allLayers[targetLayer]; !exists {
					layerPlace.key("at").report("no layer named %q in this scene", targetLayer)
				}
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(overlays)) {
		if _, shadowed := sceneLayers[name]; shadowed {
			continue
		}
		overlay := overlays[name]
		if !overlay.visible {
			continue
		}
		if overlay.place != nil && overlay.place.Popover != nil {
			if targetLayer, _, ok := SplitTarget(overlay.place.Popover.Of); ok {
				if _, exists := allLayers[targetLayer]; !exists {
					place.key("overlays").key(name).key("place").key("popover").key("of").report("no layer named %q in this scene", targetLayer)
				}
			}
		}
		if overlay.at != "" {
			if targetLayer, _, ok := SplitTarget(overlay.at); ok {
				if _, exists := allLayers[targetLayer]; !exists {
					place.key("overlays").key(name).key("at").report("no layer named %q in this scene", targetLayer)
				}
			}
		}
	}

	sceneState := &_SceneCheck{
		hasBrowser: browserCount > 0,
		layers:     allLayers,
		hiddenArgs: hiddenArgs,
		revealed:   map[string]bool{},
		seenMarks:  seenMarks,
	}

	stepsNode := findMappingValue(sceneNode, "steps")
	for index := range scene.Steps {
		check.step(place.key("steps").index(index), sceneState, &scene.Steps[index], findSequenceItem(stepsNode, index), false)
	}
	for name, updated := range sceneState.layers {
		if _, inScene := sceneLayers[name]; inScene {
			sceneLayers[name] = updated
		} else if _, inOverlays := overlays[name]; inOverlays {
			overlays[name] = updated
		}
	}
	return sceneLayers
}

func (check _Check) layerDeclaration(place _Place, layer Layer, layerNode *yaml.Node, overlays map[string]_SceneLayer, previousLayers map[string]_SceneLayer, seenInScene map[string]bool) (_SceneLayer, bool) {
	if layer.Keep != "" {
		if layer.Name != "" || layer.Template != "" || layer.Browser != nil {
			place.report("a kept layer does not declare name, template or browser")
		}
		if seenInScene[layer.Keep] {
			place.key("keep").report("duplicate layer %q in this scene", layer.Keep)
		}
		seenInScene[layer.Keep] = true
		prior, exists := previousLayers[layer.Keep]
		if !exists {
			place.key("keep").report("no layer named %q in the previous scene", layer.Keep)
			return _SceneLayer{}, false
		}
		resolved := prior
		resolved.arguments = maps.Clone(prior.arguments)
		if prior.isBrowser {
			if len(layer.Arguments) > 0 || layer.State != "" || layer.Show != nil || layer.Place != nil {
				place.report("a kept browser layer does not carry args, state, show or place")
			}
			if layer.In != nil {
				resolved.in = *layer.In
			}
			if layer.Ready != nil {
				check.ready(place.key("ready"), layer.Ready, findMappingValue(layerNode, "ready"))
			}
			return resolved, true
		}
		if layer.In != nil || layer.Ready != nil {
			place.report("a kept template layer does not carry in or ready")
		}
		if layer.Show != nil {
			resolved.visible = *layer.Show
		}
		if layer.Place != nil {
			resolved.place = layer.Place
		}
		if template, ok := check.script.Templates[prior.template]; ok {
			check.givenArguments(place.key("args"), template, layer.Arguments)
			merged := maps.Clone(prior.arguments)
			if merged == nil {
				merged = map[string]any{}
			}
			maps.Copy(merged, layer.Arguments)
			resolved.arguments = merged
			if resolved.visible && !prior.visible {
				check.requiredArguments(place.key("args"), template, merged)
			}
			if layer.State != "" && !slices.Contains(template.States, layer.State) {
				place.key("state").report("the template declares no state %q", layer.State)
			}
		}
		return resolved, true
	}

	place.requireText("name", layer.Name)
	if layer.Name != "" {
		if layer.Name == BuiltinCaption {
			place.key("name").report("%q is a reserved layer name", layer.Name)
		} else if overlay, collides := overlays[layer.Name]; collides && !overlay.isPointer {
			place.key("name").report("layer %q collides with a film-wide overlay", layer.Name)
		}
		if seenInScene[layer.Name] {
			place.key("name").report("duplicate layer %q in this scene", layer.Name)
		}
		seenInScene[layer.Name] = true
	}
	place.requireExactlyOne(map[string]bool{
		"template": layer.Template != "",
		"browser":  layer.Browser != nil,
	})
	if layer.Browser != nil {
		place.key("browser").requireText("url", layer.Browser.Url)
		if layer.Browser.Ready != nil {
			check.ready(place.key("browser").key("ready"), layer.Browser.Ready, findMappingValue(findMappingValue(layerNode, "browser"), "ready"))
		}
		if len(layer.Arguments) > 0 || layer.State != "" || layer.Show != nil || layer.Place != nil || layer.Ready != nil {
			place.report("a new browser layer puts ready inside browser and carries no args, state, show or place")
		}
		effectiveIn := ""
		if layer.In != nil {
			effectiveIn = *layer.In
		}
		return _SceneLayer{name: layer.Name, isBrowser: true, visible: true, in: effectiveIn}, layer.Name != ""
	}
	if layer.In != nil || layer.Ready != nil {
		place.report("a template layer does not carry in or ready")
	}
	if layer.Template != "" {
		if template, ok := check.templateNamed(place.key("template"), layer.Template); ok {
			check.givenArguments(place.key("args"), template, layer.Arguments)
			if layer.Visible() {
				check.requiredArguments(place.key("args"), template, layer.Arguments)
			}
			if layer.State != "" && !slices.Contains(template.States, layer.State) {
				place.key("state").report("the template declares no state %q", layer.State)
			}
		}
	}
	return _SceneLayer{
		name:      layer.Name,
		template:  layer.Template,
		isPointer: layer.Name == BuiltinPointer,
		visible:   layer.Visible(),
		arguments: maps.Clone(layer.Arguments),
		place:     layer.Place,
	}, layer.Name != ""
}

func (check _Check) transition(place _Place, transition Transition) {
	place.requireExactlyOne(map[string]bool{
		"kind":     transition.Kind != "",
		"template": transition.Template != "",
	})
	if transition.Kind != "" {
		if !slices.Contains([]TransitionKind{TransitionCut, TransitionDissolve, TransitionWipe, TransitionSlide}, transition.Kind) {
			place.key("kind").report("%q is not cut, dissolve, wipe or slide", transition.Kind)
		}
		if transition.Kind != TransitionCut && transition.Duration <= 0 {
			place.key("duration").report("duration is missing")
		}
		if transition.Direction != "" {
			if transition.Kind != TransitionWipe && transition.Kind != TransitionSlide {
				place.key("direction").report("direction is only for wipe or slide")
			} else if !slices.Contains([]Direction{DirectionLeft, DirectionRight, DirectionUp, DirectionDown}, transition.Direction) {
				place.key("direction").report("%q is not left, right, up or down", transition.Direction)
			}
		}
		if len(transition.Arguments) > 0 {
			place.key("args").report("args are only for a template transition")
		}
	}
	if transition.Template != "" {
		if transition.Duration <= 0 {
			place.key("duration").report("duration is missing")
		}
		if transition.Direction != "" {
			place.key("direction").report("direction is only for wipe or slide")
		}
		if template, ok := check.templateNamed(place.key("template"), transition.Template); ok {
			check.givenArguments(place.key("args"), template, transition.Arguments)
			check.requiredArguments(place.key("args"), template, transition.Arguments)
		}
	}
}

func (check _Check) place(place _Place, placement Place, layers map[string]_SceneLayer) {
	check.size(place.key("size"), placement.Size)
	hasCorner := placement.Of != "" || placement.X != nil || placement.Y != nil
	place.requireExactlyOne(map[string]bool{
		"popover": placement.Popover != nil,
		"of":      hasCorner,
	})
	if placement.Popover != nil {
		popoverPlace := place.key("popover")
		targetLayer, _, ok := SplitTarget(placement.Popover.Of)
		if !ok {
			popoverPlace.key("of").report("%q is not \"<layer> <selector>\"", placement.Popover.Of)
		} else if layers != nil {
			if _, exists := layers[targetLayer]; !exists {
				popoverPlace.key("of").report("no layer named %q in this scene", targetLayer)
			}
		}
		if !slices.Contains([]Side{Above, Below, Left, Right}, placement.Popover.Side) {
			popoverPlace.key("side").report("%q is not above, below, left or right", placement.Popover.Side)
		}
	}
	if hasCorner && !slices.Contains([]Corner{TopLeft, TopRight, BottomLeft, BottomRight, Center}, placement.Of) {
		place.key("of").report("%q is not top left, top right, bottom left, bottom right or center", placement.Of)
	}
}

type _CueLocation struct {
	name  string
	place _Place
}

type _BranchUsage struct {
	speaks   bool
	browser  bool
	layers   map[string]bool
	says     []*SayStep
	cueDecls []_CueLocation
	cueRefs  []_CueLocation
}

func (check _Check) step(place _Place, scene *_SceneCheck, step *Step, stepNode *yaml.Node, insideParallel bool) _BranchUsage {
	declared := map[string]bool{
		"anchor":   step.Anchor != nil,
		"layer":    step.Layer != nil,
		"play":     step.Play != nil,
		"say":      step.Say != nil,
		"wait":     step.Wait != nil,
		"click":    step.Click != nil,
		"type":     step.Type != nil,
		"key":      step.Key != nil,
		"scroll":   step.Scroll != nil,
		"open":     step.Open != nil,
		"parallel": step.Parallel != nil,
	}
	place.requireExactlyOne(declared)
	var usage _BranchUsage

	switch {
	case step.Anchor != nil:
		if insideParallel {
			place.key("anchor").report("an anchor cannot be inside parallel")
		} else {
			check.identifier(place.key("anchor"), *step.Anchor, scene.seenMarks)
		}

	case step.Layer != nil:
		usage.layers = map[string]bool{}
		check.layerUpdate(place.key("layer"), scene, step, findMappingValue(stepNode, "layer"), insideParallel)
		if step.Layer.Name != "" {
			usage.layers[step.Layer.Name] = true
		}
		if step.Layer.Until != "" {
			usage.cueRefs = append(usage.cueRefs, _CueLocation{name: step.Layer.Until, place: place.key("layer").key("until")})
		}

	case step.Play != nil:
		playPlace := place.key("play")
		check.sound(playPlace.key("sound"), step.Play.Sound)
		if loudness := step.Play.Loudness(); math.IsNaN(loudness) || math.IsInf(loudness, 0) || loudness <= 0 || loudness > 1 {
			playPlace.key("volume").report("is not above 0 and at most 1")
		}

	case step.Say != nil:
		usage.speaks = true
		usage.says = append(usage.says, step.Say)
		sayPlace := place.key("say")
		sayPlace.requireText("text", step.Say.Text)
		check.voice(sayPlace, step.Say.Text, step.Say.Voice)
		for _, cue := range check.soundMarks(sayPlace, step.Say.Text) {
			if !insideParallel {
				sayPlace.report("cue marker %q can only be used inside parallel", "<@"+cue.Name+">")
			} else {
				usage.cueDecls = append(usage.cueDecls, _CueLocation{name: cue.Name, place: sayPlace})
			}
		}

	case step.Wait != nil:
		wait, err := check.script.resolveWait(check.ctx, step.Wait)
		if err != nil {
			place.key("wait").report("%v", err)
			return usage
		}
		waitNode := findMappingValue(stepNode, "wait")
		cueNode := findMappingValue(waitNode, "cue")
		if wait.Duration == 0 && wait.Cue == "" && wait.Ready == nil {
			place.key("wait").report("wait needs a duration, cue or ready")
		}
		if cueNode != nil && wait.Cue == "" {
			place.key("wait").key("cue").report("is missing")
		}
		if wait.Cue != "" {
			cuePlace := place.key("wait").key("cue")
			if !identifierPattern.MatchString(wait.Cue) {
				cuePlace.report("%q must start with a letter and use only letters, digits, - and _", wait.Cue)
			}
			if wait.Duration > 0 || findMappingValue(waitNode, "duration") != nil {
				place.key("wait").report("wait cannot set both cue and duration")
			}
			if !insideParallel {
				cuePlace.report("wait cue can only be used inside parallel")
			}
			usage.cueRefs = append(usage.cueRefs, _CueLocation{name: wait.Cue, place: cuePlace})
		}
		if wait.Ready != nil {
			usage.browser = true
			if !scene.hasBrowser {
				place.key("wait").report("ready needs a browser layer in this scene")
			}
			check.ready(place.key("wait").key("ready"), wait.Ready, findMappingValue(waitNode, "ready"))
		}
		step.resolvedWait = &wait
		step.act = wait

	case step.Click != nil:
		usage.browser = true
		if !scene.hasBrowser {
			place.key("click").report("click needs a browser layer in this scene")
		}
		place.requireText("click", *step.Click)
		step.act = ClickOn{Selector: *step.Click}

	case step.Type != nil:
		usage.browser = true
		if !scene.hasBrowser {
			place.key("type").report("type needs a browser layer in this scene")
		}
		typePlace := place.key("type")
		typePlace.requireText("text", step.Type.Text)
		if step.Type.Sound != nil {
			check.sound(typePlace.key("sound"), step.Type.Sound.Sound)
			if step.Type.Sound.Waits {
				typePlace.key("sound").report("type does not wait for its sound")
			}
		}
		if step.Type.Aloud && !insideParallel {
			typePlace.key("aloud").report("type aloud must run inside parallel alongside a say")
		}
		step.act = TypeByHand(step.Type.Text)

	case step.Key != nil:
		usage.browser = true
		if !scene.hasBrowser {
			place.key("key").report("key needs a browser layer in this scene")
		}
		place.requireText("key", *step.Key)
		step.act = PressKey{Key: *step.Key}

	case step.Scroll != nil:
		usage.browser = true
		if !scene.hasBrowser {
			place.key("scroll").report("scroll needs a browser layer in this scene")
		}
		place.requireText("scroll", *step.Scroll)
		step.act = ScrollTo{Selector: *step.Scroll}

	case step.Open != nil:
		usage.browser = true
		if !scene.hasBrowser {
			place.key("open").report("open needs a browser layer in this scene")
		}
		openStep, err := check.script.resolveOpen(check.ctx, step.Open)
		if err != nil {
			place.key("open").report("%v", err)
			return usage
		}
		place.key("open").requireText("url", openStep.Url)
		if openStep.Ready != nil {
			check.ready(place.key("open").key("ready"), openStep.Ready, findMappingValue(findMappingValue(stepNode, "open"), "ready"))
		}
		step.resolvedOpen = &openStep
		step.act = OpenPage{Url: openStep.Url, Ready: openStep.Ready}

	case step.Parallel != nil:
		if insideParallel {
			place.key("parallel").report("parallel cannot be nested inside parallel")
		} else {
			usage = check.parallel(place.key("parallel"), scene, step.Parallel, findMappingValue(stepNode, "parallel"))
		}
	}
	return usage
}

func checkLayerTiming(place _Place, update LayerUpdate, layerNode *yaml.Node, insideParallel bool) {
	untilNode := findMappingValue(layerNode, "until")
	if untilNode != nil && update.Until == "" {
		place.key("until").report("is missing")
		return
	}
	if update.Until == "" {
		return
	}
	untilPlace := place.key("until")
	if !identifierPattern.MatchString(update.Until) {
		untilPlace.report("%q must start with a letter and use only letters, digits, - and _", update.Until)
	}
	if update.Over > 0 || findMappingValue(layerNode, "over") != nil {
		place.report("layer cannot set both over and until")
	}
	if !insideParallel {
		untilPlace.report("layer until can only be used inside parallel")
	}
}

func (check _Check) layerUpdate(place _Place, scene *_SceneCheck, step *Step, layerNode *yaml.Node, insideParallel bool) {
	checkLayerTiming(place, *step.Layer, layerNode, insideParallel)
	if scene.layerCandidates != nil {
		check.liveLayerUpdate(place, scene, step)
		return
	}
	update := *step.Layer
	place.requireText("name", update.Name)
	if update.Name == "" {
		return
	}
	target, exists := scene.layers[update.Name]
	if !exists {
		place.key("name").report("no layer named %q", update.Name)
		return
	}
	if target.isBrowser {
		place.key("name").report("layer step cannot update browser layer %q", update.Name)
		return
	}
	if update.At != "" {
		atLayer, _, ok := SplitTarget(update.At)
		if !ok {
			place.key("at").report("%q is not \"<layer> <selector>\"", update.At)
		} else if _, ok := scene.layers[atLayer]; !ok {
			place.key("at").report("no layer named %q in this scene", atLayer)
		}
		target.at = update.At
	}
	if target.template != "" {
		if template, ok := check.script.Templates[target.template]; ok {
			check.givenArguments(place.key("args"), template, update.Arguments)
			if update.State != "" && !slices.Contains(template.States, update.State) {
				place.key("state").report("the template declares no state %q", update.State)
			}
			merged := maps.Clone(target.arguments)
			if !target.visible && !scene.revealed[update.Name] {
				if hidden, hasHidden := scene.hiddenArgs[update.Name]; hasHidden {
					merged = maps.Clone(hidden)
				}
			}
			if merged == nil && len(update.Arguments) > 0 {
				merged = map[string]any{}
			}
			maps.Copy(merged, update.Arguments)
			target.arguments = merged
			if !target.visible && !scene.revealed[update.Name] {
				scene.hiddenArgs[update.Name] = maps.Clone(merged)
				if update.Show != nil && *update.Show {
					check.requiredArguments(place.key("args"), template, merged)
					scene.revealed[update.Name] = true
				}
			}
		}
	} else {
		check.givenArguments(place.key("args"), Template{}, update.Arguments)
		if update.State != "" {
			place.key("state").report("the template declares no state %q", update.State)
		}
	}
	if update.Show != nil {
		target.visible = *update.Show
		if *update.Show {
			scene.revealed[update.Name] = true
		}
	}
	if target.visible {
		if update.At == "" && target.at != "" {
			if atLayer, _, ok := SplitTarget(target.at); ok {
				if _, ok := scene.layers[atLayer]; !ok {
					place.key("at").report("no layer named %q in this scene", atLayer)
				}
			}
		}
		if target.hasOverlay && target.place != nil && target.place.Popover != nil {
			if popoverLayer, _, ok := SplitTarget(target.place.Popover.Of); ok {
				if _, ok := scene.layers[popoverLayer]; !ok {
					place.key("place").key("popover").key("of").report("no layer named %q in this scene", popoverLayer)
				}
			}
		}
	}
	scene.layers[update.Name] = target
	step.act = UpdateLayerAct{Update: update}
}

func (check _Check) liveLayerUpdate(place _Place, scene *_SceneCheck, step *Step) {
	update := *step.Layer
	place.requireText("name", update.Name)
	if update.Name == "" {
		return
	}
	candidates := scene.layerCandidates[update.Name]
	if len(candidates) == 0 {
		place.key("name").report("no layer named %q", update.Name)
		return
	}
	var templateCandidates []_SceneLayer
	for _, candidate := range candidates {
		if !candidate.isBrowser {
			templateCandidates = append(templateCandidates, candidate)
		}
	}
	if len(templateCandidates) == 0 {
		place.key("name").report("layer step cannot update browser layer %q", update.Name)
		return
	}
	if update.At != "" {
		atLayer, _, ok := SplitTarget(update.At)
		if !ok {
			place.key("at").report("%q is not \"<layer> <selector>\"", update.At)
		} else if len(scene.layerCandidates[atLayer]) == 0 {
			place.key("at").report("no layer named %q in this scene", atLayer)
		}
	}
	var allProblems []string
	accepted := false
	for _, candidate := range templateCandidates {
		var candidateProblems []string
		candidatePlace := _Place{path: place.path, problems: &candidateProblems}
		if candidate.template == "" {
			check.givenArguments(candidatePlace.key("args"), Template{}, update.Arguments)
			if update.State != "" {
				candidatePlace.key("state").report("the template declares no state %q", update.State)
			}
		} else if template, ok := check.script.Templates[candidate.template]; ok {
			check.givenArguments(candidatePlace.key("args"), template, update.Arguments)
			if update.State != "" && !slices.Contains(template.States, update.State) {
				candidatePlace.key("state").report("the template declares no state %q", update.State)
			}
		}
		if len(candidateProblems) == 0 {
			accepted = true
			break
		}
		for _, problem := range candidateProblems {
			if !slices.Contains(allProblems, problem) {
				allProblems = append(allProblems, problem)
			}
		}
	}
	if !accepted {
		*place.problems = append(*place.problems, allProblems...)
	}
	step.act = UpdateLayerAct{Update: update}
}

func (check _Check) parallel(place _Place, scene *_SceneCheck, branches []Branch, parallelNode *yaml.Node) _BranchUsage {
	if len(branches) == 0 {
		place.report("parallel needs at least one branch")
		return _BranchUsage{}
	}
	combined := _BranchUsage{layers: map[string]bool{}}
	branchUsages := make([]_BranchUsage, len(branches))
	speakingBranches := 0
	browserBranches := 0
	layerOwners := map[string]int{}

	for index := range branches {
		branch := &branches[index]
		branchPlace := place.index(index)
		branchNode := findSequenceItem(parallelNode, index)
		stepsNode := findMappingValue(branchNode, "steps")
		hasSingleVerb := branch.Step.hasAnyVerb()
		switch {
		case len(branch.Steps) > 0 && hasSingleVerb:
			branchPlace.report("a parallel branch declares either steps or a single step, not both")
			continue
		case len(branch.Steps) == 0 && !hasSingleVerb:
			branchPlace.report("branch has no steps")
			continue
		case len(branch.Steps) == 0:
			branch.Steps = []Step{branch.Step}
			branch.Step = Step{}
		}
		branchUsage := _BranchUsage{layers: map[string]bool{}}
		for stepIndex := range branch.Steps {
			stepNode := branchNode
			if stepsNode != nil {
				stepNode = findSequenceItem(stepsNode, stepIndex)
			}
			stepUsage := check.step(branchPlace.index(stepIndex), scene, &branch.Steps[stepIndex], stepNode, true)
			branchUsage.speaks = branchUsage.speaks || stepUsage.speaks
			branchUsage.browser = branchUsage.browser || stepUsage.browser
			branchUsage.says = append(branchUsage.says, stepUsage.says...)
			branchUsage.cueDecls = append(branchUsage.cueDecls, stepUsage.cueDecls...)
			branchUsage.cueRefs = append(branchUsage.cueRefs, stepUsage.cueRefs...)
			for layerName := range stepUsage.layers {
				branchUsage.layers[layerName] = true
			}
		}
		branchUsages[index] = branchUsage
		if branchUsage.speaks {
			speakingBranches++
			combined.speaks = true
			combined.says = append(combined.says, branchUsage.says...)
		}
		if branchUsage.browser {
			browserBranches++
			combined.browser = true
		}
		for layerName := range branchUsage.layers {
			if prev, exists := layerOwners[layerName]; exists {
				branchPlace.report("layer %q is also updated by branch %d", layerName, prev)
			} else {
				layerOwners[layerName] = index
			}
			combined.layers[layerName] = true
		}
	}

	if speakingBranches > 1 {
		place.report("at most one branch in parallel may speak")
	}
	if browserBranches > 1 {
		place.report("at most one branch in parallel may drive the browser")
	}

	declaredCues := map[string]string{}
	for _, branchUsage := range branchUsages {
		for _, decl := range branchUsage.cueDecls {
			if previous, exists := declaredCues[decl.name]; exists {
				decl.place.report("duplicate cue %q in this parallel block (already declared at %s)", decl.name, previous)
			} else {
				declaredCues[decl.name] = decl.place.path
			}
		}
	}
	for _, branchUsage := range branchUsages {
		if branchUsage.speaks {
			for _, ref := range branchUsage.cueRefs {
				ref.place.report("cue %q cannot be referenced inside the speaking branch", ref.name)
			}
			continue
		}
		for _, ref := range branchUsage.cueRefs {
			if !identifierPattern.MatchString(ref.name) {
				continue
			}
			if _, exists := declaredCues[ref.name]; !exists {
				ref.place.report("no cue named %q in this parallel block", ref.name)
			}
		}
	}

	for index, branch := range branches {
		var siblingSays []*SayStep
		for otherIndex, otherUsage := range branchUsages {
			if otherIndex != index {
				siblingSays = append(siblingSays, otherUsage.says...)
			}
		}
		checkAloudInParallel(place.index(index), branch, siblingSays)
	}
	return combined
}

func checkAloudInParallel(branchPlace _Place, branch Branch, siblingSays []*SayStep) {
	seenDuration := false
	for index, step := range branch.Steps {
		if step.Type != nil && step.Type.Aloud {
			aloudPlace := branchPlace.index(index).key("type").key("aloud")
			if seenDuration {
				aloudPlace.report("type aloud must be the first duration-bearing step of its branch")
			}
			if len(siblingSays) != 1 {
				aloudPlace.report("type aloud needs a single sibling say in parallel")
			} else if said, err := ReadSay(siblingSays[0].Text); err == nil && (len(said.Parts) == 0 || len(LettersSaid(said.Parts[0].Text)) == 0) {
				aloudPlace.report("the sibling say has no words for the typing to follow")
			}
		}
		if isDurationBearing(step) {
			seenDuration = true
		}
	}
}

func isDurationBearing(step Step) bool {
	if step.Anchor != nil {
		return false
	}
	if step.Play != nil {
		return step.Play.Wait
	}
	if step.Layer != nil {
		return step.Layer.Over > 0 || step.Layer.Until != ""
	}
	return true
}

func (check _Check) size(place _Place, size Size) {
	place.requirePositive("width", size.Width)
	place.requirePositive("height", size.Height)
}

func checkPicture(place _Place, moviefilm Moviefilm) {
	density := moviefilm.PixelDensity()
	if math.IsNaN(density) || math.IsInf(density, 0) || density <= 0 {
		place.key("density").report("is not above 0")
		return
	}
	if moviefilm.Size.Width <= 0 || moviefilm.Size.Height <= 0 {
		return
	}
	width, height := moviefilm.pictureSides()
	if !isWholeAndEven(width) || !isWholeAndEven(height) {
		place.report("the picture is %sx%s pixels (its size at its density), and each side must be a whole, even number", writtenPixels(width), writtenPixels(height))
	}
}

const pixelSlack = 1e-6

func isWholeAndEven(pixels float64) bool {
	if math.IsNaN(pixels) || math.IsInf(pixels, 0) {
		return false
	}
	whole := math.Round(pixels)
	if whole < 2 || whole > float64(math.MaxInt/2) {
		return false
	}
	return math.Abs(pixels-whole) < pixelSlack && int(whole)%2 == 0
}

func writtenPixels(pixels float64) string {
	return strconv.FormatFloat(math.Round(pixels*100)/100, 'f', -1, 64)
}

func (check _Check) templateNamed(place _Place, name string) (Template, bool) {
	template, isDeclared := check.script.Templates[name]
	if !isDeclared {
		place.report("no template named %q", name)
	}
	return template, isDeclared
}

func (check _Check) givenArguments(place _Place, template Template, arguments map[string]any) {
	for _, name := range slices.Sorted(maps.Keys(arguments)) {
		argumentType, isDeclared := template.Arguments[name]
		switch {
		case !isDeclared:
			place.key(name).report("the template declares no such argument")
		case !argumentType.accepts(arguments[name]):
			place.key(name).report("is not a %s", argumentType.Kind)
		}
	}
}

func (check _Check) requiredArguments(place _Place, template Template, arguments map[string]any) {
	for _, name := range slices.Sorted(maps.Keys(template.Arguments)) {
		if _, isGiven := arguments[name]; !isGiven && !template.Arguments[name].Optional {
			place.report("%s is missing", name)
		}
	}
}

func (check _Check) voice(place _Place, say string, voice string) {
	switch {
	case voice != "":
		if _, isDeclared := check.script.Voices[voice]; !isDeclared {
			place.key("voice").report("no voice named %q", voice)
		}
	case say != "" && !check.hasDefaultVoice():
		place.report("names no voice and there is no default voice")
	}
}
