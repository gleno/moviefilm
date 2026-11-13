package film

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

const scriptHead = `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}
  bob: {provider: silent, model: none, id: none}
  mutter: {provider: silent, model: none, id: none, volume: 1.5}

sounds:
  bang:
    description: a short wooden knock
    duration: 1s
  music:
    description: calm acoustic guitar
    duration: 10s
    loop: true

templates:
  slide:
    jsx: slide.tsx
    args:
      title: string
      subtitle: string?
    states: [title, detail]
  callout:
    jsx: callout.tsx
    args:
      text: string

moviefilm:
  output: out/film.mp4
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: true, file: true}
  screens:
`

func provideScript(test *testing.T, screens string) context.Context {
	test.Helper()
	return provideWrittenScript(test, scriptHead+screens)
}

func provideWrittenScript(test *testing.T, written string) context.Context {
	test.Helper()
	directory := test.TempDir()
	for _, jsx := range []string{"slide.tsx", "callout.tsx"} {
		if err := os.WriteFile(filepath.Join(directory, jsx), []byte("export function Template() { return null }\n"), 0o644); err != nil {
			test.Fatal(err)
		}
	}
	path := filepath.Join(directory, "script.jaml")
	if err := os.WriteFile(path, []byte(written), 0o644); err != nil {
		test.Fatal(err)
	}
	loaded, err := script.Load(test.Context(), path)
	if err != nil {
		test.Fatal(err)
	}
	return ioc.WithProvided(context.Context(test.Context()), loaded, ioc.As[speech.VoiceSynthesizer](speech.Silent{}), ioc.As[sound.Synthesizer](sound.Silent{}))
}

func planFirstScreen(test *testing.T, screens string) (PlannedScreen, error) {
	test.Helper()
	ctx := provideScript(test, screens)
	return PlanScreen(ctx, ioc.GetProvided[script.Script](ctx).Moviefilm.Screens[0])
}

func mustPlanScreens(test *testing.T, screens string) []PlannedScreen {
	test.Helper()
	plannedScreens, err := Plan(provideScript(test, screens))
	if err != nil {
		test.Fatal(err)
	}
	return plannedScreens
}

func mustPlanFirstScreen(test *testing.T, screens string) PlannedScreen {
	test.Helper()
	plannedScreen, err := planFirstScreen(test, screens)
	if err != nil {
		test.Fatal(err)
	}
	return plannedScreen
}

const perCharacter = 60 * time.Millisecond

func TestSaysBetweenLingersShareOneStretchAndStartOnTheirFirstWord(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "One."
          - say: "[calm] Two."
            linger: 2s
          - say: "Three."
`)

	stretches := plannedScreen.ScreenPlay.Stretches
	if len(stretches) != 2 || len(stretches[0].Steps) != 2 || len(stretches[1].Steps) != 1 {
		test.Fatalf("expected a stretch of two steps then a stretch of one, got %+v", stretches)
	}
	if first := stretches[0]; first.Steps[0].At != 0 || first.Steps[1].At != 5*perCharacter || first.Length != 16*perCharacter || first.Linger != 2*time.Second {
		test.Errorf("the first stretch is %+v", first)
	}
	if second := stretches[1]; second.Steps[0].At != 0 || second.Length != 6*perCharacter || second.Linger != 0 {
		test.Errorf("the second stretch is %+v", second)
	}
	if heard := plannedScreen.Heard; len(heard) != 2 || len(heard[0].Voice.Clip.Audio) == 0 || heard[0].Voice.Volume != 1 {
		test.Errorf("the stretches were heard as %+v", heard)
	}
}

func TestAVoiceIsHeardAtItsVolume(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "One."
          - say: "Two."
            voice: mutter
`)

	heard := plannedScreen.Heard
	if len(heard) != 2 || heard[0].Voice.Volume != 1 || heard[1].Voice.Volume != 1.5 {
		test.Errorf("the default voice and the mutter are heard as %+v", heard)
	}
}

func TestACaptionIsTheSayWithoutItsTags(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "[calm] Two."
`)

	if caption := plannedScreen.ScreenPlay.Stretches[0].Steps[0].Caption; caption != "Two." {
		test.Errorf("the caption is %q", caption)
	}
	if !plannedScreen.ScreenPlay.BurnCaptions {
		test.Errorf("the script burns captions, the play does not")
	}
}

func TestASilentStepIsAStretchOfItsOwnThatOnlyLingers(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "One."
          - linger: 3s
            state: detail
          - say: "Three."
`)

	stretches := plannedScreen.ScreenPlay.Stretches
	if len(stretches) != 3 {
		test.Fatalf("expected three stretches, got %+v", stretches)
	}
	if silent := stretches[1]; silent.Length != 0 || silent.Linger != 3*time.Second || silent.Steps[0].TemplateChange.State != "detail" {
		test.Errorf("the silent stretch is %+v", silent)
	}
	if voice := plannedScreen.Heard[1].Voice; len(voice.Clip.Audio) != 0 {
		test.Errorf("the silent stretch has a voice of %d bytes", len(voice.Clip.Audio))
	}
}

func TestATemplateStepCarriesTheArgumentsAndStateSoFar(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "One."
          - say: "Two."
            args: {subtitle: World}
            state: detail
          - say: "Three."
            args: {title: Bye}
`)

	steps := plannedScreen.ScreenPlay.Stretches[0].Steps
	first, second, third := steps[0].TemplateChange, steps[1].TemplateChange, steps[2].TemplateChange
	if first.State != "title" || first.Arguments["title"] != "Hello" || len(first.Arguments) != 1 {
		test.Errorf("the first step shows %+v", first)
	}
	if second.State != "detail" || second.Arguments["title"] != "Hello" || second.Arguments["subtitle"] != "World" {
		test.Errorf("the second step shows %+v", second)
	}
	if third.State != "detail" || third.Arguments["title"] != "Bye" || third.Arguments["subtitle"] != "World" {
		test.Errorf("the third step shows %+v", third)
	}
}

const browserScreen = `
    - browser:
        start: http://localhost:1/
        steps:
          - say: "This first say is long enough for a click to fit inside it."
            actions:
              - emit: {event: click, selector: "#go"}
          - say: "Second."
            actions:
              - wait: {duration: 100ms, ready: "#done"}
          - say: "Third."
            voice: bob
          - inlay:
              selector: "#done"
              size: {width: 200, height: 80}
              position:
                popover: {side: above}
              template:
                name: callout
                args: {text: Look}
                steps:
                  - say: "Fourth."
                  - say: "Fifth."
                    args: {text: Again}
          - say: "Sixth."
`

func TestAWaitOfUnknownLengthAndAChangeOfVoiceEndTheStretch(test *testing.T) {
	stretches := mustPlanFirstScreen(test, browserScreen).ScreenPlay.Stretches

	var stepsPerStretch []int
	for _, stretch := range stretches {
		stepsPerStretch = append(stepsPerStretch, len(stretch.Steps))
	}
	if len(stepsPerStretch) != 3 || stepsPerStretch[0] != 2 || stepsPerStretch[1] != 1 || stepsPerStretch[2] != 3 {
		test.Errorf("expected stretches of 2, 1 and 3 steps, got %v", stepsPerStretch)
	}
}

func TestBrowserStepsCarryTheirActions(test *testing.T) {
	stretches := mustPlanFirstScreen(test, browserScreen).ScreenPlay.Stretches

	if actions := stretches[0].Steps[0].Actions; len(actions) != 1 || actions[0].Act() != (script.ClickOn{Selector: "#go"}) {
		test.Errorf("the first step's actions are %+v", actions)
	}
}

func TestInlayStepsArePlayedInPlaceAndCarryTheirInlay(test *testing.T) {
	stretches := mustPlanFirstScreen(test, browserScreen).ScreenPlay.Stretches

	fourth, fifth, sixth := stretches[2].Steps[0], stretches[2].Steps[1], stretches[2].Steps[2]
	if fourth.InlayPlay == nil || fourth.InlayPlay.Step != 3 || fourth.InlayPlay.TemplateChange.Arguments["text"] != "Look" || fourth.Caption != "Fourth." {
		test.Errorf("the fourth say is played as %+v", fourth)
	}
	if fifth.InlayPlay == nil || fifth.InlayPlay.Step != 3 || fifth.InlayPlay.TemplateChange.Arguments["text"] != "Again" {
		test.Errorf("the fifth say is played as %+v", fifth)
	}
	if sixth.InlayPlay != nil {
		test.Errorf("the sixth say still carries an inlay")
	}
}

func TestActionsLongerThanTheirSayInsideAStretchAreRefusedBeforeFilming(test *testing.T) {
	_, err := planFirstScreen(test, `
    - browser:
        start: http://localhost:1/
        steps:
          - say: "Short."
            actions:
              - wait: 4s
          - say: "Second."
`)

	if err == nil || !strings.Contains(err.Error(), "steps[0]") || !strings.Contains(err.Error(), "linger") {
		test.Errorf("expected the first step to be refused with a hint to linger, got %v", err)
	}
}

func TestATypingAloudIsStruckAsTheLettersOfItsStepAreSaid(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - browser:
        start: http://localhost:1/
        steps:
          - say: "One."
          - say: "[softly] Go on."
            actions:
              - emit: {event: type, text: "go on", aloud: true}
`)

	struckAt := plannedScreen.ScreenPlay.Stretches[0].Steps[1].Actions[0].Act().SoundsAt()

	want := []time.Duration{9 * perCharacter, 10 * perCharacter, 11 * perCharacter, 12 * perCharacter, 13 * perCharacter}
	if len(struckAt) != len(want) {
		test.Fatalf("the keys are struck at %v, not %v", struckAt, want)
	}
	for key := range want {
		if struckAt[key] != want[key] {
			test.Errorf("key %d is struck %s into its step, not %s", key, struckAt[key], want[key])
		}
	}
}

func TestATypingAloudTakesAsLongAsItsWordsTakeToSay(test *testing.T) {
	_, err := planFirstScreen(test, `
    - browser:
        start: http://localhost:1/
        steps:
          - say: "Go on and on and on."
            actions:
              - emit: {event: type, text: "go", aloud: true}
              - wait: 200ms
          - say: "Second."
`)

	if err == nil || !strings.Contains(err.Error(), "steps[0]") || !strings.Contains(err.Error(), "linger") {
		test.Errorf("expected the first step to be refused with a hint to linger, got %v", err)
	}
}

func TestTheLastStepOfAStretchMayRunAsLongAsItLikes(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - browser:
        start: http://localhost:1/
        steps:
          - say: "Short."
            actions:
              - wait: 4s
`)

	if len(plannedScreen.ScreenPlay.Stretches) != 1 {
		test.Errorf("got %+v", plannedScreen.ScreenPlay.Stretches)
	}
}

func TestASoundMarkIsNeitherSpokenNorCaptioned(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "One <bang> two."
`)

	if length := plannedScreen.ScreenPlay.Stretches[0].Length; length != 8*perCharacter {
		test.Errorf("the voice spoke for %s, not for the eight characters of \"One two.\"", length)
	}
	if caption := plannedScreen.ScreenPlay.Stretches[0].Steps[0].Caption; caption != "One two." {
		test.Errorf("the caption is %q", caption)
	}
}

func TestASoundStartsWhenTheWordBeforeItsMarkEnds(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "One."
          - say: "Two <bang> three. <bang>"
            linger: 1s
          - say: "<bang>"
            linger: 1s
`)

	heard := plannedScreen.Heard
	if len(heard) != 2 || len(heard[0].Sounds) != 2 || len(heard[1].Sounds) != 1 {
		test.Fatalf("expected two sounds in the first stretch and one in the second, got %+v", heard)
	}
	if inside := heard[0].Sounds[0]; inside.At != 8*perCharacter || len(inside.Clip.Audio) == 0 {
		test.Errorf("the sound after \"Two\" is at %s with %d bytes", inside.At, len(inside.Clip.Audio))
	}
	if atTheEnd := heard[0].Sounds[1]; atTheEnd.At != 15*perCharacter {
		test.Errorf("the sound after the last word is at %s", atTheEnd.At)
	}
	if alone := heard[1].Sounds[0]; alone.At != 0 {
		test.Errorf("the sound of the step that says nothing else is at %s", alone.At)
	}
}

func TestAScreenIsPlannedWithItsBackground(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        background: {sound: music, volume: 0.5}
        steps:
          - say: "One."
`)

	bed := plannedScreen.Bed
	if bed == nil || !bed.Loop || bed.Volume != 0.5 || len(bed.Clip.Audio) == 0 {
		test.Errorf("the bed is %+v", bed)
	}
	if quiet := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "One."
`); quiet.Bed != nil {
		test.Errorf("a screen without a background was planned with %+v", quiet.Bed)
	}
}

func TestVoicesAndSoundsArePlacedWhereTheirStretchWasPlayed(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "One."
            linger: 1s
          - say: "Two <bang> three."
`)

	placedCues := plannedScreen.placeCues(Played{StretchStarts: []time.Duration{0, 3 * time.Second}})

	if len(placedCues) != 3 {
		test.Fatalf("expected two voices and a sound, got %d", len(placedCues))
	}
	if placedCues[0].At != 0 || placedCues[1].At != 3*time.Second || placedCues[2].At != 3*time.Second+3*perCharacter {
		test.Errorf("they are placed at %s, %s and %s", placedCues[0].At, placedCues[1].At, placedCues[2].At)
	}
}

func TestAMarkedSoundIsPlannedAtItsVolume(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "One <bang:0.5> two <bang>."
`)

	sounds := plannedScreen.Heard[0].Sounds
	if len(sounds) != 2 || sounds[0].Volume != 0.5 || sounds[1].Volume != 1 {
		test.Errorf("the sounds are planned as %+v", sounds)
	}
}

func TestAMarkThatWaitsSplitsTheSpeechAndLingersForItsSound(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        steps:
          - say: "One <bang:0.5:wait> two."
            state: detail
            linger: 2s
`)

	stretches := plannedScreen.ScreenPlay.Stretches
	if len(stretches) != 2 || len(plannedScreen.Heard) != 2 || len(plannedScreen.Heard[1].Voice.Clip.Audio) == 0 {
		test.Fatalf("expected two stretches with a voice each, got %+v", stretches)
	}
	if before := stretches[0]; before.Length != 3*perCharacter || before.Linger != time.Second || before.Steps[0].Caption != "One two." || before.Steps[0].Continues {
		test.Errorf("the stretch before the sound is %+v", before)
	}
	if after := stretches[1]; after.Length != 4*perCharacter || after.Linger != 2*time.Second || after.Steps[0].Caption != "One two." || !after.Steps[0].Continues || after.Steps[0].TemplateChange.State != "detail" {
		test.Errorf("the stretch after the sound is %+v", after)
	}
	if sounds := plannedScreen.Heard[0].Sounds; len(sounds) != 1 || sounds[0].At != 3*perCharacter || sounds[0].Volume != 0.5 || len(plannedScreen.Heard[1].Sounds) != 0 {
		test.Errorf("the sound is planned as %+v", plannedScreen.Heard)
	}
}

func TestOnlyTheStartOfAStepThatWaitsForASoundCarriesItsActions(test *testing.T) {
	stretches := mustPlanFirstScreen(test, `
    - browser:
        start: http://localhost:1/
        steps:
          - say: "Click <bang:wait> done."
            actions:
              - emit: {event: click, selector: "#go"}
`).ScreenPlay.Stretches

	if len(stretches) != 2 || len(stretches[0].Steps[0].Actions) != 1 || len(stretches[1].Steps[0].Actions) != 0 {
		test.Errorf("the actions are spread as %+v", stretches)
	}
}

func TestSoundsThatActionsStartAreMadeBeforeFilmingAndPlacedWhereTheyStarted(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - browser:
        start: http://localhost:1/
        steps:
          - say: "Click."
            actions:
              - emit: {event: click, selector: "#go"}
                sound: bang:0.4
`)

	clicked := script.SoundCue{Sound: "bang", Volume: 0.4}
	if cue := plannedScreen.CueOf(clicked); len(cue.Clip.Audio) == 0 || cue.Volume != 0.4 {
		test.Fatalf("the sound of the click was not made: %+v", cue)
	}
	played := Played{StretchStarts: []time.Duration{0}, ActionSounds: []ActionSound{{SoundCue: clicked, At: 1500 * time.Millisecond}}}
	placedCues := plannedScreen.placeCues(played)
	if len(placedCues) != 2 {
		test.Fatalf("expected the voice and the click's sound, got %d", len(placedCues))
	}
	if voice, click := placedCues[0], placedCues[1]; voice.Volume != 1 || click.At != 1500*time.Millisecond || click.Volume != 0.4 || len(click.Clip.Audio) == 0 {
		test.Errorf("they are placed as a voice at volume %.1f and a click at %s at volume %.1f", voice.Volume, click.At, click.Volume)
	}
}

func TestABackgroundIsPlannedWithItsFade(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - template:
        name: slide
        args: {title: Hello}
        background: {sound: music, fade: {in: 300ms, out: 2s}}
        steps:
          - say: "One."
`)

	if fade := plannedScreen.Bed.Fade; time.Duration(fade.In) != 300*time.Millisecond || time.Duration(fade.Out) != 2*time.Second {
		test.Errorf("the background fades %+v", fade)
	}
}

func TestTheStepsBeforeAPositionAreThoseOfEarlierStretchesAndEarlierInItsOwn(test *testing.T) {
	screenPlay := ScreenPlay{Stretches: []Stretch{
		{Steps: []StepPlay{{Caption: "a"}, {Caption: "b"}}},
		{Steps: []StepPlay{{Caption: "c"}, {Caption: "d"}, {Caption: "e"}}},
	}}
	captionsBefore := func(position Position) string {
		captions := ""
		for _, stepPlay := range screenPlay.StepsBefore(position) {
			captions += stepPlay.Caption
		}
		return captions
	}

	if before := captionsBefore(Position{}); before != "" {
		test.Errorf("before the start come %q", before)
	}
	if before := captionsBefore(Position{Stretch: 1, Step: 2}); before != "abcd" {
		test.Errorf("before the last step come %q", before)
	}
	if before := captionsBefore(screenPlay.End()); before != "abcde" {
		test.Errorf("before the end come %q", before)
	}
}

func TestNeighbouringScreensWithTheSameBackgroundShareOneBedThatFadesAsTheirOutermostScreensSay(test *testing.T) {
	plannedScreens, err := Plan(provideScript(test, `
    - template:
        name: slide
        args: {title: One}
        background: {sound: music, volume: 0.5, fade: {in: 1s, out: 300ms}}
        steps: [{say: "One."}]
    - template:
        name: slide
        args: {title: Two}
        background: {sound: music, volume: 0.5, fade: {out: 2s}}
        steps: [{say: "Two."}]
    - template:
        name: slide
        args: {title: Three}
        steps: [{say: "Three."}]
    - template:
        name: slide
        args: {title: Four}
        background: {sound: music, volume: 0.5}
        steps: [{say: "Four."}]
    - template:
        name: slide
        args: {title: Five}
        background: {sound: music}
        steps: [{say: "Five."}]
`))
	if err != nil {
		test.Fatal(err)
	}

	beds := make([]*Bed, len(plannedScreens))
	for index, plannedScreen := range plannedScreens {
		beds[index] = plannedScreen.Bed
	}
	if beds[0] == nil || beds[1] != beds[0] || beds[2] != nil || beds[3] == nil || beds[3] == beds[0] || beds[4] == nil || beds[4] == beds[3] {
		test.Fatalf("the screens lie on the beds %v", beds)
	}
	if fade := beds[0].Fade; time.Duration(fade.In) != time.Second || time.Duration(fade.Out) != 2*time.Second {
		test.Errorf("the shared bed fades %+v", fade)
	}
}

func TestAScreenNeedsTheClipsOfItsVoicesMarksActionsAndBed(test *testing.T) {
	plannedScreen := mustPlanFirstScreen(test, `
    - browser:
        start: http://localhost:1/
        background: {sound: music}
        steps:
          - say: "Click <bang:0.5>."
            actions:
              - emit: {event: click, selector: "#go"}
                sound: bang
          - linger: 1s
`)

	if clips := plannedScreen.Clips(); len(clips) != 4 {
		test.Errorf("a screen with one voice, one mark, one action sound and a bed needs %d clips", len(clips))
	}
}

func TestScreensFilmedFromSeparatePlansShareTheBedTheyContinue(test *testing.T) {
	screens := `
    - template:
        name: slide
        args: {title: One}
        background: {sound: music, volume: 0.5, fade: {in: 300ms}}
        steps:
          - say: "One."
    - template:
        name: slide
        args: {title: Two}
        background: {sound: music, volume: 0.5, fade: {out: 2s}}
        steps:
          - say: "Two."
`
	earlier, later := mustPlanScreens(test, screens), mustPlanScreens(test, screens)
	filmedScreens := []FilmedScreen{{PlannedScreen: earlier[0]}, {PlannedScreen: later[1]}}
	if filmedScreens[0].PlannedScreen.Bed == filmedScreens[1].PlannedScreen.Bed {
		test.Fatal("the two plans already share a bed")
	}

	plannedScreens := sharingBeds(filmedScreens)

	if plannedScreens[0].Bed == nil || plannedScreens[0].Bed != plannedScreens[1].Bed {
		test.Fatalf("the screens filmed from separate plans keep separate beds")
	}
	if fade := plannedScreens[0].Bed.Fade; time.Duration(fade.In) != 300*time.Millisecond || time.Duration(fade.Out) != 2*time.Second {
		test.Errorf("the shared bed fades %+v", fade)
	}
}
