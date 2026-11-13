package stage

import (
	"strings"
	"testing"
	"time"

	"github.com/gleno/moviefilm/internal/script"
)

func TestTypingIntoAPageThatIsSlowToTakeEachLetterStillTakesAboutAsLongAsPlanned(test *testing.T) {
	opened := openStage(test, false)
	screenPlay := opened.plan(test, 2)
	screenPlay.From = screenPlay.End()
	for _, err := range opened.stage.Perform(opened.ctx, screenPlay) {
		if err != nil {
			test.Fatal(err)
		}
	}
	slowPage := strings.Replace(opened.loaded.Moviefilm.Screens[2].Browser.Start, "/type", "/slow", 1)
	for _, act := range []script.Act{script.GoTo{Address: slowPage}, script.ClickOn{Selector: "#name"}} {
		if err := opened.stage.Act(opened.ctx, act); err != nil {
			test.Fatal(err)
		}
	}
	text := strings.Repeat("hedgehogs ", 6)
	typed := script.TypeByHand(text)
	planned, _ := typed.Length()
	began := time.Now()

	if err := opened.stage.Act(opened.ctx, typed); err != nil {
		test.Fatal(err)
	}

	if took := time.Since(began); took < planned-100*time.Millisecond || took > planned+planned/4 {
		test.Errorf("typing planned for %s took %s", planned, took)
	}
	value, err := opened.stage.app().Locator("#name").InputValue()
	if err != nil || value != text {
		test.Errorf("the page holds %q, %v", value, err)
	}
}

func TestTypingThatSoundsIsHeardAsEachKeyIsStruck(test *testing.T) {
	filmed := mustPlayScreen(test, 11)

	heard := filmed.played.ActionSounds
	if len(heard) != 3 {
		test.Fatalf("three typed keys sounded as %+v", heard)
	}
	planned := script.TypeByHand("abc").SoundsAt()
	for key, actionSound := range heard {
		if actionSound.SoundCue != (script.SoundCue{Sound: "knock", Volume: 0.2}) {
			test.Errorf("key %d sounded as %+v", key, actionSound.SoundCue)
		}
		if since := actionSound.At - heard[0].At; since != planned[key] {
			test.Errorf("key %d sounded %s after the first, planned for %s", key, since, planned[key])
		}
	}
}

func TestATypingAloudIsHeardAsTheLettersOfItsStepAreSaid(test *testing.T) {
	filmed := mustPlayScreen(test, 12)

	heard := filmed.played.ActionSounds
	if len(heard) != 3 {
		test.Fatalf("three typed keys sounded as %+v", heard)
	}
	perCharacter := 60 * time.Millisecond
	stepStarted := filmed.played.StretchStarts[0] + 7*perCharacter
	for key, saidAt := range []time.Duration{0, 2 * perCharacter, 4 * perCharacter} {
		if since := heard[key].At - heard[0].At; since != saidAt {
			test.Errorf("key %d sounded %s after the first, but its letter is said %s after it", key, since, saidAt)
		}
		if late := heard[key].At - stepStarted - saidAt; late < 0 || late > 100*time.Millisecond {
			test.Errorf("key %d sounded %s after its letter was said", key, late)
		}
	}
}
