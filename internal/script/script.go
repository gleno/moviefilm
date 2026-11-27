package script

import (
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/jaml"
)

const (
	BuiltinPointer = "pointer"
	BuiltinCaption = "__caption__"
)

type Script struct {
	Config    map[string]*jaml.Expression `json:"config"`
	Setup     []Command                   `json:"setup"`
	Voices    map[string]Voice            `json:"voices"`
	Sounds    map[string]Sound            `json:"sounds"`
	Templates map[string]Template         `json:"templates"`
	Moviefilm Moviefilm                   `json:"moviefilm"`

	config     map[string]any
	readyForms *_ReadyForms
	directory  string
	path       string
}

func (script Script) Workshop() string { return filepath.Join(script.directory, ".moviefilm") }

func (script Script) Directory() string { return script.directory }

func (script Script) Path() string { return script.path }

func (script Script) DefaultOutput() string {
	base := filepath.Base(script.path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	if stem == "" {
		stem = "film"
	}
	return filepath.Join(script.directory, stem+".mp4")
}

func (script Script) ClipOutput(from string, to string) string {
	if from == "" {
		from = "start"
	}
	if to == "" {
		to = "end"
	}
	return filepath.Join(script.Workshop(), "clips", sanitizeFilePart(from)+"--"+sanitizeFilePart(to)+".mp4")
}

func sanitizeFilePart(name string) string {
	replacer := strings.NewReplacer(":", "-", "/", "_", " ", "_", ".", "_")
	return replacer.Replace(name)
}

type Command struct {
	CommandLine string            `json:"cmd"`
	Environment map[string]string `json:"env"`
	Serve       bool              `json:"serve"`
	Ready       *jaml.Expression  `json:"ready"`
}

type Voice struct {
	Provider string   `json:"provider"`
	Model    string   `json:"model"`
	Id       string   `json:"id"`
	Language string   `json:"language"`
	Default  bool     `json:"default"`
	Volume   *float64 `json:"volume"`
}

func (voice Voice) Loudness() float64 {
	if voice.Volume == nil {
		return 1
	}
	return *voice.Volume
}

type Sound struct {
	Description string   `json:"description"`
	Duration    Duration `json:"duration"`
	Loop        bool     `json:"loop"`
}

type Template struct {
	Jsx       string                  `json:"jsx"`
	Arguments map[string]ArgumentType `json:"args"`
	States    []string                `json:"states"`
	Libraries []string                `json:"libraries"`
}

type Moviefilm struct {
	Size            Size                    `json:"size"`
	Density         *float64                `json:"density"`
	FramesPerSecond int                     `json:"fps"`
	Captions        Captions                `json:"captions"`
	Overlays        []Layer                 `json:"overlays"`
	Audio           map[string]AudioSetting `json:"audio"`
	Scenes          []Scene                 `json:"scenes"`
}

func (moviefilm Moviefilm) PixelDensity() float64 {
	if moviefilm.Density == nil {
		return 1
	}
	return *moviefilm.Density
}

func (moviefilm Moviefilm) PictureSize() Size {
	width, height := moviefilm.pictureSides()
	return Size{Width: int(math.Round(width)), Height: int(math.Round(height))}
}

func (moviefilm Moviefilm) pictureSides() (float64, float64) {
	density := moviefilm.PixelDensity()
	return float64(moviefilm.Size.Width) * density, float64(moviefilm.Size.Height) * density
}

func (moviefilm Moviefilm) WithOverrides(density *float64, framesPerSecond *int) (Moviefilm, error) {
	if density != nil {
		value := *density
		moviefilm.Density = &value
	}
	if framesPerSecond != nil {
		moviefilm.FramesPerSecond = *framesPerSecond
	}
	var problems []string
	place := _Place{path: "moviefilm", problems: &problems}
	place.requirePositive("fps", moviefilm.FramesPerSecond)
	checkPicture(place, moviefilm)
	if len(problems) > 0 {
		return Moviefilm{}, fault.Errorf("%s", strings.Join(problems, "; "))
	}
	return moviefilm, nil
}

type Size struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Captions struct {
	Burn     bool   `json:"burn"`
	Template string `json:"template"`
	File     bool   `json:"file"`
}

func (captions Captions) Burns() bool { return captions.Burn || captions.Template != "" }

type Fade struct {
	In  Duration `json:"in"`
	Out Duration `json:"out"`
}

type AudioEnd string

const (
	EndExit AudioEnd = "exit"
)

type AudioSetting struct {
	Muted bool
	Track *AudioTrack
}

type AudioTrack struct {
	Sound  string   `json:"sound"`
	Volume *float64 `json:"volume"`
	Fade   Fade     `json:"fade"`
	Loop   *bool    `json:"loop"`
	End    AudioEnd `json:"end"`
}

func (track AudioTrack) Loudness() float64 {
	if track.Volume == nil {
		return 1
	}
	return *track.Volume
}

func (track AudioTrack) Loops(declared Sound) bool {
	if track.Loop != nil {
		return *track.Loop
	}
	return declared.Loop
}

type Scene struct {
	Id         string                  `json:"id"`
	Transition *Transition             `json:"transition"`
	Layers     []Layer                 `json:"layers"`
	Audio      map[string]AudioSetting `json:"audio"`
	Steps      []Step                  `json:"steps"`
}

func (scene Scene) BrowserLayer() *Layer {
	for index := range scene.Layers {
		if scene.Layers[index].Browser != nil {
			return &scene.Layers[index]
		}
	}
	return nil
}

type TransitionKind string

const (
	TransitionCut      TransitionKind = "cut"
	TransitionDissolve TransitionKind = "dissolve"
	TransitionWipe     TransitionKind = "wipe"
	TransitionSlide    TransitionKind = "slide"
)

type Direction string

const (
	DirectionLeft  Direction = "left"
	DirectionRight Direction = "right"
	DirectionUp    Direction = "up"
	DirectionDown  Direction = "down"
)

type Transition struct {
	Kind      TransitionKind `json:"kind"`
	Template  string         `json:"template"`
	Duration  Duration       `json:"duration"`
	Direction Direction      `json:"direction"`
	Easing    string         `json:"easing"`
	Arguments map[string]any `json:"args"`
}

func (transition Transition) EffectiveDirection() Direction {
	if transition.Direction == "" {
		return DirectionLeft
	}
	return transition.Direction
}

type Layer struct {
	Name      string           `json:"name"`
	Keep      string           `json:"keep"`
	Template  string           `json:"template"`
	Browser   *BrowserSource   `json:"browser"`
	Arguments map[string]any   `json:"args"`
	State     string           `json:"state"`
	Show      *bool            `json:"show"`
	Place     *Place           `json:"place"`
	In        *string          `json:"in"`
	Ready     *jaml.Expression `json:"ready"`
}

func (layer Layer) LayerName() string {
	if layer.Keep != "" {
		return layer.Keep
	}
	return layer.Name
}

func (layer Layer) Visible() bool {
	if layer.Show == nil {
		return true
	}
	return *layer.Show
}

type BrowserSource struct {
	Url   string           `json:"url"`
	Ready *jaml.Expression `json:"ready"`
}

type Place struct {
	Size    Size     `json:"size"`
	Popover *Popover `json:"popover"`
	X       *int     `json:"x"`
	Y       *int     `json:"y"`
	Of      Corner   `json:"of"`
}

type Popover struct {
	Of    string `json:"of"`
	Side  Side   `json:"side"`
	Clamp *bool  `json:"clamp"`
}

func (popover Popover) Clamped() bool {
	if popover.Clamp == nil {
		return true
	}
	return *popover.Clamp
}

type Corner string

const (
	TopLeft     Corner = "top left"
	TopRight    Corner = "top right"
	BottomLeft  Corner = "bottom left"
	BottomRight Corner = "bottom right"
	Center      Corner = "center"
)

type Side string

const (
	Above Side = "above"
	Below Side = "below"
	Left  Side = "left"
	Right Side = "right"
)

type Step struct {
	Anchor   *string          `json:"anchor"`
	Layer    *LayerUpdate     `json:"layer"`
	Play     *PlayCue         `json:"play"`
	Say      *SayStep         `json:"say"`
	Wait     *jaml.Expression `json:"wait"`
	Click    *string          `json:"click"`
	Type     *TypeStep        `json:"type"`
	Key      *string          `json:"key"`
	Scroll   *string          `json:"scroll"`
	Open     *jaml.Expression `json:"open"`
	Parallel []Branch         `json:"parallel"`

	act          Act
	resolvedWait *Wait
	resolvedOpen *OpenStep
}

func (step Step) Act() Act { return step.act }

func (step Step) hasAnyVerb() bool {
	return step.Anchor != nil || step.Layer != nil || step.Play != nil || step.Say != nil ||
		step.Wait != nil || step.Click != nil || step.Type != nil || step.Key != nil ||
		step.Scroll != nil || step.Open != nil || step.Parallel != nil
}

func (step Step) ResolvedWait() *Wait { return step.resolvedWait }

func (step Step) ReadyOnly() Step {
	if step.resolvedWait == nil || step.resolvedWait.Ready == nil {
		return Step{}
	}
	wait := Wait{Ready: step.resolvedWait.Ready}
	return Step{Wait: step.Wait, resolvedWait: &wait, act: wait}
}

func (step Step) ResolvedOpen() *OpenStep { return step.resolvedOpen }

func (step Step) InTimeWith(lettersSaidAt []time.Duration) Step {
	if step.Type != nil && step.Type.Aloud {
		step.act = TypeAloud(step.Type.Text, lettersSaidAt)
	}
	return step
}

func (step Step) BindStaticCueWait(duration time.Duration) Step {
	if step.resolvedWait == nil {
		return step
	}
	wait := *step.resolvedWait
	wait.Duration = Duration(duration)
	wait.boundCue = true
	step.resolvedWait = &wait
	step.act = wait
	return step
}

func (step Step) BindDynamicCueWait() Step {
	if step.resolvedWait == nil {
		return step
	}
	wait := *step.resolvedWait
	wait.Duration = 0
	wait.boundCue = false
	step.resolvedWait = &wait
	step.act = wait
	return step
}

func (step Step) BindLayerOver(over time.Duration) Step {
	if step.Layer == nil {
		return step
	}
	update := *step.Layer
	update.Over = Duration(over)
	update.Until = ""
	step.Layer = &update
	step.act = UpdateLayerAct{Update: update}
	return step
}

type Branch struct {
	Step
	Steps []Step `json:"steps"`
}

type LayerUpdate struct {
	Name      string         `json:"name"`
	Show      *bool          `json:"show"`
	State     string         `json:"state"`
	Arguments map[string]any `json:"args"`
	At        string         `json:"at"`
	Over      Duration       `json:"over"`
	Until     string         `json:"until"`
}

type PlayCue struct {
	Sound  string   `json:"sound"`
	Volume *float64 `json:"volume"`
	Wait   bool     `json:"wait"`
}

func (play PlayCue) Loudness() float64 {
	if play.Volume == nil {
		return 1
	}
	return *play.Volume
}

func (play PlayCue) AsSoundCue() SoundCue {
	return SoundCue{Sound: play.Sound, Volume: play.Loudness(), Waits: play.Wait}
}

type SayStep struct {
	Text  string `json:"text"`
	Voice string `json:"voice"`
}

type TypeStep struct {
	Text  string    `json:"text"`
	Aloud bool      `json:"aloud"`
	Sound *SoundCue `json:"sound"`
}

type OpenStep struct {
	Url   string           `json:"url"`
	Ready *jaml.Expression `json:"ready"`
}

func SplitTarget(written string) (string, string, bool) {
	layer, selector, hasSelector := strings.Cut(strings.TrimSpace(written), " ")
	selector = strings.TrimSpace(selector)
	if !hasSelector || layer == "" || selector == "" {
		return "", "", false
	}
	return layer, selector, true
}
