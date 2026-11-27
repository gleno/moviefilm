package script

import (
	"hash/fnv"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/gleno/jaml"
)

const (
	typedCharacterLength = 80 * time.Millisecond
	typedCharacterSwing  = 30 * time.Millisecond
	quickestKeystroke    = 50 * time.Millisecond
	voicePause           = 250 * time.Millisecond
	restAfterWord        = 70 * time.Millisecond
	restAfterPhrase      = 220 * time.Millisecond
	phraseEnds           = ",.;:!?"
	clickLength          = 150 * time.Millisecond
	keyLength            = 80 * time.Millisecond
	scrollLength         = 400 * time.Millisecond
)

type Act interface {
	Length() (time.Duration, bool)
	SoundsAt() []time.Duration
	PerformWith(hands Hands, pace Pace) error
}

func onceAsItStarts() []time.Duration { return []time.Duration{0} }

type Keystroke struct {
	Character rune
	Lasts     time.Duration
}

type Hands interface {
	UpdateLayer(update LayerUpdate, over time.Duration) error
	Click(selector string) error
	Type(keystrokes []Keystroke) error
	Press(key string) error
	ScrollTo(selector string) error
	Open(address string, ready *jaml.Expression) error
	Rest(length time.Duration) error
	AwaitReady(ready *jaml.Expression) error
}

type Pace int

const (
	InTime Pace = iota
	Hurried
)

func (pace Pace) Of(length time.Duration) time.Duration {
	if pace == Hurried {
		return 0
	}
	return length
}

type UpdateLayerAct struct {
	Update LayerUpdate
}

func (updateLayer UpdateLayerAct) Length() (time.Duration, bool) {
	if updateLayer.Update.Until != "" {
		return 0, false
	}
	return time.Duration(updateLayer.Update.Over), true
}

func (UpdateLayerAct) SoundsAt() []time.Duration { return nil }

func (updateLayer UpdateLayerAct) PerformWith(hands Hands, pace Pace) error {
	return hands.UpdateLayer(updateLayer.Update, pace.Of(time.Duration(updateLayer.Update.Over)))
}

type ClickOn struct{ Selector string }

func (clickOn ClickOn) Length() (time.Duration, bool) { return clickLength, true }

func (ClickOn) SoundsAt() []time.Duration { return onceAsItStarts() }

func (clickOn ClickOn) PerformWith(hands Hands, _ Pace) error { return hands.Click(clickOn.Selector) }

type TypeText struct {
	After      time.Duration
	Keystrokes []Keystroke
}

func TypeByHand(text string) TypeText {
	seed := fnv.New64a()
	seed.Write([]byte(text))
	hand := rand.New(rand.NewPCG(seed.Sum64(), 0))
	var typeText TypeText
	for _, character := range text {
		swing := time.Duration(hand.Int64N(int64(2*typedCharacterSwing/time.Millisecond)+1))*time.Millisecond - typedCharacterSwing
		typeText.Keystrokes = append(typeText.Keystrokes, Keystroke{Character: character, Lasts: typedCharacterLength + swing + restAfter(character)})
	}
	return typeText
}

func TypeAloud(text string, lettersSaidAt []time.Duration) TypeText {
	typed := []rune(text)
	if len(typed) == 0 || len(lettersSaidAt) == 0 {
		return TypeByHand(text)
	}
	due := dueWithTheVoice(typed, lettersSaidAt)
	struckAt := max(due[0], 0)
	typeText := TypeText{After: struckAt}
	for key, character := range typed {
		lasts := typedCharacterLength
		if key+1 < len(typed) {
			next := max(due[key+1], struckAt+quickestKeystroke)
			lasts, struckAt = next-struckAt, next
		}
		typeText.Keystrokes = append(typeText.Keystrokes, Keystroke{Character: character, Lasts: lasts})
	}
	return typeText
}

func dueWithTheVoice(typed []rune, lettersSaidAt []time.Duration) []time.Duration {
	lettered := letteredKeysOf(typed)
	due := make([]time.Duration, len(typed))
	for rank, key := range lettered {
		due[key] = saidAtShareOf(lettersSaidAt, rank, len(lettered)-1)
	}
	first, last := lettered[0], lettered[len(lettered)-1]
	for key := range typed {
		switch {
		case key < first:
			due[key] = due[first] - time.Duration(first-key)*typedCharacterLength
		case key > last:
			due[key] = due[last] + time.Duration(key-last)*typedCharacterLength
		}
	}
	for index := 1; index < len(lettered); index++ {
		before, after := lettered[index-1], lettered[index]
		for key := before + 1; key < after; key++ {
			evenlyBetween := due[before] + (due[after]-due[before])*time.Duration(key-before)/time.Duration(after-before)
			due[key] = min(evenlyBetween, due[before]+time.Duration(key-before)*typedCharacterLength)
		}
	}
	return due
}

func letteredKeysOf(typed []rune) []int {
	var lettered, every []int
	for key, character := range typed {
		every = append(every, key)
		if unicode.IsLetter(character) || unicode.IsDigit(character) {
			lettered = append(lettered, key)
		}
	}
	if len(lettered) == 0 {
		return every
	}
	return lettered
}

func saidAtShareOf(lettersSaidAt []time.Duration, share int, whole int) time.Duration {
	lastSaid := len(lettersSaidAt) - 1
	if whole == 0 {
		return lettersSaidAt[0]
	}
	before := share * lastSaid / whole
	if before == lastSaid {
		return lettersSaidAt[lastSaid]
	}
	untilNext, part := lettersSaidAt[before+1]-lettersSaidAt[before], share*lastSaid%whole
	switch {
	case untilNext <= voicePause:
		return lettersSaidAt[before] + untilNext*time.Duration(part)/time.Duration(whole)
	case 2*part >= whole:
		return lettersSaidAt[before+1]
	}
	return lettersSaidAt[before]
}

func (typeText TypeText) Length() (time.Duration, bool) {
	length := typeText.After
	for _, keystroke := range typeText.Keystrokes {
		length += keystroke.Lasts
	}
	return length, true
}

func (typeText TypeText) SoundsAt() []time.Duration {
	var struckAt []time.Duration
	length := typeText.After
	for _, keystroke := range typeText.Keystrokes {
		struckAt = append(struckAt, length)
		length += keystroke.Lasts
	}
	return struckAt
}

func (typeText TypeText) PerformWith(hands Hands, pace Pace) error {
	if err := hands.Rest(pace.Of(typeText.After)); err != nil {
		return err
	}
	keystrokes := slices.Clone(typeText.Keystrokes)
	for index := range keystrokes {
		keystrokes[index].Lasts = pace.Of(keystrokes[index].Lasts)
	}
	return hands.Type(keystrokes)
}

func restAfter(character rune) time.Duration {
	switch {
	case strings.ContainsRune(phraseEnds, character):
		return restAfterPhrase
	case unicode.IsSpace(character):
		return restAfterWord
	}
	return 0
}

type PressKey struct{ Key string }

func (pressKey PressKey) Length() (time.Duration, bool) { return keyLength, true }

func (PressKey) SoundsAt() []time.Duration { return onceAsItStarts() }

func (pressKey PressKey) PerformWith(hands Hands, _ Pace) error { return hands.Press(pressKey.Key) }

type ScrollTo struct{ Selector string }

func (scrollTo ScrollTo) Length() (time.Duration, bool) { return scrollLength, true }

func (ScrollTo) SoundsAt() []time.Duration { return onceAsItStarts() }

func (scrollTo ScrollTo) PerformWith(hands Hands, _ Pace) error {
	return hands.ScrollTo(scrollTo.Selector)
}

type Wait struct {
	Duration Duration         `json:"duration"`
	Cue      string           `json:"cue"`
	Ready    *jaml.Expression `json:"ready"`

	boundCue bool
}

func (wait Wait) BoundCue() bool { return wait.boundCue }

func (wait Wait) Length() (time.Duration, bool) {
	if wait.Ready != nil {
		return time.Duration(wait.Duration), false
	}
	if wait.Cue != "" && !wait.boundCue {
		return 0, false
	}
	return time.Duration(wait.Duration), true
}

func (Wait) SoundsAt() []time.Duration { return nil }

func (wait Wait) PerformWith(hands Hands, pace Pace) error {
	if err := hands.Rest(pace.Of(time.Duration(wait.Duration))); err != nil {
		return err
	}
	if wait.Ready == nil {
		return nil
	}
	return hands.AwaitReady(wait.Ready)
}

type OpenPage struct {
	Url   string
	Ready *jaml.Expression
}

func (openPage OpenPage) Length() (time.Duration, bool) { return 0, openPage.Ready == nil }

func (OpenPage) SoundsAt() []time.Duration { return nil }

func (openPage OpenPage) PerformWith(hands Hands, _ Pace) error {
	return hands.Open(openPage.Url, openPage.Ready)
}
