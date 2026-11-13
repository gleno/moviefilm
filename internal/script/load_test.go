package script

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const minimalScript = `
config:
  base: http://localhost:8080
  idea: "${{ config.base }}/idea/new"

setup:
  - cmd: go run ./cmd/server
    env: {PORT: "8080"}
    serve: true
    ready: "listening on"
  - cmd: npm run dev
    serve: true
    ready: ${ (stdout, stderr) => stdout.includes("ready in") && stderr === "" }

voices:
  mascot: {provider: elevenlabs, model: eleven_v4, id: abc, default: true}
  bob: {provider: elevenlabs, model: eleven_v4, id: def, language: et}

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
    jsx: mfs/slide.tsx
    args:
      title: string
      subtitle: string?
    states: [title, detail]
    libraries: [three@0.170.0]
  callout:
    jsx: mfs/callout.tsx
    args: {text: string}
  window:
    jsx: mfs/window.tsx
    args:
      title: string?

moviefilm:
  output: out/film.mp4
  size: {width: 1920, height: 1080}
  fps: 30
  captions: {burn: true, file: true}
  screens:
    - template:
        name: slide
        args: {title: Hello}
        background: {sound: music, volume: 0.5, fade: {in: 300ms, out: 1s}}
        steps:
          - say: "[excited] Hello, and welcome!"
            voice: bob
            linger: 2s
            state: title
          - say: "This is what it does."
            args: {subtitle: A mirror for ideas}
            state: detail
    - browser:
        start: ${config.idea}
        frame:
          template: {name: window, args: {title: Hello}}
          selector: "#viewport"
        ready: "[data-testid=board]"
        background: {sound: music}
        steps:
          - say: "The official types the idea <bang> in plain words."
            actions:
              - pointer: {visible: true, selector: "[data-testid=idea-input]"}
              - emit: {event: click, selector: "[data-testid=idea-input]"}
                sound: bang:0.4
              - emit: {event: type, text: "We extend parental leave."}
              - emit: {event: key, key: Enter}
          - say: "The tool turns it into a hypothesis."
            linger: 2s
            actions:
              - wait: 5s
              - wait: {duration: 1500ms, ready: "[data-testid=box-objective]"}
              - pointer: {visible: false}
              - navigate: ${config.base + "/ideas"}
          - inlay:
              selector: "[data-testid=box-objective]"
              size: {width: 420, height: 160}
              position:
                popover: {side: above}
              template:
                name: callout
                args: {text: Three clarifying questions}
                steps:
                  - say: "It asks at least three questions of substance."
`

func loadScript(test *testing.T, text string) (Script, error) {
	test.Helper()
	directory := test.TempDir()
	for _, jsx := range []string{"slide.tsx", "callout.tsx", "window.tsx"} {
		writeFile(test, filepath.Join(directory, "mfs", jsx), "export function Template() { return null }\n")
	}
	path := filepath.Join(directory, "script.jaml")
	writeFile(test, path, text)
	return Load(test.Context(), path)
}

func writeFile(test *testing.T, path string, content string) {
	test.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		test.Fatal(err)
	}
}

func mustLoadScript(test *testing.T, text string) Script {
	test.Helper()
	script, err := loadScript(test, text)
	if err != nil {
		test.Fatalf("the script did not load: %v", err)
	}
	return script
}

func TestAScriptLoadsItsScreensInOrder(test *testing.T) {
	script := mustLoadScript(test, minimalScript)

	screens := script.Moviefilm.Screens
	if len(screens) != 2 || screens[0].Template == nil || screens[1].Browser == nil {
		test.Fatalf("expected a template screen then a browser screen, got %+v", screens)
	}
	if said := screens[0].Template.Steps[0].Say; said != "[excited] Hello, and welcome!" {
		test.Errorf("the first say is %q", said)
	}
	if linger := screens[0].Template.Steps[0].Linger; time.Duration(linger) != 2*time.Second {
		test.Errorf("the first linger is %s", time.Duration(linger))
	}
	if inlay := screens[1].Browser.Steps[2].Inlay; inlay == nil || inlay.Position.Popover.Side != Above {
		test.Errorf("the third browser step is not the inlay above its anchor: %+v", inlay)
	}
}

func TestConfigIsReadableEverywhereAndByTheConfigKeysBelowIt(test *testing.T) {
	script := mustLoadScript(test, minimalScript)

	browser := script.Moviefilm.Screens[1].Browser
	if browser.Start != "http://localhost:8080/idea/new" {
		test.Errorf("start is %q", browser.Start)
	}
	if navigate := browser.Steps[1].Actions[3].Act(); navigate != (GoTo{Address: "http://localhost:8080/ideas"}) {
		test.Errorf("navigate is %+v", navigate)
	}
}

func TestPathsInAScriptAreRelativeToTheScript(test *testing.T) {
	script := mustLoadScript(test, minimalScript)

	if jsx := script.Templates["slide"].Jsx; !filepath.IsAbs(jsx) || !strings.HasSuffix(jsx, filepath.Join("mfs", "slide.tsx")) {
		test.Errorf("the slide's jsx is %q", jsx)
	}
	if output := script.Moviefilm.Output; !filepath.IsAbs(output) || !strings.HasSuffix(output, filepath.Join("out", "film.mp4")) {
		test.Errorf("the output is %q", output)
	}
}

func TestAReadyTextIsHandedBackAsText(test *testing.T) {
	script := mustLoadScript(test, minimalScript)

	text, isText, err := script.ReadyText(test.Context(), script.Setup[0].Ready)
	if err != nil || !isText || text != "listening on" {
		test.Errorf("got %q, %v, %v", text, isText, err)
	}
	_, isText, err = script.ReadyText(test.Context(), script.Setup[1].Ready)
	if err != nil || isText {
		test.Errorf("a function was taken for a text: %v, %v", isText, err)
	}
}

func TestAReadyTextIsFoundInAnythingObserved(test *testing.T) {
	script := mustLoadScript(test, minimalScript)
	ready := script.Setup[0].Ready

	for _, observed := range []struct {
		stdout, stderr string
		expected       bool
	}{
		{"", "", false},
		{"server listening on :8080", "", true},
		{"", "listening on :8080", true},
	} {
		isReady, err := script.IsReady(test.Context(), ready, observed.stdout, observed.stderr)
		if err != nil || isReady != observed.expected {
			test.Errorf("stdout %q stderr %q: got %v, %v", observed.stdout, observed.stderr, isReady, err)
		}
	}
}

func TestAReadyFunctionIsAskedWithWhatWasObserved(test *testing.T) {
	script := mustLoadScript(test, minimalScript)
	ready := script.Setup[1].Ready

	for _, observed := range []struct {
		stdout, stderr string
		expected       bool
	}{
		{"starting", "", false},
		{"starting\nready in 300ms", "", true},
		{"ready in 300ms", "warning", false},
	} {
		isReady, err := script.IsReady(test.Context(), ready, observed.stdout, observed.stderr)
		if err != nil || isReady != observed.expected {
			test.Errorf("stdout %q stderr %q: got %v, %v", observed.stdout, observed.stderr, isReady, err)
		}
	}
}

func TestAWaitIsADurationOrADurationThenAReady(test *testing.T) {
	script := mustLoadScript(test, minimalScript)
	actions := script.Moviefilm.Screens[1].Browser.Steps[1].Actions

	if plain := actions[0].Act(); plain != (Wait{Duration: Duration(5 * time.Second)}) {
		test.Errorf("the plain wait is %+v", plain)
	}
	withReady, isWait := actions[1].Act().(Wait)
	if !isWait || time.Duration(withReady.Duration) != 1500*time.Millisecond || withReady.Ready == nil {
		test.Fatalf("the wait with ready is %+v", actions[1].Act())
	}
	text, isText, err := script.ReadyText(test.Context(), withReady.Ready)
	if err != nil || !isText || text != "[data-testid=box-objective]" {
		test.Errorf("its ready is %q, %v, %v", text, isText, err)
	}
}

func TestAScriptOutlivesTheCallThatLoadedIt(test *testing.T) {
	ctx, cancel := context.WithCancel(test.Context())
	defer cancel()
	directory := test.TempDir()
	for _, jsx := range []string{"slide.tsx", "callout.tsx", "window.tsx"} {
		writeFile(test, filepath.Join(directory, "mfs", jsx), "export function Template() { return null }\n")
	}
	path := filepath.Join(directory, "script.jaml")
	writeFile(test, path, minimalScript)

	script, err := Load(ctx, path)
	if err != nil {
		test.Fatal(err)
	}
	if _, err := script.IsReady(ctx, script.Setup[1].Ready, "ready in 1s", ""); err != nil {
		test.Errorf("a ready function could not be asked after loading: %v", err)
	}
}

func TestAScriptKeepsItsWorkshopBesideItself(test *testing.T) {
	script := mustLoadScript(test, minimalScript)

	if workshop := script.Workshop(); filepath.Base(workshop) != ".moviefilm" || filepath.Dir(workshop) != filepath.Dir(filepath.Dir(script.Templates["slide"].Jsx)) {
		test.Errorf("the workshop is %q", workshop)
	}
}

func TestAScriptNamedByARelativePathStillHasAbsolutePaths(test *testing.T) {
	directory := test.TempDir()
	for _, jsx := range []string{"slide.tsx", "callout.tsx", "window.tsx"} {
		writeFile(test, filepath.Join(directory, "mfs", jsx), "export function Template() { return null }\n")
	}
	writeFile(test, filepath.Join(directory, "script.jaml"), minimalScript)
	test.Chdir(directory)

	script, err := Load(test.Context(), "script.jaml")

	if err != nil {
		test.Fatal(err)
	}
	if jsx := script.Templates["slide"].Jsx; !filepath.IsAbs(jsx) {
		test.Errorf("the slide's jsx is %q", jsx)
	}
	if !filepath.IsAbs(script.Workshop()) {
		test.Errorf("the workshop is %q", script.Workshop())
	}
}

func TestAScriptDeclaresItsSounds(test *testing.T) {
	script := mustLoadScript(test, minimalScript)

	if bang := script.Sounds["bang"]; bang.Description != "a short wooden knock" || time.Duration(bang.Duration) != time.Second || bang.Loop {
		test.Errorf("bang is %+v", bang)
	}
	if music := script.Sounds["music"]; time.Duration(music.Duration) != 10*time.Second || !music.Loop {
		test.Errorf("music is %+v", music)
	}
}

func TestAScreenOfEitherKindMayPlayABackground(test *testing.T) {
	script := mustLoadScript(test, minimalScript)

	screens := script.Moviefilm.Screens
	if background := screens[0].Template.Background; background == nil || background.Sound != "music" || background.Loudness() != 0.5 {
		test.Errorf("the template screen's background is %+v", background)
	}
	if background := screens[1].Browser.Background; background == nil || background.Sound != "music" || background.Loudness() != 1 {
		test.Errorf("the browser screen's background is %+v", background)
	}
}

func TestASayIsReadAsItsSpokenTextAndItsSoundMarks(test *testing.T) {
	bang := SoundCue{Sound: "bang", Volume: 1}
	for _, read := range []struct {
		say        string
		text       string
		soundMarks []SoundMark
	}{
		{"Ametnik kirjutab oma idee.", "Ametnik kirjutab oma idee.", nil},
		{"Ametnik kirjutab oma <bang> idee.", "Ametnik kirjutab oma idee.", []SoundMark{{SoundCue: bang, Offset: 20}}},
		{"<bang> Tere.", "Tere.", []SoundMark{{SoundCue: bang, Offset: 0}}},
		{"Tere. <bang>", "Tere.", []SoundMark{{SoundCue: bang, Offset: 5}}},
		{"Tere <bang>, maailm <ding>!", "Tere, maailm!", []SoundMark{{SoundCue: bang, Offset: 4}, {SoundCue: SoundCue{Sound: "ding", Volume: 1}, Offset: 12}}},
		{"Õun<bang>ja pirn.", "Õun ja pirn.", []SoundMark{{SoundCue: bang, Offset: 3}}},
		{"<bang>", "", []SoundMark{{SoundCue: bang, Offset: 0}}},
		{"[calm] Kaks < kolm.", "[calm] Kaks < kolm.", nil},
		{"Üks <bang:0.5> kaks.", "Üks kaks.", []SoundMark{{SoundCue: SoundCue{Sound: "bang", Volume: 0.5}, Offset: 3}}},
	} {
		said, err := ReadSay(read.say)
		if err != nil {
			test.Errorf("%q: %v", read.say, err)
			continue
		}
		if len(said.Parts) != 1 || said.Text() != read.text || said.Parts[0].Text != read.text || !slices.Equal(said.Parts[0].SoundMarks, read.soundMarks) {
			test.Errorf("%q was read as %q with %+v", read.say, said.Text(), said.Parts)
		}
	}
}

func TestAMarkThatWaitsEndsThePartOfTheSayBeforeIt(test *testing.T) {
	said, err := ReadSay("Ametnik kirjutab oma <bang:0.5:wait> idee <ding>. <bang:wait>")
	if err != nil {
		test.Fatal(err)
	}

	if said.Text() != "Ametnik kirjutab oma idee." {
		test.Errorf("the whole say reads %q", said.Text())
	}
	if len(said.Parts) != 2 {
		test.Fatalf("expected two parts, got %+v", said.Parts)
	}
	before, after := said.Parts[0], said.Parts[1]
	waited, waits := before.WaitedSound()
	if before.Text != "Ametnik kirjutab oma" || !waits || waited != (SoundCue{Sound: "bang", Volume: 0.5, Waits: true}) || before.SoundMarks[0].Offset != 20 {
		test.Errorf("the part before the mark is %+v", before)
	}
	if after.Text != "idee." || len(after.SoundMarks) != 2 || after.SoundMarks[0].Offset != 4 || after.SoundMarks[1] != (SoundMark{SoundCue: SoundCue{Sound: "bang", Volume: 1, Waits: true}, Offset: 5}) {
		test.Errorf("the part after the mark is %+v", after)
	}
	if _, waits := (SaidPart{Text: "idee.", SoundMarks: after.SoundMarks[:1]}).WaitedSound(); waits {
		test.Errorf("a part whose last mark does not wait was read as waiting")
	}
}

func TestAMarkThatCannotBeReadIsRefused(test *testing.T) {
	for say, expectError := range map[string]string{
		"Üks <bang:loud> kaks.":    `<bang:loud>: "loud" is neither a volume nor wait`,
		"Üks <bang:1.5> kaks.":     `<bang:1.5>: a volume is above 0 and at most 1`,
		"Üks <bang:0> kaks.":       `<bang:0>: a volume is above 0 and at most 1`,
		"Üks <bang:0.5:0.2> kaks.": `<bang:0.5:0.2>: has two volumes`,
	} {
		if _, err := ReadSay(say); err == nil || !strings.Contains(err.Error(), expectError) {
			test.Errorf("%q: expected an error with %s, got %v", say, expectError, err)
		}
	}
}

func TestAnActionMayStartASound(test *testing.T) {
	script := mustLoadScript(test, minimalScript)

	actions := script.Moviefilm.Screens[1].Browser.Steps[0].Actions
	if click := actions[1]; click.Act() != (ClickOn{Selector: "[data-testid=idea-input]"}) || click.Sound == nil || *click.Sound != (SoundCue{Sound: "bang", Volume: 0.4}) {
		test.Errorf("the click is %+v with the sound %+v", click.Act(), click.Sound)
	}
	if pointer := actions[0]; pointer.Sound != nil {
		test.Errorf("the pointer starts the sound %+v", pointer.Sound)
	}
}

func TestABackgroundFadesOnlyAsWritten(test *testing.T) {
	script := mustLoadScript(test, minimalScript)

	screens := script.Moviefilm.Screens
	if fade := screens[0].Template.Background.Fade; time.Duration(fade.In) != 300*time.Millisecond || time.Duration(fade.Out) != time.Second {
		test.Errorf("the template screen's background fades %+v", fade)
	}
	if fade := screens[1].Browser.Background.Fade; fade != (Fade{}) {
		test.Errorf("a background without a fade fades %+v", fade)
	}
}

func TestTheLettersSaidAreTheLettersAndDigitsOutsideTheTags(test *testing.T) {
	for said, want := range map[string][]int{
		"[softly] Go on, 2.": {9, 10, 12, 13, 16},
		"[x] õu [y]":         {4, 5},
		"[sighs] ...":        nil,
	} {
		letters := LettersSaid(said)
		if len(letters) != len(want) {
			test.Errorf("the letters said in %q are at %v, not %v", said, letters, want)
			continue
		}
		for index := range want {
			if letters[index] != want[index] {
				test.Errorf("the letters said in %q are at %v, not %v", said, letters, want)
			}
		}
	}
}

func TestAFilmsPictureIsItsSizeAtItsDensity(test *testing.T) {
	plain := mustLoadScript(test, minimalScript)
	dense := mustLoadScript(test, strings.Replace(minimalScript, "fps: 30", "fps: 30\n  density: 1.5", 1))

	if picture := plain.Moviefilm.PictureSize(); picture != (Size{Width: 1920, Height: 1080}) {
		test.Errorf("without a density the picture is %v", picture)
	}
	if picture := dense.Moviefilm.PictureSize(); picture != (Size{Width: 2880, Height: 1620}) {
		test.Errorf("at density 1.5 the picture is %v", picture)
	}
}
