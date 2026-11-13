package speech

import (
	"reflect"
	"testing"
	"time"
)

func TestSaysOfOneVoiceGoToTheVoiceAsOneText(test *testing.T) {
	joinedTexts := Join([]Say{
		{Text: "[excited] Tere! See on katse.", Voice: "mascot"},
		{Text: "Ametnik kirjutab oma idee.", Voice: "mascot"},
	})

	expected := []JoinedText{{
		Voice: "mascot",
		Text:  "[excited] Tere! See on katse. Ametnik kirjutab oma idee.",
		Says:  []JoinedSay{{Index: 0, Offset: 0}, {Index: 1, Offset: 30}},
	}}
	if !reflect.DeepEqual(joinedTexts, expected) {
		test.Errorf("got %+v", joinedTexts)
	}
}

func TestASayThatSplitsStartsANewTextAfterIt(test *testing.T) {
	joinedTexts := Join([]Say{
		{Text: "One.", Voice: "mascot"},
		{Text: "Two.", Voice: "mascot", SplitsAfter: true},
		{Text: "Three.", Voice: "mascot"},
	})

	expected := []JoinedText{
		{Voice: "mascot", Text: "One. Two.", Says: []JoinedSay{{Index: 0, Offset: 0}, {Index: 1, Offset: 5}}},
		{Voice: "mascot", Text: "Three.", Says: []JoinedSay{{Index: 2, Offset: 0}}},
	}
	if !reflect.DeepEqual(joinedTexts, expected) {
		test.Errorf("got %+v", joinedTexts)
	}
}

func TestAChangeOfVoiceStartsANewText(test *testing.T) {
	joinedTexts := Join([]Say{
		{Text: "One.", Voice: "mascot"},
		{Text: "Two.", Voice: "bob"},
	})

	expected := []JoinedText{
		{Voice: "mascot", Text: "One.", Says: []JoinedSay{{Index: 0, Offset: 0}}},
		{Voice: "bob", Text: "Two.", Says: []JoinedSay{{Index: 1, Offset: 0}}},
	}
	if !reflect.DeepEqual(joinedTexts, expected) {
		test.Errorf("got %+v", joinedTexts)
	}
}

func TestASilentSayEndsTheTextAndIsInNone(test *testing.T) {
	joinedTexts := Join([]Say{
		{Text: "One.", Voice: "mascot"},
		{Text: "", Voice: "mascot"},
		{Text: "Three.", Voice: "mascot"},
	})

	expected := []JoinedText{
		{Voice: "mascot", Text: "One.", Says: []JoinedSay{{Index: 0, Offset: 0}}},
		{Voice: "mascot", Text: "Three.", Says: []JoinedSay{{Index: 2, Offset: 0}}},
	}
	if !reflect.DeepEqual(joinedTexts, expected) {
		test.Errorf("got %+v", joinedTexts)
	}
}

func TestOffsetsCountCharactersNotBytes(test *testing.T) {
	joinedTexts := Join([]Say{
		{Text: "Mõõdame mõju.", Voice: "mascot"},
		{Text: "Küsime.", Voice: "mascot"},
	})

	if offset := joinedTexts[0].Says[1].Offset; offset != 14 {
		test.Errorf("the second say starts at character %d", offset)
	}
}

func TestASayStartsWhenItsFirstCharacterIsSpoken(test *testing.T) {
	joinedText := Join([]Say{{Text: "Ab.", Voice: "mascot"}, {Text: "Cd.", Voice: "mascot"}})[0]
	spoken := Spoken{CharacterStarts: []time.Duration{0, 100, 200, 300, 400, 500, 600}}

	if start := spoken.TimeAt(joinedText.Says[1], 0); start != 400 {
		test.Errorf("the second say starts at %d", start)
	}
}

func TestCaptionsDropTheTagsMeantForTheVoice(test *testing.T) {
	for say, expected := range map[string]string{
		"[excited] Tere! See on katse.": "Tere! See on katse.",
		"Tere [laughs] jälle.":          "Tere jälle.",
		"Ilma märgisteta.":              "Ilma märgisteta.",
		"Lõpus on märgis. [sighs]":      "Lõpus on märgis.",
	} {
		if caption := Caption(say); caption != expected {
			test.Errorf("%q became %q", say, caption)
		}
	}
}

func TestASayWithoutALetterOrDigitHasNoCaption(test *testing.T) {
	for _, say := range []string{"[grunts] ...", "[sighs]", "... !"} {
		if caption := Caption(say); caption != "" {
			test.Errorf("%q is captioned %q", say, caption)
		}
	}
	if caption := Caption("[counts] 3..."); caption != "3..." {
		test.Errorf("a say of digits is captioned %q", caption)
	}
}

func TestAPlaceInsideASayIsTimedByTheCharacterThere(test *testing.T) {
	spoken := Spoken{CharacterStarts: []time.Duration{0, 10, 20, 30, 40}, Length: 50}
	secondSay := JoinedSay{Index: 1, Offset: 2}

	if at := spoken.TimeAt(secondSay, 1); at != 30 {
		test.Errorf("one character into the say is at %d", at)
	}
	if at := spoken.TimeAt(secondSay, 3); at != 50 {
		test.Errorf("past the last character is at %d, not at the end of the speech", at)
	}
}
