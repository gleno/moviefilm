package studio

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
)

type Position struct {
	Screen int `json:"screen"`
	Beat   int `json:"beat"`
}

type State struct {
	Status   string        `json:"status"`
	Note     string        `json:"note,omitzero"`
	Problem  string        `json:"problem,omitzero"`
	Position Position      `json:"position"`
	Size     script.Size   `json:"size"`
	Screens  []ScreenState `json:"screens"`
	Clips    []string      `json:"clips,omitzero"`
	Console  []string      `json:"console,omitzero"`
}

type ScreenState struct {
	Kind   string  `json:"kind"`
	Name   string  `json:"name"`
	Length float64 `json:"length"`
	Beats  []Beat  `json:"beats"`
}

type Beat struct {
	At      float64 `json:"at"`
	Caption string  `json:"caption"`
	Actions int     `json:"actions"`
}

type _Show struct {
	ctx            context.Context
	loaded         script.Script
	plannedScreens []film.PlannedScreen
	beats          [][]film.Position
	clips          map[string]sound.Clip
}

func keyOf(clip sound.Clip) string {
	if len(clip.Audio) == 0 {
		return ""
	}
	sum := sha256.Sum256(clip.Audio)
	return hex.EncodeToString(sum[:8]) + "." + clip.Format
}

func (show *_Show) rehearse(plannedScreens []film.PlannedScreen) {
	show.plannedScreens = plannedScreens
	show.clips = map[string]sound.Clip{}
	show.beats = nil
	for _, plannedScreen := range plannedScreens {
		var beats []film.Position
		for stretch, played := range plannedScreen.ScreenPlay.Stretches {
			for step, stepPlay := range played.Steps {
				if !stepPlay.Continues {
					beats = append(beats, film.Position{Stretch: stretch, Step: step})
				}
			}
		}
		show.beats = append(show.beats, beats)
		for _, clip := range plannedScreen.Clips() {
			show.clips[keyOf(clip)] = clip
		}
	}
}

func (show *_Show) clamp(position Position) Position {
	if len(show.plannedScreens) == 0 {
		return Position{}
	}
	position.Screen = min(max(position.Screen, 0), len(show.plannedScreens)-1)
	position.Beat = min(max(position.Beat, 0), len(show.beats[position.Screen])-1)
	return position
}

func (show *_Show) endsItsBed(screen int) bool {
	bed := show.plannedScreens[screen].Bed
	return bed != nil && (screen+1 == len(show.plannedScreens) || show.plannedScreens[screen+1].Bed != bed)
}

func (show *_Show) beatOf(screen int, position film.Position) (int, bool) {
	for beat, starts := range show.beats[screen] {
		if starts == position {
			return beat, true
		}
	}
	return 0, false
}

func (show *_Show) screenStates() []ScreenState {
	screenStates := []ScreenState{}
	for screen, plannedScreen := range show.plannedScreens {
		screenState := ScreenState{Kind: "browser", Beats: []Beat{}}
		if template := plannedScreen.ScreenPlay.Screen.Template; template != nil {
			screenState.Kind, screenState.Name = "template", template.Name
		}
		screenPlay := plannedScreen.ScreenPlay
		length := screenPlay.LengthFrom(0)
		screenState.Length = length.Seconds()
		for _, position := range show.beats[screen] {
			stepPlay := screenPlay.Stretches[position.Stretch].Steps[position.Step]
			screenState.Beats = append(screenState.Beats, Beat{
				At:      (length - screenPlay.LengthFrom(position.Stretch) + stepPlay.At).Seconds(),
				Caption: stepPlay.Caption,
				Actions: len(stepPlay.Actions),
			})
		}
		screenStates = append(screenStates, screenState)
	}
	return screenStates
}

func (show *_Show) browserScreensToHurryBefore(screen int) []int {
	next := screen
	for next < len(show.plannedScreens) && show.plannedScreens[next].ScreenPlay.Screen.Browser == nil {
		next++
	}
	if next == len(show.plannedScreens) || show.plannedScreens[next].ScreenPlay.Screen.Browser.Start != "" {
		return nil
	}
	var hurried []int
	for earlier := next - 1; earlier >= 0; earlier-- {
		browser := show.plannedScreens[earlier].ScreenPlay.Screen.Browser
		if browser == nil {
			continue
		}
		hurried = append([]int{earlier}, hurried...)
		if browser.Start != "" {
			break
		}
	}
	return hurried
}
