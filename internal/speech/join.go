package speech

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Say struct {
	Text        string
	Voice       string
	SplitsAfter bool
}

type JoinedText struct {
	Voice string
	Text  string
	Says  []JoinedSay
}

type JoinedSay struct {
	Index  int
	Offset int
}

func Join(says []Say) []JoinedText {
	var joinedTexts []JoinedText
	continues := false
	for index, say := range says {
		if say.Text == "" {
			continues = false
			continue
		}
		if !continues || joinedTexts[len(joinedTexts)-1].Voice != say.Voice {
			joinedTexts = append(joinedTexts, JoinedText{Voice: say.Voice})
		}
		joinedTexts[len(joinedTexts)-1].add(index, say.Text)
		continues = !say.SplitsAfter
	}
	return joinedTexts
}

func (joinedText *JoinedText) add(index int, text string) {
	if joinedText.Text != "" {
		joinedText.Text += " "
	}
	joinedText.Says = append(joinedText.Says, JoinedSay{Index: index, Offset: utf8.RuneCountInString(joinedText.Text)})
	joinedText.Text += text
}

var voiceTagPattern = regexp.MustCompile(`\s*\[[^\]]*\]\s*`)

func Caption(say string) string {
	caption := strings.TrimSpace(voiceTagPattern.ReplaceAllString(say, " "))
	if !strings.ContainsFunc(caption, isLetterOrDigit) {
		return ""
	}
	return caption
}

func isLetterOrDigit(character rune) bool {
	return unicode.IsLetter(character) || unicode.IsDigit(character)
}
