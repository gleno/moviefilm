package studio

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/stage"
)

type Position struct {
	Scene   int     `json:"scene"`
	SceneId string  `json:"sceneId,omitzero"`
	Beat    int     `json:"beat"`
	Time    float64 `json:"time"`
}

type AnchorInfo struct {
	Name  string  `json:"name"`
	Scene int     `json:"scene"`
	At    float64 `json:"at"`
}

type State struct {
	Status      string              `json:"status"`
	Note        string              `json:"note,omitzero"`
	Problem     string              `json:"problem,omitzero"`
	Position    Position            `json:"position"`
	Size        script.Size         `json:"size"`
	Scenes      []SceneState        `json:"scenes"`
	Anchors     []AnchorInfo        `json:"anchors,omitzero"`
	Layers      []stage.LayerReport `json:"layers,omitzero"`
	Diagnostics []film.Diagnostic   `json:"diagnostics,omitzero"`
	Clips       []string            `json:"clips,omitzero"`
	Console     []string            `json:"console,omitzero"`
}

type SceneState struct {
	Id     string  `json:"id"`
	Length float64 `json:"length"`
	Beats  []Beat  `json:"beats"`
}

type Beat struct {
	At      float64 `json:"at"`
	Caption string  `json:"caption"`
	Actions int     `json:"actions"`
}

type _Show struct {
	ctx           context.Context
	loaded        script.Script
	plannedScenes []film.PlannedScene
	beats         [][]film.Position
	clips         map[string]sound.Clip
}

func keyOf(clip sound.Clip) string {
	if len(clip.Audio) == 0 {
		return ""
	}
	sum := sha256.Sum256(clip.Audio)
	return hex.EncodeToString(sum[:8]) + "." + clip.Format
}

func (show *_Show) rehearse(plannedScenes []film.PlannedScene) {
	show.plannedScenes = plannedScenes
	show.clips = map[string]sound.Clip{}
	show.beats = nil
	for _, plannedScene := range plannedScenes {
		var beats []film.Position
		for stretch, played := range plannedScene.ScenePlay.Stretches {
			for step, stepPlay := range played.Steps {
				if !stepPlay.Continues && stepPlay.Anchor == "" {
					beats = append(beats, film.Position{Stretch: stretch, Step: step})
				}
			}
		}
		if len(beats) == 0 {
			beats = []film.Position{{}}
		}
		show.beats = append(show.beats, beats)
		for _, clip := range plannedScene.Clips() {
			show.clips[keyOf(clip)] = clip
		}
	}
}

func (show *_Show) clamp(position Position) Position {
	if len(show.plannedScenes) == 0 {
		return Position{}
	}
	position.Scene = min(max(position.Scene, 0), len(show.plannedScenes)-1)
	position.Beat = min(max(position.Beat, 0), len(show.beats[position.Scene])-1)
	position.SceneId = show.plannedScenes[position.Scene].ScenePlay.Scene.Id
	position.Time = show.timeAt(position.Scene, show.beats[position.Scene][position.Beat]).Seconds()
	return position
}

func (show *_Show) positionAt(at Position) film.Position {
	if at.Scene >= 0 && at.Scene < len(show.beats) && at.Beat >= 0 && at.Beat < len(show.beats[at.Scene]) {
		return show.beats[at.Scene][at.Beat]
	}
	return film.Position{}
}

func (show *_Show) timeAt(sceneIndex int, position film.Position) time.Duration {
	var total time.Duration
	for index := 0; index < sceneIndex && index < len(show.plannedScenes); index++ {
		total += show.plannedScenes[index].ScenePlay.TotalLength()
	}
	if sceneIndex >= 0 && sceneIndex < len(show.plannedScenes) {
		total += show.plannedScenes[sceneIndex].ScenePlay.PlannedTimeAt(position)
	}
	return total
}

func (show *_Show) endsTrack(sceneIndex int, track *film.Track) bool {
	if sceneIndex+1 >= len(show.plannedScenes) {
		return true
	}
	for _, next := range show.plannedScenes[sceneIndex+1].Tracks {
		if next == track {
			return false
		}
	}
	return true
}

func (show *_Show) trackSpanLengthFrom(sceneIndex int, track *film.Track) time.Duration {
	var length time.Duration
	for index := sceneIndex; index < len(show.plannedScenes); index++ {
		hasTrack := false
		for _, candidate := range show.plannedScenes[index].Tracks {
			if candidate == track {
				hasTrack = true
				break
			}
		}
		if !hasTrack {
			break
		}
		length += show.plannedScenes[index].ScenePlay.TotalLength()
	}
	return length
}

func (show *_Show) beatOf(sceneIndex int, position film.Position) (int, bool) {
	if sceneIndex < 0 || sceneIndex >= len(show.beats) {
		return 0, false
	}
	for beat, starts := range show.beats[sceneIndex] {
		if starts == position {
			return beat, true
		}
	}
	return 0, false
}

func (show *_Show) nearestBeat(sceneIndex int, position film.Position) int {
	if sceneIndex < 0 || sceneIndex >= len(show.beats) {
		return 0
	}
	if sceneIndex < len(show.plannedScenes) {
		stretches := show.plannedScenes[sceneIndex].ScenePlay.Stretches
		for position.Stretch < len(stretches) && position.Step < len(stretches[position.Stretch].Steps) {
			if stretches[position.Stretch].Steps[position.Step].Anchor == "" {
				break
			}
			position.Step++
			for position.Stretch < len(stretches) && position.Step >= len(stretches[position.Stretch].Steps) {
				if position.Stretch+1 >= len(stretches) {
					break
				}
				position = film.Position{Stretch: position.Stretch + 1, Step: 0}
			}
		}
	}
	chosen := 0
	for beat, starts := range show.beats[sceneIndex] {
		if !position.Before(starts) {
			chosen = beat
		}
	}
	return chosen
}

func (show *_Show) sceneStates() []SceneState {
	sceneStates := []SceneState{}
	for sceneIndex, plannedScene := range show.plannedScenes {
		scenePlay := plannedScene.ScenePlay
		length := scenePlay.TotalLength()
		sceneState := SceneState{
			Id:     scenePlay.Scene.Id,
			Length: length.Seconds(),
			Beats:  []Beat{},
		}
		for _, position := range show.beats[sceneIndex] {
			var at time.Duration
			var caption string
			var actions int
			if position.Stretch < len(scenePlay.Stretches) && position.Step < len(scenePlay.Stretches[position.Stretch].Steps) {
				stepPlay := scenePlay.Stretches[position.Stretch].Steps[position.Step]
				at = scenePlay.PlannedTimeAt(position)
				caption = stepPlay.Caption
				if len(stepPlay.Branches) > 0 {
					for _, branch := range stepPlay.Branches {
						actions += len(branch.Steps)
					}
				} else if stepPlay.Step.Act() != nil {
					actions = 1
				}
			}
			sceneState.Beats = append(sceneState.Beats, Beat{
				At:      at.Seconds(),
				Caption: caption,
				Actions: actions,
			})
		}
		sceneStates = append(sceneStates, sceneState)
	}
	return sceneStates
}

func (show *_Show) anchorInfos() []AnchorInfo {
	var anchors []AnchorInfo
	var offset time.Duration
	for sceneIndex, plannedScene := range show.plannedScenes {
		for _, anchor := range plannedScene.Anchors {
			anchors = append(anchors, AnchorInfo{
				Name:  anchor.Name,
				Scene: sceneIndex,
				At:    (offset + anchor.At).Seconds(),
			})
		}
		offset += plannedScene.ScenePlay.TotalLength()
	}
	return anchors
}

func (show *_Show) resolveAddress(written string) (film.ResolvedPoint, error) {
	trimmed := strings.TrimSpace(written)
	if sceneStr, beatStr, hasDot := strings.Cut(trimmed, "."); hasDot {
		if sceneNum, err1 := strconv.Atoi(sceneStr); err1 == nil {
			if beatNum, err2 := strconv.Atoi(beatStr); err2 == nil {
				clamped := show.clamp(Position{Scene: sceneNum, Beat: beatNum})
				pos := film.Position{}
				if clamped.Scene < len(show.beats) && clamped.Beat < len(show.beats[clamped.Scene]) {
					pos = show.beats[clamped.Scene][clamped.Beat]
				}
				return film.ResolvedPoint{SceneIndex: clamped.Scene, Position: pos}, nil
			}
		}
	}
	if sceneNum, err := strconv.Atoi(trimmed); err == nil {
		clamped := show.clamp(Position{Scene: sceneNum})
		return film.ResolvedPoint{SceneIndex: clamped.Scene}, nil
	}
	point, err := script.ParsePoint(trimmed)
	if err != nil {
		return film.ResolvedPoint{}, fault.Wrapf(err, "invalid point %q", written)
	}
	return film.LocatePoint(show.plannedScenes, point)
}
