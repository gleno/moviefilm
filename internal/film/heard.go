package film

import (
	"maps"
	"slices"
	"time"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
)

type Cue struct {
	Clip   sound.Clip
	Volume float64
}

type PlacedCue struct {
	Cue
	At        time.Duration
	TrimStart time.Duration
	TrimEnd   time.Duration
}

type Heard struct {
	Voice  Cue
	Sounds []PlacedCue
}

type Track struct {
	Name      string
	SoundName string
	Cue
	Loop        bool
	Fade        script.Fade
	End         script.AudioEnd
	StartOffset time.Duration
	OmitFadeIn  bool
	OmitFadeOut bool
}

type PlannedAnchor struct {
	Name     string
	Position Position
	At       time.Duration
}

type PlannedScene struct {
	SceneIndex  int
	ScenePlay   ScenePlay
	Heard       []Heard
	Tracks      []*Track
	Anchors     []PlannedAnchor
	actionClips map[string]sound.Clip
}

func cueOf(clip sound.Clip, soundCue script.SoundCue) Cue {
	return Cue{Clip: clip, Volume: soundCue.Volume}
}

func (plannedScene PlannedScene) CueOf(soundCue script.SoundCue) Cue {
	return cueOf(plannedScene.actionClips[soundCue.Sound], soundCue)
}

func (heard Heard) Cues() []PlacedCue {
	if len(heard.Voice.Clip.Audio) == 0 {
		return heard.Sounds
	}
	return append([]PlacedCue{{Cue: heard.Voice}}, heard.Sounds...)
}

func (plannedScene PlannedScene) Clips() []sound.Clip {
	var clips []sound.Clip
	for _, heard := range plannedScene.Heard {
		for _, placed := range heard.Cues() {
			clips = append(clips, placed.Clip)
		}
	}
	clips = slices.AppendSeq(clips, maps.Values(plannedScene.actionClips))
	for _, track := range plannedScene.Tracks {
		clips = append(clips, track.Clip)
	}
	return slices.DeleteFunc(clips, func(clip sound.Clip) bool { return len(clip.Audio) == 0 })
}

func (plannedScene PlannedScene) TrackByName(name string) *Track {
	for _, track := range plannedScene.Tracks {
		if track.Name == name {
			return track
		}
	}
	return nil
}

func (plannedScene PlannedScene) placeCues(played Played) []PlacedCue {
	var placedCues []PlacedCue
	for stretch, heard := range plannedScene.Heard {
		stretchStart, wasPlayed := played.StretchStarts[stretch]
		if !wasPlayed {
			continue
		}
		stretchEnd, hasEnd := played.StretchEnds[stretch]
		stretchLength := plannedScene.ScenePlay.Stretches[stretch].Length
		to := plannedScene.ScenePlay.To
		truncated := hasEnd && ((to != nil && to.Stretch == stretch) || stretchEnd < stretchStart+stretchLength)
		for index, placed := range heard.Cues() {
			isVoice := index == 0 && len(heard.Voice.Clip.Audio) > 0
			rawAt := stretchStart + placed.At
			trimStart := placed.TrimStart
			at := rawAt
			if at < 0 {
				trimStart += -at
				at = 0
				if isVoice && stretchLength > 0 && trimStart >= stretchLength {
					continue
				}
			}
			var trimEnd time.Duration
			if hasEnd {
				if (truncated && rawAt >= stretchEnd) || (!truncated && rawAt > stretchEnd) {
					continue
				}
				if isVoice {
					available := stretchEnd - rawAt
					if available <= trimStart {
						continue
					}
					if stretchLength == 0 || available < stretchLength {
						trimEnd = available
					}
				}
			}
			placedCues = append(placedCues, PlacedCue{
				Cue:       placed.Cue,
				At:        at,
				TrimStart: trimStart,
				TrimEnd:   trimEnd,
			})
		}
	}
	for _, actionSound := range played.ActionSounds {
		if actionSound.At < 0 {
			continue
		}
		placedCues = append(placedCues, PlacedCue{Cue: plannedScene.CueOf(actionSound.SoundCue), At: actionSound.At})
	}
	return placedCues
}

func shareTracks(plannedScenes []PlannedScene) {
	for index := 1; index < len(plannedScenes); index++ {
		earlier, later := &plannedScenes[index-1], &plannedScenes[index]
		for laterIndex, laterTrack := range later.Tracks {
			if laterTrack.End == script.EndExit {
				continue
			}
			earlierTrack := earlier.TrackByName(laterTrack.Name)
			if earlierTrack == nil || earlierTrack.End == script.EndExit {
				continue
			}
			if earlierTrack.SoundName == laterTrack.SoundName && earlierTrack.Volume == laterTrack.Volume {
				earlierTrack.Fade.Out = laterTrack.Fade.Out
				earlierTrack.OmitFadeOut = laterTrack.OmitFadeOut
				later.Tracks[laterIndex] = earlierTrack
			}
		}
	}
}
