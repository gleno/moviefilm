package script

import (
	"math"
	"path/filepath"
	"time"

	"github.com/gleno/jaml"
)

type Script struct {
	Config    map[string]*jaml.Expression `json:"config"`
	Setup     []Command                   `json:"setup"`
	Voices    map[string]Voice            `json:"voices"`
	Sounds    map[string]Sound            `json:"sounds"`
	Templates map[string]Template         `json:"templates"`
	Moviefilm Moviefilm                   `json:"moviefilm"`

	config    map[string]any
	directory string
}

func (script Script) Workshop() string { return filepath.Join(script.directory, ".moviefilm") }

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
	Output          string   `json:"output"`
	Size            Size     `json:"size"`
	Density         *float64 `json:"density"`
	FramesPerSecond int      `json:"fps"`
	Captions        Captions `json:"captions"`
	Screens         []Screen `json:"screens"`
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

type Size struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Captions struct {
	Burn bool `json:"burn"`
	File bool `json:"file"`
}

type Screen struct {
	Template *TemplateScreen `json:"template"`
	Browser  *Browser        `json:"browser"`
}

type TemplateScreen struct {
	TemplateWithSteps
	Background *Background `json:"background"`
}

type Background struct {
	Sound  string   `json:"sound"`
	Volume *float64 `json:"volume"`
	Fade   Fade     `json:"fade"`
}

type Fade struct {
	In  Duration `json:"in"`
	Out Duration `json:"out"`
}

func (background Background) Loudness() float64 {
	if background.Volume == nil {
		return 1
	}
	return *background.Volume
}

type TemplateWithoutSteps struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"args"`
}

type TemplateWithSteps struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"args"`
	Steps     []TemplateStep `json:"steps"`
}

type TemplateStep struct {
	Say       string         `json:"say"`
	Voice     string         `json:"voice"`
	Linger    Duration       `json:"linger"`
	Arguments map[string]any `json:"args"`
	State     string         `json:"state"`
}

type Browser struct {
	Start      string           `json:"start"`
	Frame      *Frame           `json:"frame"`
	Ready      *jaml.Expression `json:"ready"`
	Background *Background      `json:"background"`
	Steps      []BrowserStep    `json:"steps"`
}

type Frame struct {
	Template TemplateWithoutSteps `json:"template"`
	Selector string               `json:"selector"`
}

type BrowserStep struct {
	Say     string   `json:"say"`
	Voice   string   `json:"voice"`
	Linger  Duration `json:"linger"`
	Actions []Action `json:"actions"`
	Inlay   *Inlay   `json:"inlay"`
}

type Action struct {
	Pointer  *Pointer         `json:"pointer"`
	Emit     *Emit            `json:"emit"`
	Wait     *jaml.Expression `json:"wait"`
	Navigate *string          `json:"navigate"`
	Sound    *SoundCue        `json:"sound"`

	act Act
}

func (action Action) Act() Act { return action.act }

func (action Action) InTimeWith(lettersSaidAt []time.Duration) Action {
	if action.Emit != nil && action.Emit.Aloud {
		action.act = TypeAloud(action.Emit.Text, lettersSaidAt)
	}
	return action
}

type Pointer struct {
	Visible  bool   `json:"visible"`
	Selector string `json:"selector"`
}

type Emit struct {
	Event    Event  `json:"event"`
	Selector string `json:"selector"`
	Text     string `json:"text"`
	Key      string `json:"key"`
	Aloud    bool   `json:"aloud"`
}

type Event string

const (
	clickEvent  Event = "click"
	typeEvent   Event = "type"
	keyEvent    Event = "key"
	scrollEvent Event = "scroll"
)

type Inlay struct {
	Selector string            `json:"selector"`
	Size     Size              `json:"size"`
	Position Position          `json:"position"`
	Template TemplateWithSteps `json:"template"`
}

type Position struct {
	Absolute *Absolute `json:"absolute"`
	Popover  *Popover  `json:"popover"`
}

type Absolute struct {
	X  int    `json:"x"`
	Y  int    `json:"y"`
	Of Corner `json:"of"`
}

type Corner string

const (
	TopLeft     Corner = "top left"
	TopRight    Corner = "top right"
	BottomLeft  Corner = "bottom left"
	BottomRight Corner = "bottom right"
	Center      Corner = "center"
)

type Popover struct {
	Side Side `json:"side"`
}

type Side string

const (
	Above Side = "above"
	Below Side = "below"
	Left  Side = "left"
	Right Side = "right"
)
