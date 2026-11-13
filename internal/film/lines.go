package film

import (
	"fmt"
	"maps"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/speech"
)

type _Line struct {
	place      string
	say        speech.Say
	soundMarks []script.SoundMark
	linger     time.Duration
	stepPlay   StepPlay
}

type _LineReader struct {
	script script.Script
}

func (lineReader _LineReader) readScreen(screen script.Screen) ([]_Line, error) {
	if screen.Template != nil {
		return lineReader.readTemplate("template", screen.Template.TemplateWithSteps)
	}
	return lineReader.readBrowser(*screen.Browser)
}

func (lineReader _LineReader) readTemplate(place string, used script.TemplateWithSteps) ([]_Line, error) {
	shown := TemplateChange{Arguments: maps.Clone(used.Arguments)}
	if states := lineReader.script.Templates[used.Name].States; len(states) > 0 {
		shown.State = states[0]
	}
	var lines []_Line
	for index, step := range used.Steps {
		shown = shown.changedBy(step)
		change := shown
		saidStep := _SaidStep{place: fmt.Sprintf("%s.steps[%d]", place, index), say: step.Say, voice: step.Voice, linger: time.Duration(step.Linger)}
		stepLines, err := lineReader.linesOf(saidStep, StepPlay{TemplateChange: &change})
		if err != nil {
			return nil, err
		}
		lines = append(lines, stepLines...)
	}
	return lines, nil
}

type _SaidStep struct {
	place  string
	say    string
	voice  string
	linger time.Duration
}

func (lineReader _LineReader) linesOf(saidStep _SaidStep, stepPlay StepPlay) ([]_Line, error) {
	said, err := script.ReadSay(saidStep.say)
	if err != nil {
		return nil, fault.Wrapf(err, "%s.say", saidStep.place)
	}
	stepPlay.Caption = speech.Caption(said.Text())
	var lines []_Line
	for index, part := range said.Parts {
		line := _Line{
			place:      saidStep.place,
			say:        speech.Say{Text: part.Text, Voice: lineReader.voiceOf(saidStep.voice)},
			soundMarks: part.SoundMarks,
			stepPlay:   stepPlay,
		}
		if waited, waits := part.WaitedSound(); waits {
			line.say.SplitsAfter = true
			line.linger = time.Duration(lineReader.script.Sounds[waited.Sound].Duration)
		}
		if index > 0 {
			line.stepPlay.Continues = true
			line.stepPlay.Actions = nil
		}
		lines = append(lines, line)
	}
	last := &lines[len(lines)-1]
	last.linger += saidStep.linger
	last.say.SplitsAfter = last.say.SplitsAfter || saidStep.linger > 0
	return lines, nil
}

func (shown TemplateChange) changedBy(step script.TemplateStep) TemplateChange {
	changed := TemplateChange{Arguments: maps.Clone(shown.Arguments), State: shown.State}
	if changed.Arguments == nil {
		changed.Arguments = map[string]any{}
	}
	maps.Copy(changed.Arguments, step.Arguments)
	if step.State != "" {
		changed.State = step.State
	}
	return changed
}

func (lineReader _LineReader) readBrowser(browser script.Browser) ([]_Line, error) {
	var lines []_Line
	for index, step := range browser.Steps {
		stepLines, err := lineReader.readBrowserStep(index, step)
		if err != nil {
			return nil, err
		}
		lines = append(lines, stepLines...)
	}
	return lines, nil
}

func (lineReader _LineReader) readBrowserStep(index int, step script.BrowserStep) ([]_Line, error) {
	place := fmt.Sprintf("browser.steps[%d]", index)
	if step.Inlay != nil {
		return lineReader.readInlay(index, *step.Inlay)
	}
	saidStep := _SaidStep{place: place, say: step.Say, voice: step.Voice, linger: time.Duration(step.Linger)}
	lines, err := lineReader.linesOf(saidStep, StepPlay{Actions: step.Actions})
	if err != nil {
		return nil, err
	}
	last := &lines[len(lines)-1]
	for _, action := range step.Actions {
		_, isKnown := action.Act().Length()
		last.say.SplitsAfter = last.say.SplitsAfter || !isKnown
	}
	return lines, nil
}

func (lineReader _LineReader) readInlay(step int, inlay script.Inlay) ([]_Line, error) {
	lines, err := lineReader.readTemplate(fmt.Sprintf("browser.steps[%d].inlay.template", step), inlay.Template)
	for index := range lines {
		stepPlay := &lines[index].stepPlay
		stepPlay.InlayPlay = &InlayPlay{Step: step, Inlay: inlay, TemplateChange: *stepPlay.TemplateChange}
		stepPlay.TemplateChange = nil
	}
	return lines, err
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
