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
	At time.Duration
}

type Heard struct {
	Voice  Cue
	Sounds []PlacedCue
}

type Bed struct {
	Cue
	Loop bool
	Fade script.Fade
}

type PlannedScreen struct {
	ScreenPlay  ScreenPlay
	Heard       []Heard
	Bed         *Bed
	actionClips map[string]sound.Clip
}

func cueOf(clip sound.Clip, soundCue script.SoundCue) Cue {
	return Cue{Clip: clip, Volume: soundCue.Volume}
}

func (plannedScreen PlannedScreen) CueOf(soundCue script.SoundCue) Cue {
	return cueOf(plannedScreen.actionClips[soundCue.Sound], soundCue)
}

func (heard Heard) Cues() []PlacedCue {
	if len(heard.Voice.Clip.Audio) == 0 {
		return heard.Sounds
	}
	return append([]PlacedCue{{Cue: heard.Voice}}, heard.Sounds...)
}

func (plannedScreen PlannedScreen) Clips() []sound.Clip {
	var clips []sound.Clip
	for _, heard := range plannedScreen.Heard {
		for _, placed := range heard.Cues() {
			clips = append(clips, placed.Clip)
		}
	}
	clips = slices.AppendSeq(clips, maps.Values(plannedScreen.actionClips))
	if plannedScreen.Bed != nil {
		clips = append(clips, plannedScreen.Bed.Clip)
	}
	return slices.DeleteFunc(clips, func(clip sound.Clip) bool { return len(clip.Audio) == 0 })
}

func (plannedScreen PlannedScreen) placeCues(played Played) []PlacedCue {
	var placedCues []PlacedCue
	for stretch, heard := range plannedScreen.Heard {
		for _, placed := range heard.Cues() {
			placedCues = append(placedCues, PlacedCue{Cue: placed.Cue, At: played.StretchStarts[stretch] + placed.At})
		}
	}
	for _, actionSound := range played.ActionSounds {
		placedCues = append(placedCues, PlacedCue{Cue: plannedScreen.CueOf(actionSound.SoundCue), At: actionSound.At})
	}
	return placedCues
}

func shareBeds(plannedScreens []PlannedScreen) {
	for index := 1; index < len(plannedScreens); index++ {
		earlier, later := &plannedScreens[index-1], &plannedScreens[index]
		if earlier.Bed != nil && later.Bed != nil && continues(backgroundOf(earlier.ScreenPlay.Screen), backgroundOf(later.ScreenPlay.Screen)) {
			earlier.Bed.Fade.Out = later.Bed.Fade.Out
			later.Bed = earlier.Bed
		}
	}
}

func continues(earlier *script.Background, later *script.Background) bool {
	return earlier.Sound == later.Sound && earlier.Loudness() == later.Loudness()
}
