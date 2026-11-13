package script

import (
	"context"
	"maps"
	"math"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/jaml"
	"go.yaml.in/yaml/v3"
)

type _Check struct {
	ctx    context.Context
	script Script
}

func (script Script) validate(ctx context.Context, written *yaml.Node) error {
	var problems []string
	root := _Place{problems: &problems}
	check := _Check{ctx: ctx, script: script}

	reportUnknownKeys(root, _Written{node: written, shape: reflect.TypeFor[Script]()})
	check.setup(root.key("setup"))
	check.voices(root.key("voices"))
	check.sounds(root.key("sounds"))
	check.templates(root.key("templates"))
	check.moviefilm(root.key("moviefilm"))

	if len(problems) == 0 {
		return nil
	}
	return fault.Errorf("script: %d problems\n  %s", len(problems), strings.Join(problems, "\n  "))
}

func (check _Check) setup(place _Place) {
	for index, command := range check.script.Setup {
		place := place.index(index)
		place.requireText("cmd", command.CommandLine)
		if command.Ready != nil && !command.Serve {
			place.report("ready is for a command with serve")
		}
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
		if voice.Volume != nil && (*voice.Volume <= 0 || *voice.Volume > loudestVoice) {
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

func (check _Check) soundMarks(place _Place, say string) {
	said, err := ReadSay(say)
	if err != nil {
		place.report("%v", err)
	}
	for _, part := range said.Parts {
		for _, soundMark := range part.SoundMarks {
			check.sound(place, soundMark.Sound)
		}
	}
}

func (check _Check) actionSound(place _Place, soundCue *SoundCue) {
	if soundCue == nil {
		return
	}
	check.sound(place, soundCue.Sound)
	if soundCue.Waits {
		place.report("an action does not wait for its sound")
	}
}

func (check _Check) background(place _Place, background *Background) {
	if background == nil {
		return
	}
	check.sound(place.key("sound"), background.Sound)
	if loudness := background.Loudness(); loudness <= 0 || loudness > 1 {
		place.key("volume").report("is not above 0 and at most 1")
	}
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

func (check _Check) moviefilm(place _Place) {
	moviefilm := check.script.Moviefilm
	place.requireText("output", moviefilm.Output)
	place.requirePositive("fps", moviefilm.FramesPerSecond)
	check.size(place.key("size"), moviefilm.Size)
	check.picture(place, moviefilm)
	if len(moviefilm.Screens) == 0 {
		place.report("screens are missing")
	}
	browserCameBefore := false
	for index, screen := range moviefilm.Screens {
		place := place.key("screens").index(index)
		place.requireExactlyOne(map[string]bool{"template": screen.Template != nil, "browser": screen.Browser != nil})
		if screen.Template != nil {
			check.templateWithSteps(place.key("template"), screen.Template.TemplateWithSteps)
			check.background(place.key("template").key("background"), screen.Template.Background)
		}
		if screen.Browser != nil {
			if screen.Browser.Start == "" && !browserCameBefore {
				place.key("browser").report("start is missing, and no browser screen came before")
			}
			check.browser(place.key("browser"), screen.Browser)
			browserCameBefore = true
		}
	}
}

func (check _Check) size(place _Place, size Size) {
	place.requirePositive("width", size.Width)
	place.requirePositive("height", size.Height)
}

func (check _Check) picture(place _Place, moviefilm Moviefilm) {
	if moviefilm.PixelDensity() <= 0 {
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
	whole := math.Round(pixels)
	return math.Abs(pixels-whole) < pixelSlack && int(whole)%2 == 0
}

func writtenPixels(pixels float64) string {
	return strconv.FormatFloat(math.Round(pixels*100)/100, 'f', -1, 64)
}

func (check _Check) templateWithSteps(place _Place, used TemplateWithSteps) {
	template, isDeclared := check.template(place, used.Name)
	if len(used.Steps) == 0 {
		place.report("steps are missing")
	}
	if isDeclared {
		check.givenArguments(place.key("args"), template, used.Arguments)
		check.requiredArguments(place.key("args"), template, used.Arguments)
	}
	for index, step := range used.Steps {
		place := place.key("steps").index(index)
		if step.Say == "" && step.Linger == 0 {
			place.report("has no say and no linger")
		}
		check.voice(place, step.Say, step.Voice)
		check.soundMarks(place.key("say"), step.Say)
		if !isDeclared {
			continue
		}
		check.givenArguments(place.key("args"), template, step.Arguments)
		if step.State != "" && !slices.Contains(template.States, step.State) {
			place.key("state").report("the template declares no state %q", step.State)
		}
	}
}

func (check _Check) templateWithoutSteps(place _Place, used TemplateWithoutSteps) {
	template, isDeclared := check.template(place, used.Name)
	if isDeclared {
		check.givenArguments(place.key("args"), template, used.Arguments)
		check.requiredArguments(place.key("args"), template, used.Arguments)
	}
}

func (check _Check) template(place _Place, name string) (Template, bool) {
	template, isDeclared := check.script.Templates[name]
	if !isDeclared {
		place.key("name").report("no template named %q", name)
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

func (check _Check) browser(place _Place, browser *Browser) {
	if browser.Frame != nil {
		place := place.key("frame")
		place.requireText("selector", browser.Frame.Selector)
		check.templateWithoutSteps(place.key("template"), browser.Frame.Template)
	}
	check.background(place.key("background"), browser.Background)
	if len(browser.Steps) == 0 {
		place.report("steps are missing")
	}
	for index := range browser.Steps {
		step := &browser.Steps[index]
		place := place.key("steps").index(index)
		if step.Inlay != nil {
			if step.Say != "" || step.Voice != "" || step.Linger != 0 || len(step.Actions) > 0 {
				place.report("an inlay step carries no say, voice, linger or actions")
			}
			check.inlay(place.key("inlay"), *step.Inlay)
			continue
		}
		if step.Say == "" && step.Linger == 0 && len(step.Actions) == 0 {
			place.report("has no say, no linger and no actions")
		}
		check.voice(place, step.Say, step.Voice)
		check.soundMarks(place.key("say"), step.Say)
		for index := range step.Actions {
			action := &step.Actions[index]
			action.act = check.action(place.key("actions").index(index), *action)
		}
		checkTypingAloud(place, *step)
	}
}

func checkTypingAloud(place _Place, step BrowserStep) {
	for index, action := range step.Actions {
		if action.Emit == nil || !action.Emit.Aloud || action.Emit.Event != typeEvent {
			continue
		}
		place := place.key("actions").index(index).key("emit").key("aloud")
		if index > 0 {
			place.report("a typing aloud is the first action of its step")
		}
		if said, err := ReadSay(step.Say); err == nil && len(LettersSaid(said.Parts[0].Text)) == 0 {
			place.report("the step says no words for the typing to follow")
		}
	}
}

func (check _Check) action(place _Place, action Action) Act {
	check.actionSound(place.key("sound"), action.Sound)
	kinds := []_ActionKind{
		{name: "pointer", read: whenWritten(action.Pointer, func(pointer *Pointer) Act { return readPointer(place.key("pointer"), *pointer) })},
		{name: "emit", read: whenWritten(action.Emit, func(emit *Emit) Act { return readEmit(place.key("emit"), *emit) })},
		{name: "wait", read: whenWritten(action.Wait, func(wait *jaml.Expression) Act { return check.wait(place.key("wait"), wait) })},
		{name: "navigate", read: whenWritten(action.Navigate, func(address *string) Act { return readNavigate(place, *address) })},
	}
	written := map[string]bool{}
	var acts []Act
	for _, kind := range kinds {
		written[kind.name] = kind.read != nil
		if kind.read != nil {
			acts = append(acts, kind.read())
		}
	}
	place.requireExactlyOne(written)
	if len(acts) != 1 {
		return nil
	}
	return acts[0]
}

type _ActionKind struct {
	name string
	read func() Act
}

func whenWritten[Written any](written *Written, read func(*Written) Act) func() Act {
	if written == nil {
		return nil
	}
	return func() Act { return read(written) }
}

func readPointer(place _Place, pointer Pointer) Act {
	if !pointer.Visible {
		return HidePointer{}
	}
	place.requireText("selector", pointer.Selector)
	return PointAt{Selector: pointer.Selector}
}

func readEmit(place _Place, emit Emit) Act {
	if emit.Aloud && emit.Event != typeEvent {
		place.key("aloud").report("only a type is aloud")
	}
	switch emit.Event {
	case clickEvent:
		place.requireText("selector", emit.Selector)
		return ClickOn{Selector: emit.Selector}
	case scrollEvent:
		place.requireText("selector", emit.Selector)
		return ScrollTo{Selector: emit.Selector}
	case typeEvent:
		place.requireText("text", emit.Text)
		return TypeByHand(emit.Text)
	case keyEvent:
		place.requireText("key", emit.Key)
		return PressKey{Key: emit.Key}
	}
	place.key("event").report("%q is not click, type, key or scroll", emit.Event)
	return nil
}

func (check _Check) wait(place _Place, written *jaml.Expression) Act {
	wait, err := check.script.resolveWait(check.ctx, written)
	if err != nil {
		place.report("%v", err)
		return nil
	}
	return wait
}

func readNavigate(place _Place, address string) Act {
	place.requireText("navigate", address)
	return GoTo{Address: address}
}

func (check _Check) inlay(place _Place, inlay Inlay) {
	check.size(place.key("size"), inlay.Size)
	position := inlay.Position
	place.key("position").requireExactlyOne(map[string]bool{"absolute": position.Absolute != nil, "popover": position.Popover != nil})
	if position.Popover != nil {
		if inlay.Selector == "" {
			place.report("a popover needs a selector")
		}
		if !slices.Contains([]Side{Above, Below, Left, Right}, position.Popover.Side) {
			place.key("position").key("popover").key("side").report("%q is not above, below, left or right", position.Popover.Side)
		}
	}
	if position.Absolute != nil && !slices.Contains([]Corner{TopLeft, TopRight, BottomLeft, BottomRight, Center}, position.Absolute.Of) {
		place.key("position").key("absolute").key("of").report("%q is not top left, top right, bottom left, bottom right or center", position.Absolute.Of)
	}
	check.templateWithSteps(place.key("template"), inlay.Template)
}
