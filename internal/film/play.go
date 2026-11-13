package film

import (
	"time"

	"github.com/gleno/moviefilm/internal/script"
)

type ScreenPlay struct {
	Screen       script.Screen
	BurnCaptions bool
	Stretches    []Stretch
	From         Position
	OpensOn      []byte
}

type Position struct {
	Stretch int
	Step    int
}

func (screenPlay ScreenPlay) End() Position {
	return Position{Stretch: len(screenPlay.Stretches)}
}

func (screenPlay ScreenPlay) LengthFrom(stretch int) time.Duration {
	var length time.Duration
	for _, later := range screenPlay.Stretches[stretch:] {
		length += later.Length + later.Linger
	}
	return length
}

func (screenPlay ScreenPlay) StepsBefore(position Position) []StepPlay {
	var stepPlays []StepPlay
	for index, stretch := range screenPlay.Stretches {
		switch {
		case index < position.Stretch:
			stepPlays = append(stepPlays, stretch.Steps...)
		case index == position.Stretch:
			stepPlays = append(stepPlays, stretch.Steps[:position.Step]...)
		}
	}
	return stepPlays
}

type Stretch struct {
	Length time.Duration
	Linger time.Duration
	Steps  []StepPlay
}

type StepPlay struct {
	At             time.Duration
	Continues      bool
	Caption        string
	TemplateChange *TemplateChange
	InlayPlay      *InlayPlay
	Actions        []script.Action
}

type TemplateChange struct {
	Arguments map[string]any
	State     string
}

type InlayPlay struct {
	Step           int
	Inlay          script.Inlay
	TemplateChange TemplateChange
}

type MomentKind int

const (
	SceneSet MomentKind = iota
	StretchStarted
	StepStarted
	ActionSounded
)

type Moment struct {
	Kind     MomentKind
	At       time.Time
	Position Position
	SoundCue script.SoundCue
}

type Played struct {
	StretchStarts []time.Duration
	ActionSounds  []ActionSound
	Length        time.Duration
	Closing       []byte
}

type ActionSound struct {
	script.SoundCue
	At time.Duration
}

func (played *Played) Note(moment Moment, rolled time.Time) {
	sinceRolled := moment.At.Sub(rolled)
	switch moment.Kind {
	case StretchStarted:
		played.StretchStarts = append(played.StretchStarts, sinceRolled)
	case ActionSounded:
		played.ActionSounds = append(played.ActionSounds, ActionSound{SoundCue: moment.SoundCue, At: sinceRolled})
	}
}
