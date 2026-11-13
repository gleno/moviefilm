package film

import (
	"context"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

func PlanScreen(ctx context.Context, screen script.Screen) (PlannedScreen, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	lines, err := _LineReader{script: loaded}.readScreen(screen)
	if err != nil {
		return PlannedScreen{}, err
	}
	bed, err := planBed(ctx, screen)
	if err != nil {
		return PlannedScreen{}, err
	}
	actionClips, err := synthesizeActionSounds(ctx, lines)
	if err != nil {
		return PlannedScreen{}, err
	}
	plannedScreen := PlannedScreen{
		ScreenPlay:  ScreenPlay{Screen: screen, BurnCaptions: loaded.Moviefilm.Captions.Burn},
		Bed:         bed,
		actionClips: actionClips,
	}
	for _, spokenLines := range groupBySpokenText(lines) {
		spoken, err := spokenLines.speak(ctx, loaded)
		if err != nil {
			return PlannedScreen{}, err
		}
		stretch, err := spokenLines.stretchOver(spoken)
		if err != nil {
			return PlannedScreen{}, err
		}
		sounds, err := spokenLines.soundsOver(ctx, spoken)
		if err != nil {
			return PlannedScreen{}, err
		}
		plannedScreen.ScreenPlay.Stretches = append(plannedScreen.ScreenPlay.Stretches, stretch)
		voice := Cue{Clip: spoken.Clip, Volume: loaded.Voices[spokenLines.joinedText.Voice].Loudness()}
		plannedScreen.Heard = append(plannedScreen.Heard, Heard{Voice: voice, Sounds: sounds})
	}
	return plannedScreen, nil
}

func synthesizeSound(ctx context.Context, name string) (sound.Clip, error) {
	declared := ioc.GetProvided[script.Script](ctx).Sounds[name]
	clip, err := ioc.GetProvided[sound.Synthesizer](ctx).SynthesizeSound(ctx, declared)
	return clip, fault.Wrapf(err, "sounds.%s", name)
}

func synthesizeActionSounds(ctx context.Context, lines []_Line) (map[string]sound.Clip, error) {
	actionClips := map[string]sound.Clip{}
	for _, line := range lines {
		for _, action := range line.stepPlay.Actions {
			if action.Sound == nil {
				continue
			}
			clip, err := synthesizeSound(ctx, action.Sound.Sound)
			if err != nil {
				return nil, err
			}
			actionClips[action.Sound.Sound] = clip
		}
	}
	return actionClips, nil
}

func planBed(ctx context.Context, screen script.Screen) (*Bed, error) {
	background := backgroundOf(screen)
	if background == nil {
		return nil, nil
	}
	clip, err := synthesizeSound(ctx, background.Sound)
	if err != nil {
		return nil, err
	}
	loop := ioc.GetProvided[script.Script](ctx).Sounds[background.Sound].Loop
	return &Bed{Cue: Cue{Clip: clip, Volume: background.Loudness()}, Loop: loop, Fade: background.Fade}, nil
}

func backgroundOf(screen script.Screen) *script.Background {
	if screen.Template != nil {
		return screen.Template.Background
	}
	return screen.Browser.Background
}

func (spokenLines _SpokenLines) soundsOver(ctx context.Context, spoken speech.Spoken) ([]PlacedCue, error) {
	var sounds []PlacedCue
	for index, line := range spokenLines.lines {
		for _, soundMark := range line.soundMarks {
			clip, err := synthesizeSound(ctx, soundMark.Sound)
			if err != nil {
				return nil, err
			}
			placed := PlacedCue{Cue: cueOf(clip, soundMark.SoundCue)}
			if spokenLines.joinedText.Text != "" {
				placed.At = spoken.TimeAt(spokenLines.joinedText.Says[index], soundMark.Offset)
			}
			sounds = append(sounds, placed)
		}
	}
	return sounds, nil
}

type _SpokenLines struct {
	joinedText speech.JoinedText
	lines      []_Line
}

func groupBySpokenText(lines []_Line) []_SpokenLines {
	says := make([]speech.Say, len(lines))
	for index, line := range lines {
		says[index] = line.say
	}
	joinedTexts := speech.Join(says)
	var groups []_SpokenLines
	for index, line := range lines {
		switch {
		case line.say.Text == "":
			groups = append(groups, _SpokenLines{lines: []_Line{line}})
		case len(joinedTexts) > 0 && joinedTexts[0].Says[0].Index == index:
			spokenLines := _SpokenLines{joinedText: joinedTexts[0]}
			for _, joinedSay := range joinedTexts[0].Says {
				spokenLines.lines = append(spokenLines.lines, lines[joinedSay.Index])
			}
			groups = append(groups, spokenLines)
			joinedTexts = joinedTexts[1:]
		}
	}
	return groups
}

func (spokenLines _SpokenLines) speak(ctx context.Context, loaded script.Script) (speech.Spoken, error) {
	if spokenLines.joinedText.Text == "" {
		return speech.Spoken{}, nil
	}
	voice := loaded.Voices[spokenLines.joinedText.Voice]
	return ioc.GetProvided[speech.VoiceSynthesizer](ctx).SynthesizeVoice(ctx, voice, spokenLines.joinedText.Text)
}

func (spokenLines _SpokenLines) stretchOver(spoken speech.Spoken) (Stretch, error) {
	lines := spokenLines.lines
	stretch := Stretch{Length: spoken.Length, Linger: lines[len(lines)-1].linger}
	for index, line := range lines {
		stepPlay := line.stepPlay
		if spokenLines.joinedText.Text != "" {
			joinedSay := spokenLines.joinedText.Says[index]
			stepPlay.At = spoken.TimeAt(joinedSay, 0)
			stepPlay.Actions = line.actionsInTimeWith(spoken, joinedSay)
		}
		stretch.Steps = append(stretch.Steps, stepPlay)
	}
	for index, line := range lines[:len(lines)-1] {
		actionsLength := lengthOf(stretch.Steps[index].Actions)
		if untilNextStep := stretch.Steps[index+1].At - stretch.Steps[index].At; actionsLength > untilNextStep {
			return Stretch{}, fault.Errorf("%s: its actions take %s but the next step starts %s after it; give it a linger or fewer actions", line.place, actionsLength, untilNextStep)
		}
	}
	return stretch, nil
}

func (line _Line) actionsInTimeWith(spoken speech.Spoken, joinedSay speech.JoinedSay) []script.Action {
	stepStarts := spoken.TimeAt(joinedSay, 0)
	var lettersSaidAt []time.Duration
	for _, offset := range script.LettersSaid(line.say.Text) {
		lettersSaidAt = append(lettersSaidAt, spoken.TimeAt(joinedSay, offset)-stepStarts)
	}
	var actions []script.Action
	for _, action := range line.stepPlay.Actions {
		actions = append(actions, action.InTimeWith(lettersSaidAt))
	}
	return actions
}

func lengthOf(actions []script.Action) time.Duration {
	var length time.Duration
	for _, action := range actions {
		actLength, _ := action.Act().Length()
		length += actLength
	}
	return length
}
