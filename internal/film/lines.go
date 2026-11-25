package film

import (
	"fmt"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/speech"
)

type _Line struct {
	place       string
	say         speech.Say
	soundMarks  []script.SoundMark
	linger      time.Duration
	instant     bool
	splitsAfter bool
	stepPlay    StepPlay
}

type _LineReader struct {
	script script.Script
}

func (lineReader _LineReader) readScene(scene script.Scene) ([]_Line, error) {
	if len(scene.Steps) == 0 {
		return []_Line{{place: "steps", stepPlay: StepPlay{Instant: true}}}, nil
	}
	var lines []_Line
	for index, step := range scene.Steps {
		stepLines, err := lineReader.readStep(fmt.Sprintf("steps[%d]", index), step)
		if err != nil {
			return nil, err
		}
		lines = append(lines, stepLines...)
	}
	return lines, nil
}

func (lineReader _LineReader) readStep(place string, step script.Step) ([]_Line, error) {
	switch {
	case step.Anchor != nil:
		return []_Line{{
			place:    place,
			instant:  true,
			stepPlay: StepPlay{Anchor: *step.Anchor, Instant: true, Step: step},
		}}, nil

	case step.Layer != nil:
		isInstant := step.Layer.Over == 0
		return []_Line{{
			place:    place,
			instant:  isInstant,
			stepPlay: StepPlay{Instant: isInstant, Step: step},
		}}, nil

	case step.Play != nil:
		if !step.Play.Wait {
			return []_Line{{
				place:    place,
				instant:  true,
				stepPlay: StepPlay{Instant: true, Step: step},
			}}, nil
		}
		return []_Line{{
			place:       place,
			linger:      time.Duration(lineReader.script.Sounds[step.Play.Sound].Duration),
			splitsAfter: true,
			stepPlay:    StepPlay{Step: step},
		}}, nil

	case step.Say != nil:
		return lineReader.linesOfSay(place, *step.Say, nil)

	case step.Parallel != nil:
		return lineReader.readParallel(place, step)

	case step.Wait != nil:
		var linger time.Duration
		if resolved := step.ResolvedWait(); resolved != nil {
			linger = time.Duration(resolved.Duration)
		}
		return []_Line{{
			place:       place,
			linger:      linger,
			splitsAfter: true,
			stepPlay:    StepPlay{Step: step.ReadyOnly()},
		}}, nil

	default:
		return []_Line{{
			place:       place,
			splitsAfter: true,
			stepPlay:    StepPlay{Step: step},
		}}, nil
	}
}

func (lineReader _LineReader) readParallel(place string, step script.Step) ([]_Line, error) {
	var speakingBranch *script.Branch
	var otherBranches []script.Branch
	for _, branch := range step.Parallel {
		if branchSpeaks(branch) {
			copyBranch := branch
			speakingBranch = &copyBranch
		} else {
			otherBranches = append(otherBranches, branch)
		}
	}
	if speakingBranch == nil {
		return []_Line{{
			place:       place,
			splitsAfter: true,
			stepPlay:    StepPlay{Step: step, Branches: otherBranches},
		}}, nil
	}
	sayStep, leadSteps, tailSteps := splitSpeakingBranch(*speakingBranch)
	var lines []_Line
	for index, lead := range leadSteps {
		leadLines, err := lineReader.readStep(fmt.Sprintf("%s.lead[%d]", place, index), lead)
		if err != nil {
			return nil, err
		}
		lines = append(lines, leadLines...)
	}
	sayLines, err := lineReader.linesOfSay(place, sayStep, otherBranches)
	if err != nil {
		return nil, err
	}
	if !allBranchesKnown(otherBranches) {
		last := &sayLines[len(sayLines)-1]
		last.say.SplitsAfter = true
		last.splitsAfter = true
	}
	lines = append(lines, sayLines...)
	for index, tail := range tailSteps {
		tailLines, err := lineReader.readStep(fmt.Sprintf("%s.tail[%d]", place, index), tail)
		if err != nil {
			return nil, err
		}
		lines = append(lines, tailLines...)
	}
	return lines, nil
}

func branchSpeaks(branch script.Branch) bool {
	for _, step := range branch.Steps {
		if step.Say != nil {
			return true
		}
	}
	return false
}

func splitSpeakingBranch(branch script.Branch) (script.SayStep, []script.Step, []script.Step) {
	for index, step := range branch.Steps {
		if step.Say != nil {
			return *step.Say, branch.Steps[:index], branch.Steps[index+1:]
		}
	}
	return script.SayStep{}, branch.Steps, nil
}

func allBranchesKnown(branches []script.Branch) bool {
	for _, branch := range branches {
		for _, step := range branch.Steps {
			if step.Act() != nil {
				if _, isKnown := step.Act().Length(); !isKnown {
					return false
				}
			}
		}
	}
	return true
}

func (lineReader _LineReader) linesOfSay(place string, sayStep script.SayStep, branches []script.Branch) ([]_Line, error) {
	said, err := script.ReadSay(sayStep.Text)
	if err != nil {
		return nil, fault.Wrapf(err, "%s.say", place)
	}
	caption := speech.Caption(said.Text())
	var lines []_Line
	for index, part := range said.Parts {
		stepPlay := StepPlay{
			Speaks:    true,
			Caption:   caption,
			Continues: index > 0,
		}
		if index == 0 {
			stepPlay.Branches = branches
		}
		line := _Line{
			place:      place,
			say:        speech.Say{Text: part.Text, Voice: lineReader.voiceOf(sayStep.Voice)},
			soundMarks: part.SoundMarks,
			stepPlay:   stepPlay,
		}
		if waited, waits := part.WaitedSound(); waits {
			line.say.SplitsAfter = true
			line.splitsAfter = true
			line.linger = time.Duration(lineReader.script.Sounds[waited.Sound].Duration)
		}
		lines = append(lines, line)
	}
	return lines, nil
}

func (lineReader _LineReader) voiceOf(named string) string {
	if named != "" {
		return named
	}
	for name, voice := range lineReader.script.Voices {
		if voice.Default {
			return name
		}
	}
	return ""
}
