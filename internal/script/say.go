package script

import (
	"encoding/json/v2"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type SoundCue struct {
	Sound  string
	Volume float64
	Waits  bool
}

type SoundMark struct {
	SoundCue
	Offset int
}

type CueMark struct {
	Name   string
	Offset int
}

type Said struct {
	Parts []SaidPart
}

type SaidPart struct {
	Text       string
	SoundMarks []SoundMark
	CueMarks   []CueMark
}

const (
	soundName = `[A-Za-z0-9_-]+`
	waitWord  = "wait"
)

var (
	writtenInlineMark = regexp.MustCompile(`<(@[^>]*|` + soundName + `(?::[A-Za-z0-9.]+)*)>`)
	wholeSoundName    = regexp.MustCompile(`^` + soundName + `$`)
)

func ReadSay(say string) (Said, error) {
	var said Said
	var part SaidPart
	read := 0
	for _, mark := range writtenInlineMark.FindAllStringSubmatchIndex(say, -1) {
		inner := say[mark[2]:mark[3]]
		if strings.HasPrefix(inner, "@") {
			name := inner[1:]
			if !identifierPattern.MatchString(name) {
				return Said{}, fmt.Errorf("%s: cue name %q must start with a letter and use only letters, digits, - and _", say[mark[0]:mark[1]], name)
			}
			part.Text = continueSpokenText(part.Text, say[read:mark[0]])
			part.CueMarks = append(part.CueMarks, CueMark{Name: name, Offset: utf8.RuneCountInString(part.Text)})
			read = mark[1]
			continue
		}
		soundCue, err := ReadSoundCue(inner)
		if err != nil {
			return Said{}, fmt.Errorf("%s: %w", say[mark[0]:mark[1]], err)
		}
		part.Text = continueSpokenText(part.Text, say[read:mark[0]])
		part.SoundMarks = append(part.SoundMarks, SoundMark{SoundCue: soundCue, Offset: utf8.RuneCountInString(part.Text)})
		read = mark[1]
		if soundCue.Waits {
			said.Parts = append(said.Parts, part)
			part = SaidPart{}
		}
	}
	part.Text = continueSpokenText(part.Text, say[read:])
	if len(said.Parts) == 0 || part.Text != "" || len(part.SoundMarks) > 0 || len(part.CueMarks) > 0 {
		said.Parts = append(said.Parts, part)
	}
	return said, nil
}

func ReadSoundCue(written string) (SoundCue, error) {
	name, options, _ := strings.Cut(written, ":")
	if !wholeSoundName.MatchString(name) {
		return SoundCue{}, fmt.Errorf("%q is not the name of a sound", name)
	}
	soundCue := SoundCue{Sound: name, Volume: 1}
	if options == "" {
		return soundCue, nil
	}
	hasVolume := false
	for option := range strings.SplitSeq(options, ":") {
		volume, err := strconv.ParseFloat(option, 64)
		switch {
		case option == waitWord:
			soundCue.Waits = true
		case err != nil:
			return SoundCue{}, fmt.Errorf("%q is neither a volume nor %s", option, waitWord)
		case hasVolume:
			return SoundCue{}, fmt.Errorf("has two volumes")
		case math.IsNaN(volume) || math.IsInf(volume, 0) || volume <= 0 || volume > 1:
			return SoundCue{}, fmt.Errorf("a volume is above 0 and at most 1")
		default:
			soundCue.Volume, hasVolume = volume, true
		}
	}
	return soundCue, nil
}

func (soundCue *SoundCue) UnmarshalJSON(written []byte) error {
	var text string
	if err := json.Unmarshal(written, &text); err != nil {
		return errNotText
	}
	read, err := ReadSoundCue(text)
	if err != nil {
		return fmt.Errorf("%q: %w", text, err)
	}
	*soundCue = read
	return nil
}

var voiceTag = regexp.MustCompile(`\[[^\]]*\]`)

func LettersSaid(text string) []int {
	untagged := voiceTag.ReplaceAllStringFunc(text, func(tag string) string {
		return strings.Repeat(" ", utf8.RuneCountInString(tag))
	})
	var letters []int
	for offset, character := range []rune(untagged) {
		if unicode.IsLetter(character) || unicode.IsDigit(character) {
			letters = append(letters, offset)
		}
	}
	return letters
}

func (said Said) Text() string {
	text := ""
	for _, part := range said.Parts {
		text = continueSpokenText(text, part.Text)
	}
	return text
}

func (part SaidPart) WaitedSound() (SoundCue, bool) {
	if len(part.SoundMarks) == 0 {
		return SoundCue{}, false
	}
	last := part.SoundMarks[len(part.SoundMarks)-1].SoundCue
	return last, last.Waits
}

func continueSpokenText(spoken string, next string) string {
	spoken, next = strings.TrimRight(spoken, " "), strings.Trim(next, " ")
	if spoken == "" || next == "" || strings.ContainsRune(".,;:!?)", rune(next[0])) {
		return spoken + next
	}
	return spoken + " " + next
}
