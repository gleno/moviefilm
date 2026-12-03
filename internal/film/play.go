package film

import (
	"time"

	"github.com/gleno/moviefilm/internal/script"
)

type Diagnostic struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Layer    string `json:"layer,omitzero"`
	Detail   string `json:"detail"`
}

type FoldedLayer struct {
	Name      string
	Template  string
	Arguments map[string]any
	State     string
	Visible   bool
	Place     *script.Place
	At        string
}

type ScenePlay struct {
	Scene         script.Scene
	SceneIndex    int
	Captions      script.Captions
	Overlays      []FoldedLayer
	KeptLayers    map[string]FoldedLayer
	Stretches     []Stretch
	From          Position
	FromOffset    time.Duration
	To            *Position
	ToOffset      *time.Duration
	IncludeAtStop bool
	OpensOn       []byte
	FromLive      bool
	LiveTake      bool
	NonCanonical   bool
	Strict         bool
	Taped          bool
	CaptureClosing bool
}

type Position struct {
	Stretch int
	Step    int
}

func (position Position) Before(other Position) bool {
	return position.Stretch < other.Stretch || (position.Stretch == other.Stretch && position.Step < other.Step)
}

func (scenePlay ScenePlay) End() Position {
	return Position{Stretch: len(scenePlay.Stretches)}
}

func (scenePlay ScenePlay) LengthFrom(stretch int) time.Duration {
	var length time.Duration
	for _, later := range scenePlay.Stretches[stretch:] {
		length += later.Length + later.Linger
	}
	return length
}

func (scenePlay ScenePlay) TotalLength() time.Duration {
	return scenePlay.LengthFrom(0)
}

func (scenePlay ScenePlay) StepsBefore(position Position) []StepPlay {
	var stepPlays []StepPlay
	for index, stretch := range scenePlay.Stretches {
		switch {
		case index < position.Stretch:
			stepPlays = append(stepPlays, stretch.Steps...)
		case index == position.Stretch:
			limit := min(position.Step, len(stretch.Steps))
			stepPlays = append(stepPlays, stretch.Steps[:limit]...)
		}
	}
	return stepPlays
}

func (scenePlay ScenePlay) PlannedTimeAt(position Position) time.Duration {
	var total time.Duration
	for index, stretch := range scenePlay.Stretches {
		if index < position.Stretch {
			total += stretch.Length + stretch.Linger
			continue
		}
		if index == position.Stretch {
			if position.Step < len(stretch.Steps) {
				total += stretch.Steps[position.Step].At
			} else {
				total += stretch.Length + stretch.Linger
			}
		}
		break
	}
	return total
}

type Stretch struct {
	Length time.Duration
	Linger time.Duration
	Steps  []StepPlay
}

type CueTiming struct {
	At        time.Duration
	Static    bool
	Stretch   int
	InStretch time.Duration
}

type ParallelPlan struct {
	Id     int
	Cues   map[string]CueTiming
	JoinAt Position
}

type StepPlay struct {
	At        time.Duration
	Continues bool
	Speaks    bool
	Caption   string
	Anchor    string
	Instant   bool
	Step      script.Step
	Branches  []script.Branch
	Parallel  *ParallelPlan
}

type TemplateChange struct {
	Arguments map[string]any
	State     string
}

type MomentKind int

const (
	SceneSet MomentKind = iota
	StretchStarted
	StretchEnded
	StepStarted
	ActionSounded
	DiagnosticNoted
)

type Moment struct {
	Kind       MomentKind
	At         time.Time
	Position   Position
	SoundCue   script.SoundCue
	Diagnostic Diagnostic
}

type Played struct {
	StretchStarts map[int]time.Duration
	StretchEnds   map[int]time.Duration
	ActionSounds  []ActionSound
	Length        time.Duration
	Closing       []byte
	Diagnostics   []Diagnostic
	Tape          []TapedCall
	Cassette      *DomCassette
}

type TapedCall struct {
	At        time.Duration
	Call      string
	Arguments []any
}

type CassetteAsset struct {
	Mime string `json:"mime"`
	Data string `json:"data"`
}

type CassetteEvent struct {
	At   time.Duration  `json:"-"`
	Kind string         `json:"kind"`
	Data map[string]any `json:"data,omitzero"`
}

type DomCassette struct {
	Events []CassetteEvent          `json:"events"`
	Assets map[string]CassetteAsset `json:"assets,omitzero"`
}

type ActionSound struct {
	script.SoundCue
	At time.Duration
}

func (played *Played) Note(moment Moment, rolled time.Time) {
	sinceRolled := moment.At.Sub(rolled)
	switch moment.Kind {
	case StretchStarted:
		if played.StretchStarts == nil {
			played.StretchStarts = map[int]time.Duration{}
		}
		played.StretchStarts[moment.Position.Stretch] = sinceRolled
	case StretchEnded:
		if played.StretchEnds == nil {
			played.StretchEnds = map[int]time.Duration{}
		}
		played.StretchEnds[moment.Position.Stretch] = sinceRolled
	case ActionSounded:
		played.ActionSounds = append(played.ActionSounds, ActionSound{SoundCue: moment.SoundCue, At: sinceRolled})
	case DiagnosticNoted:
		played.Diagnostics = append(played.Diagnostics, moment.Diagnostic)
	}
}
