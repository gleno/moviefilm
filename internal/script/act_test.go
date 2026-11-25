package script

import (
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

func (hands *_RecordingHands) UpdateLayer(update LayerUpdate, over time.Duration) error {
	hands.given += over
	hands.gestures = append(hands.gestures, "layer "+update.Name)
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

func (hands *_RecordingHands) Open(address string, ready *jaml.Expression) error {
	if ready != nil {
		hands.awaited = true
	}
	hands.gestures = append(hands.gestures, "open "+address)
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

func collectActs(steps []Step) []Act {
	var acts []Act
	for _, step := range steps {
		if step.Act() != nil {
			acts = append(acts, step.Act())
		}
		for _, branch := range step.Parallel {
			acts = append(acts, collectActs(branch.Steps)...)
		}
	}
	return acts
}

func TestEveryVnextActPerformsAndHurriesCleanly(test *testing.T) {
	loaded := mustLoadScript(test, minimalScript)
	var acts []Act
	for _, scene := range loaded.Moviefilm.Scenes {
		acts = append(acts, collectActs(scene.Steps)...)
	}
	if len(acts) == 0 {
		test.Fatalf("no acts collected")
	}

	inTime := &_RecordingHands{}
	hurried := &_RecordingHands{}
	for _, act := range acts {
		if err := act.PerformWith(inTime, InTime); err != nil {
			test.Fatal(err)
		}
		if err := act.PerformWith(hurried, Hurried); err != nil {
			test.Fatal(err)
		}
	}
	if inTime.given <= 0 {
		test.Fatalf("inTime gave no duration")
	}
	if hurried.given != 0 {
		test.Fatalf("hurried gave %s, want 0", hurried.given)
	}
	if !hurried.awaited {
		test.Fatalf("hurried must still await ready")
	}
}

func TestTypeAloudAlignsKeystrokesToSpokenLetters(test *testing.T) {
	letters := []time.Duration{
		100 * time.Millisecond,
		200 * time.Millisecond,
		300 * time.Millisecond,
		400 * time.Millisecond,
		500 * time.Millisecond,
	}
	typed := TypeAloud("Hello", letters)
	if typed.After != 100*time.Millisecond {
		test.Fatalf("after = %s", typed.After)
	}
	sounds := typed.SoundsAt()
	if len(sounds) != 5 || sounds[0] != 100*time.Millisecond || sounds[4] != 500*time.Millisecond {
		test.Fatalf("sounds = %v", sounds)
	}
}
