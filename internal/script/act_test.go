package script

import (
	"strings"
	"testing"
	"time"

	"github.com/gleno/jaml"
)

type _RecordingHands struct {
	given    time.Duration
	awaited  bool
	gestures []string
	struck   []Keystroke
}

func (hands *_RecordingHands) Point(selector string, glide time.Duration) error {
	hands.given += glide
	hands.gestures = append(hands.gestures, "point "+selector)
	return nil
}

func (hands *_RecordingHands) HidePointer() error {
	hands.gestures = append(hands.gestures, "hide the pointer")
	return nil
}

func (hands *_RecordingHands) Click(selector string) error {
	hands.gestures = append(hands.gestures, "click "+selector)
	return nil
}

func (hands *_RecordingHands) Type(keystrokes []Keystroke) error {
	var typed []rune
	for _, keystroke := range keystrokes {
		hands.given += keystroke.Lasts
		typed = append(typed, keystroke.Character)
	}
	hands.struck = append(hands.struck, keystrokes...)
	hands.gestures = append(hands.gestures, "type "+string(typed))
	return nil
}

func (hands *_RecordingHands) Press(key string) error {
	hands.gestures = append(hands.gestures, "press "+key)
	return nil
}

func (hands *_RecordingHands) ScrollTo(selector string) error {
	hands.gestures = append(hands.gestures, "scroll to "+selector)
	return nil
}

func (hands *_RecordingHands) GoTo(address string) error {
	hands.gestures = append(hands.gestures, "go to "+address)
	return nil
}

func (hands *_RecordingHands) Rest(length time.Duration) error {
	hands.given += length
	return nil
}

func (hands *_RecordingHands) AwaitReady(*jaml.Expression) error {
	hands.awaited = true
	hands.gestures = append(hands.gestures, "await ready")
	return nil
}

func everyActOf(test *testing.T, loaded Script) []Act {
	test.Helper()
	var acts []Act
	for _, screen := range loaded.Moviefilm.Screens {
		if screen.Browser == nil {
			continue
		}
		for _, step := range screen.Browser.Steps {
			for _, action := range step.Actions {
				if action.Act() == nil {
					test.Fatalf("a loaded action was read as nothing: %+v", action)
				}
				acts = append(acts, action.Act())
			}
		}
	}
	return acts
}

func TestEveryActionIsReadAsTheGestureItWrites(test *testing.T) {
	loaded := mustLoadScript(test, minimalScript)

	hands := &_RecordingHands{}
	for _, act := range everyActOf(test, loaded) {
		if err := act.PerformWith(hands, InTime); err != nil {
			test.Fatal(err)
		}
	}

	want := []string{
		"point [data-testid=idea-input]", "click [data-testid=idea-input]", "type We extend parental leave.", "press Enter",
		"await ready", "hide the pointer", "go to http://localhost:8080/ideas",
	}
	if len(hands.gestures) != len(want) {
		test.Fatalf("the gestures are %q", hands.gestures)
	}
	for index := range want {
		if hands.gestures[index] != want[index] {
			test.Errorf("gesture %d is %q, not %q", index, hands.gestures[index], want[index])
		}
	}
}

func TestAnActionPerformedInTimeTakesNoLongerThanItIsPlannedFor(test *testing.T) {
	loaded := mustLoadScript(test, minimalScript)

	for _, act := range everyActOf(test, loaded) {
		hands := &_RecordingHands{}
		if err := act.PerformWith(hands, InTime); err != nil {
			test.Fatal(err)
		}
		length, isKnown := act.Length()
		if hands.given > length {
			test.Errorf("%+v is planned for %s but given %s on stage", act, length, hands.given)
		}
		if isKnown == hands.awaited {
			test.Errorf("%+v is planned as known %v but awaits ready %v", act, isKnown, hands.awaited)
		}
	}
}

func TestAHurriedActionTakesNoTimeButStillAwaitsWhatItWaitsFor(test *testing.T) {
	loaded := mustLoadScript(test, minimalScript)

	for _, act := range everyActOf(test, loaded) {
		hands := &_RecordingHands{}
		if err := act.PerformWith(hands, Hurried); err != nil {
			test.Fatal(err)
		}
		_, isKnown := act.Length()
		if hands.given != 0 || isKnown == hands.awaited {
			test.Errorf("hurried, %+v was given %s and awaited ready %v", act, hands.given, hands.awaited)
		}
	}
}

func TestOneActionCanBeReadOnItsOwnInTheWordsOfTheScript(test *testing.T) {
	script := mustLoadScript(test, minimalScript)

	click, err := script.ReadAct(test.Context(), `{emit: {event: click, selector: "#go"}}`)
	if err != nil || click != (ClickOn{Selector: "#go"}) {
		test.Errorf("a written click was read as %#v, %v", click, err)
	}
	navigate, err := script.ReadAct(test.Context(), `{navigate: "${config.base + '/ideas'}"}`)
	if err != nil || navigate != (GoTo{Address: "http://localhost:8080/ideas"}) {
		test.Errorf("a written navigate that reads the config was read as %#v, %v", navigate, err)
	}
	for written, expectError := range map[string]string{
		`{emit: {event: hover, selector: "#go"}}`: `"hover" is not click, type, key or scroll`,
		`{pointer: {visible: false}, wait: 1s}`:   `declares pointer and wait; it declares exactly one`,
		`{emit: {event: click}, sound: boom}`:     `no sound named "boom"`,
		`{click: "#go"}`:                          `click: unknown key`,
		`[1, 2`:                                   `action`,
	} {
		if _, err := script.ReadAct(test.Context(), written); err == nil || !strings.Contains(err.Error(), expectError) {
			test.Errorf("%s: expected an error with %s, got %v", written, expectError, err)
		}
	}
}

func strikesOf(test *testing.T, typed TypeText) []Keystroke {
	test.Helper()
	hands := &_RecordingHands{}
	if err := typed.PerformWith(hands, InTime); err != nil {
		test.Fatal(err)
	}
	return hands.struck
}

func TestTypingHasTheUnevenBeatOfAHand(test *testing.T) {
	struck := strikesOf(test, TypeByHand("hedgehogs"))

	lengths := map[time.Duration]bool{}
	for _, keystroke := range struck {
		lengths[keystroke.Lasts] = true
		if keystroke.Lasts < 40*time.Millisecond || keystroke.Lasts > 130*time.Millisecond {
			test.Errorf("the key %q lasts %s, which no hand types a letter in", keystroke.Character, keystroke.Lasts)
		}
	}
	if len(struck) != 9 || len(lengths) < 6 {
		test.Errorf("nine letters were struck as %v: a hand does not keep so even a beat", struck)
	}
}

func TestAHandRestsAfterAWordAndLongerAfterAPhrase(test *testing.T) {
	struck := strikesOf(test, TypeByHand("so, an idea"))

	var slowestLetter time.Duration
	for _, keystroke := range struck {
		if keystroke.Character != ' ' && keystroke.Character != ',' {
			slowestLetter = max(slowestLetter, keystroke.Lasts)
		}
	}
	comma, afterTheComma, betweenWords := struck[2], struck[3], struck[6]
	if comma.Character != ',' || afterTheComma.Character != ' ' || betweenWords.Character != ' ' {
		test.Fatalf("the keys were struck as %v", struck)
	}
	if betweenWords.Lasts <= slowestLetter {
		test.Errorf("the space between two words lasts %s, no longer than a letter's %s", betweenWords.Lasts, slowestLetter)
	}
	if comma.Lasts <= betweenWords.Lasts {
		test.Errorf("the comma lasts %s, no longer than the %s between two words", comma.Lasts, betweenWords.Lasts)
	}
}

func TestTheSameTextIsTypedToTheSameBeatEveryTime(test *testing.T) {
	typed := TypeByHand("We extend parental leave.")

	first, again := strikesOf(test, typed), strikesOf(test, typed)

	for index := range first {
		if first[index] != again[index] {
			test.Fatalf("key %d was struck as %v and then as %v", index, first[index], again[index])
		}
	}
}

func TestTypingIsHeardOnEveryKeyAndAnyOtherActionOnceAsItStarts(test *testing.T) {
	typed := TypeByHand("siil")
	struck := strikesOf(test, typed)

	heard := typed.SoundsAt()

	if len(heard) != 4 || heard[0] != 0 {
		test.Fatalf("four keys are heard at %v", heard)
	}
	for key := 1; key < len(heard); key++ {
		if heard[key]-heard[key-1] != struck[key-1].Lasts {
			test.Errorf("key %d is heard %s after the key before it, which lasts %s", key, heard[key]-heard[key-1], struck[key-1].Lasts)
		}
	}
	for _, act := range []Act{ClickOn{Selector: "#go"}, PressKey{Key: "Enter"}, PointAt{Selector: "#go"}, Wait{}} {
		if once := act.SoundsAt(); len(once) != 1 || once[0] != 0 {
			test.Errorf("%+v is heard at %v, not once as it starts", act, once)
		}
	}
}

func milliseconds(written ...int) []time.Duration {
	var lengths []time.Duration
	for _, length := range written {
		lengths = append(lengths, time.Duration(length)*time.Millisecond)
	}
	return lengths
}

func expectStruckAt(test *testing.T, typed TypeText, want []time.Duration) {
	test.Helper()
	struckAt := typed.SoundsAt()
	if len(struckAt) != len(want) {
		test.Fatalf("the keys are struck at %v, not %v", struckAt, want)
	}
	for key := range want {
		if struckAt[key] != want[key] {
			test.Errorf("key %d is struck at %s, not %s: %v", key, struckAt[key], want[key], struckAt)
		}
	}
}

func TestTypingAloudStrikesEachLetterAsItIsSaid(test *testing.T) {
	typed := TypeAloud("siil", milliseconds(100, 220, 340, 580))

	expectStruckAt(test, typed, milliseconds(100, 220, 340, 580))
	hands := &_RecordingHands{}
	if err := typed.PerformWith(hands, InTime); err != nil {
		test.Fatal(err)
	}
	length, isKnown := typed.Length()
	if length != 660*time.Millisecond || !isKnown || hands.given != length {
		test.Errorf("the typing is planned for %s (known %v) and given %s on stage", length, isKnown, hands.given)
	}
	if len(hands.gestures) != 1 || hands.gestures[0] != "type siil" {
		test.Errorf("the gestures are %q", hands.gestures)
	}
}

func TestTypingAloudSpreadsItsLettersOverTheLettersSaid(test *testing.T) {
	expectStruckAt(test, TypeAloud("abcde", milliseconds(0, 200)), milliseconds(0, 50, 100, 150, 200))
	expectStruckAt(test, TypeAloud("ab", milliseconds(0, 100, 200, 300)), milliseconds(0, 300))
	expectStruckAt(test, TypeAloud("abc", milliseconds(0, 100, 500, 600, 1000)), milliseconds(0, 500, 1000))
}

func TestWhatIsNotALetterIsStruckBetweenTheLettersAroundIt(test *testing.T) {
	expectStruckAt(test, TypeAloud("a b.", milliseconds(0, 120)), milliseconds(0, 60, 120, 200))
	expectStruckAt(test, TypeAloud("...", milliseconds(100, 300)), milliseconds(100, 200, 300))
}

func TestNoKeyIsStruckInAPauseOfTheVoice(test *testing.T) {
	expectStruckAt(test, TypeAloud("abc", milliseconds(0, 100, 1000, 1100)), milliseconds(0, 1000, 1100))
	expectStruckAt(test, TypeAloud("abcd", milliseconds(0, 60, 1000, 1060, 1120)), milliseconds(0, 60, 1040, 1120))
	expectStruckAt(test, TypeAloud("abcd", milliseconds(0, 60, 120, 1000, 1060)), milliseconds(0, 80, 1000, 1060))
	expectStruckAt(test, TypeAloud("a b", milliseconds(0, 1000)), milliseconds(0, 80, 1000))
}

func TestKeysSaidTooCloseTogetherAreStruckOneAfterAnother(test *testing.T) {
	expectStruckAt(test, TypeAloud("abc", milliseconds(50)), milliseconds(50, 100, 150))
	expectStruckAt(test, TypeAloud("-ab", milliseconds(20, 400)), milliseconds(0, 50, 400))
}

func TestHurriedTypingAloudTakesNoTime(test *testing.T) {
	hands := &_RecordingHands{}

	if err := TypeAloud("siil", milliseconds(100, 220, 340, 580)).PerformWith(hands, Hurried); err != nil {
		test.Fatal(err)
	}

	if hands.given != 0 || len(hands.struck) != 4 {
		test.Errorf("hurried, the typing was given %s and struck %v", hands.given, hands.struck)
	}
}
