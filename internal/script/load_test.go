package script

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gleno/jaml"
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
  swell:
    description: rising shimmer
    duration: 1500ms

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
  hand:
    jsx: mfs/hand.tsx
    args:
      size: number?

moviefilm:
  size: {width: 1920, height: 1080}
  fps: 30
  captions: {burn: true, file: true}
  overlays:
    - name: pointer
      template: hand
      args: {size: 32}
      show: false
  audio:
    bed: {sound: music, volume: 0.5, fade: {in: 300ms, out: 1s}}
  scenes:
    - id: intro
      layers:
        - name: main
          template: slide
          args: {title: Hello}
          state: title
      steps:
        - say: {text: "[excited] Hello, and welcome!", voice: bob}
        - wait: 2s
        - layer: {name: main, state: detail, args: {subtitle: A mirror for ideas}}
        - say: "This is what it does."

    - id: demo
      transition: {kind: dissolve, duration: 500ms}
      layers:
        - name: frame
          template: window
          args: {title: Hello}
        - name: app
          browser: {url: "${{ config.idea }}", ready: "[data-testid=board]"}
          in: "frame #viewport"
        - name: callout
          template: callout
          show: false
          place: {size: {width: 420, height: 160}, popover: {of: "app [data-testid=box-objective]", side: above}}
      audio:
        riser: {sound: swell, volume: 0.6, end: exit}
      steps:
        - parallel:
            - say: "The official types the idea <bang> in plain words."
            - steps:
                - layer: {name: pointer, show: true, at: "app [data-testid=idea-input]"}
                - play: bang:0.4
                - click: "[data-testid=idea-input]"
                - type: "We extend parental leave."
                - key: Enter
        - anchor: after-type
        - parallel:
            - say: "The tool turns it into a hypothesis."
            - steps:
                - wait: 5s
                - wait: {duration: 1500ms, ready: "[data-testid=box-objective]"}
                - layer: {name: pointer, show: false}
                - open: ${config.base + "/ideas"}
        - wait: 2s
        - anchor: callout-in
        - layer: {name: callout, show: true, args: {text: Three clarifying questions}}
        - say: "It asks at least three questions of substance."

    - id: continued
      layers:
        - keep: frame
        - keep: app
          ready: "[data-testid=done]"
      audio:
        bed: false
      steps:
        - scroll: "[data-testid=done]"
        - wait: 500ms
`

func loadScript(test *testing.T, text string) (Script, error) {
	test.Helper()
	directory := test.TempDir()
	for _, jsx := range []string{"slide.tsx", "callout.tsx", "window.tsx", "hand.tsx"} {
		writeFile(test, filepath.Join(directory, "mfs", jsx), "export function Template() { return null }\n")
	}
	path := filepath.Join(directory, "script.jaml")
	writeFile(test, path, text)
	return Load(test.Context(), path)
}

func mustLoadScript(test *testing.T, text string) Script {
	test.Helper()
	loaded, err := loadScript(test, text)
	if err != nil {
		test.Fatalf("loading failed: %v", err)
	}
	return loaded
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

func TestLoadsAVnextScriptWithAllSections(test *testing.T) {
	loaded := mustLoadScript(test, minimalScript)

	if len(loaded.Setup) != 2 || !loaded.Setup[0].Serve {
		test.Fatalf("setup = %+v", loaded.Setup)
	}
	if ready, isText, err := loaded.ReadyText(test.Context(), loaded.Setup[0].Ready); err != nil || !isText || ready != "listening on" {
		test.Fatalf("setup[0].Ready = %q, %v, %v", ready, isText, err)
	}
	if ok, err := loaded.IsReady(test.Context(), loaded.Setup[1].Ready, "ready in 120ms", ""); err != nil || !ok {
		test.Fatalf("setup[1].Ready = %v, %v", ok, err)
	}
	if loaded.Voices["bob"].Language != "et" || loaded.Voices["mascot"].Loudness() != 1 {
		test.Fatalf("voices = %+v", loaded.Voices)
	}
	if !loaded.Sounds["music"].Loop || time.Duration(loaded.Sounds["bang"].Duration) != time.Second {
		test.Fatalf("sounds = %+v", loaded.Sounds)
	}
	if len(loaded.Moviefilm.Overlays) != 1 || loaded.Moviefilm.Overlays[0].Name != BuiltinPointer || loaded.Moviefilm.Overlays[0].Visible() {
		test.Fatalf("overlays = %+v", loaded.Moviefilm.Overlays)
	}
	if len(loaded.Moviefilm.Scenes) != 3 {
		test.Fatalf("scenes = %d", len(loaded.Moviefilm.Scenes))
	}
	demo := loaded.Moviefilm.Scenes[1]
	if demo.Id != "demo" || demo.Transition == nil || demo.Transition.Kind != TransitionDissolve {
		test.Fatalf("demo = %+v", demo)
	}
	if demo.Layers[1].Browser == nil || demo.Layers[1].Browser.Url != "http://localhost:8080/idea/new" {
		test.Fatalf("demo app layer = %+v", demo.Layers[1])
	}
	if !demo.Layers[2].Place.Popover.Clamped() {
		test.Fatalf("popover should default to clamped")
	}
	if !loaded.Moviefilm.Scenes[2].Audio["bed"].Muted {
		test.Fatalf("continued scene should mute bed")
	}
	if !strings.HasSuffix(loaded.DefaultOutput(), "script.mp4") {
		test.Fatalf("default output = %q", loaded.DefaultOutput())
	}
	if !strings.HasSuffix(loaded.ClipOutput("callout", "callout-end"), filepath.Join(".moviefilm", "clips", "callout--callout-end.mp4")) {
		test.Fatalf("clip output = %q", loaded.ClipOutput("callout", "callout-end"))
	}
}

func TestReadStepParsesSingleVnextStepForLiveAct(test *testing.T) {
	loaded := mustLoadScript(test, minimalScript)

	step, err := loaded.ReadStep(test.Context(), `{click: "#go"}`)
	if err != nil {
		test.Fatal(err)
	}
	if step.Click == nil || *step.Click != "#go" || step.Act() == nil {
		test.Fatalf("step = %+v", step)
	}

	layerStep, err := loaded.ReadStep(test.Context(), `{layer: {name: pointer, show: true, at: "app #go", over: 200ms}}`)
	if err != nil {
		test.Fatal(err)
	}
	if layerStep.Layer == nil || layerStep.Layer.Name != BuiltinPointer || time.Duration(layerStep.Layer.Over) != 200*time.Millisecond {
		test.Fatalf("layerStep = %+v", layerStep)
	}

	if _, err := loaded.ReadStep(test.Context(), `{say: "hello"}`); err == nil {
		test.Fatalf("ReadStep should reject say")
	}
}

func TestWithOverridesValidatesEffectiveDensityAndFps(test *testing.T) {
	loaded := mustLoadScript(test, minimalScript)
	density := 2.0
	fps := 15
	overridden, err := loaded.Moviefilm.WithOverrides(&density, &fps)
	if err != nil {
		test.Fatal(err)
	}
	if overridden.PictureSize() != (Size{Width: 3840, Height: 2160}) || overridden.FramesPerSecond != 15 {
		test.Fatalf("overridden = %+v", overridden)
	}
	badDensity := 1.125
	if _, err := loaded.Moviefilm.WithOverrides(&badDensity, nil); err == nil {
		test.Fatalf("expected odd pixel picture error")
	}
}

func TestPlayAndTypeAcceptScalarAndObjectForms(test *testing.T) {
	scriptText := strings.Replace(minimalScript,
		`play: bang:0.4`,
		`play: {sound: bang, volume: 0.4, wait: true}`,
		1,
	)
	scriptText = strings.Replace(scriptText,
		`type: "We extend parental leave."`,
		`type: {text: "We extend parental leave.", sound: bang:0.2}`,
		1,
	)
	loaded := mustLoadScript(test, scriptText)
	branch := loaded.Moviefilm.Scenes[1].Steps[0].Parallel[1]
	if !branch.Steps[1].Play.Wait || branch.Steps[1].Play.Loudness() != 0.4 {
		test.Fatalf("play = %+v", branch.Steps[1].Play)
	}
	if branch.Steps[3].Type.Sound == nil || branch.Steps[3].Type.Sound.Sound != "bang" {
		test.Fatalf("type = %+v", branch.Steps[3].Type)
	}
}

func TestReadsSayMarksAndLetters(test *testing.T) {
	said, err := ReadSay("Hello <bang:0.5:wait> world <bang>!")
	if err != nil {
		test.Fatal(err)
	}
	if len(said.Parts) != 2 {
		test.Fatalf("parts = %+v", said.Parts)
	}
	if !slices.Equal(LettersSaid("[excited] Hi!"), []int{10, 11}) {
		test.Fatalf("letters = %v", LettersSaid("[excited] Hi!"))
	}
}

func TestReadStepRejectsUnsupportedLiveVerbsWithoutPanickingAndValidatesLiveLayers(test *testing.T) {
	loaded := mustLoadScript(test, minimalScript)

	for _, rejected := range []string{
		`{anchor: "mark"}`,
		`{say: "hello"}`,
		`{play: "bang"}`,
		`{parallel: [{wait: 1s}]}`,
	} {
		_, err := loaded.ReadStep(test.Context(), rejected)
		if err == nil {
			test.Errorf("ReadStep(%s) succeeded, want error", rejected)
			continue
		}
		for _, verb := range []string{"layer", "wait", "click", "type", "key", "scroll", "open"} {
			if !strings.Contains(err.Error(), verb) {
				test.Errorf("ReadStep(%s) error %q does not name supported verb %q", rejected, err.Error(), verb)
			}
		}
	}

	if _, err := loaded.ReadStep(test.Context(), `{layer: {name: main, show: true}}`); err != nil {
		test.Fatalf("ReadStep live layer show without initial required args failed: %v", err)
	}
	if _, err := loaded.ReadStep(test.Context(), `{layer: {name: main, show: true, args: {title: 123}}}`); err == nil {
		test.Fatalf("ReadStep should still reject wrong argument type")
	}
	if _, err := loaded.ReadStep(test.Context(), `{layer: {name: main, state: nonexistent}}`); err == nil {
		test.Fatalf("ReadStep should still reject undeclared state")
	}
}

func TestReadSoundCueRejectsNaNAndInfiniteVolumes(test *testing.T) {
	for _, written := range []string{"bang:NaN", "bang:nan", "bang:Inf", "bang:+Inf", "bang:-Inf"} {
		if cue, err := ReadSoundCue(written); err == nil {
			test.Errorf("ReadSoundCue(%q) = %+v, want error", written, cue)
		}
	}
	if _, err := ReadSay("Hello <bang:NaN> world."); err == nil {
		test.Fatalf("ReadSay should reject NaN volume")
	}
}

func TestWithOverridesRejectsNaNInfiniteTinyAndOverflowingDensity(test *testing.T) {
	loaded := mustLoadScript(test, minimalScript)
	for _, density := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e-12, 1e20, 1e300} {
		value := density
		if overridden, err := loaded.Moviefilm.WithOverrides(&value, nil); err == nil {
			test.Errorf("WithOverrides(%v) = %+v, want error", density, overridden)
		}
	}
}

func TestReadyTextAndIsReadyRejectEmptyTextAndSupportBrowserUrlPredicates(test *testing.T) {
	edited := strings.Replace(minimalScript,
		`ready: "[data-testid=board]"`,
		`ready: '${ (text, url) => new URL(url).pathname === "/done" }'`,
		1,
	)
	edited = strings.Replace(edited,
		`ready: "[data-testid=done]"`,
		`ready: ${ (text, url) => new URL(url).pathname === "/done" }`,
		1,
	)
	loaded := mustLoadScript(test, edited)

	selector, isText, err := loaded.ReadyText(test.Context(), loaded.Moviefilm.Scenes[1].Layers[1].Browser.Ready)
	if err != nil || isText || selector != "" {
		test.Fatalf("ReadyText(URL predicate) = %q, %v, %v; want empty, false, nil", selector, isText, err)
	}
	selector, isText, err = loaded.ReadyText(test.Context(), loaded.Moviefilm.Scenes[2].Layers[1].Ready)
	if err != nil || isText || selector != "" {
		test.Fatalf("ReadyText(kept URL predicate) = %q, %v, %v; want empty, false, nil", selector, isText, err)
	}

	liveStep, err := loaded.ReadStep(test.Context(), `{wait: {ready: '${ (text, url) => new URL(url).pathname === "/done" }'}}`)
	if err != nil {
		test.Fatalf("ReadStep with URL predicate failed: %v", err)
	}
	if selector, isText, err := loaded.ReadyText(test.Context(), liveStep.ResolvedWait().Ready); err != nil || isText || selector != "" {
		test.Fatalf("ReadyText(live URL predicate) = %q, %v, %v; want empty, false, nil", selector, isText, err)
	}

	sandbox, err := jaml.MakeTrustedSandbox(test.Context())
	if err != nil {
		test.Fatal(err)
	}
	emptyExpr, err := sandbox.MakeExpressionFromJaml(test.Context(), `""`)
	if err != nil {
		test.Fatal(err)
	}
	if _, _, err := loaded.ReadyText(test.Context(), emptyExpr); err == nil {
		test.Fatalf("ReadyText should reject empty string")
	}
	if _, err := loaded.IsReady(test.Context(), emptyExpr, "anything"); err == nil {
		test.Fatalf("IsReady should reject empty string")
	}

	standalonePredicate, err := sandbox.MakeExpression(test.Context(), `(text, url) => new URL(url).pathname === "/done"`)
	if err != nil {
		test.Fatal(err)
	}
	if selector, isText, err := loaded.ReadyText(test.Context(), standalonePredicate); err != nil || isText || selector != "" {
		test.Fatalf("ReadyText(standalone URL predicate) = %q, %v, %v; want empty, false, nil", selector, isText, err)
	}

	brokenExpr, err := sandbox.MakeExpression(test.Context(), `nonexistentIdentifier`)
	if err != nil {
		test.Fatal(err)
	}
	if _, _, err := loaded.ReadyText(test.Context(), brokenExpr); err == nil {
		test.Fatalf("ReadyText should return error for non-function throwing expression")
	}
}

func TestReadStepAcceptsAllDeclarationsWhenLayerNamesAreReusedAcrossScenesAndOverlays(test *testing.T) {
	reusedScript := strings.Replace(minimalScript,
		"        - name: main\n          template: slide",
		"        - name: pointer\n          template: callout\n          args: {text: ScenePointer}\n        - name: main\n          template: slide",
		1,
	)
	reusedScript = strings.Replace(reusedScript,
		"        - name: frame",
		"        - name: main\n          template: callout\n          args: {text: SceneOneMain}\n        - name: frame",
		1,
	)
	loaded := mustLoadScript(test, reusedScript)

	for _, valid := range []string{
		`{layer: {name: main, state: detail, args: {title: "Updated", subtitle: "Sub"}}}`,
		`{layer: {name: main, args: {text: "Callout text"}}}`,
		`{layer: {name: pointer, show: true, args: {size: 48}}}`,
		`{layer: {name: pointer, show: true, args: {text: "Point here"}}}`,
	} {
		step, err := loaded.ReadStep(test.Context(), valid)
		if err != nil {
			test.Errorf("ReadStep(%s) failed: %v", valid, err)
		} else if step.Act() == nil {
			test.Errorf("ReadStep(%s) returned nil Act", valid)
		}
	}

	for _, invalid := range []string{
		`{layer: {name: main, args: {unknown: "x"}}}`,
		`{layer: {name: main, state: nonexistent}}`,
		`{layer: {name: main, args: {title: 123}}}`,
		`{layer: {name: main, args: {text: 123}}}`,
		`{layer: {name: pointer, args: {unknown: "x"}}}`,
		`{layer: {name: pointer, state: detail}}`,
		`{layer: {name: pointer, args: {size: "wide"}}}`,
		`{layer: {name: pointer, args: {text: 42}}}`,
		`{layer: {name: app, show: true}}`,
	} {
		if _, err := loaded.ReadStep(test.Context(), invalid); err == nil {
			test.Errorf("ReadStep(%s) succeeded, want validation error", invalid)
		}
	}
}

func TestReadStepValidatesBuiltinPointerWithoutShortCircuitingScenePointerOverride(test *testing.T) {
	noOverlayScript := strings.Replace(minimalScript,
		"  overlays:\n    - name: pointer\n      template: hand\n      args: {size: 32}\n      show: false\n",
		"",
		1,
	)
	noOverlayScript = strings.Replace(noOverlayScript,
		"        - name: main\n          template: slide",
		"        - name: pointer\n          template: callout\n          args: {text: ScenePointer}\n        - name: main\n          template: slide",
		1,
	)
	loaded := mustLoadScript(test, noOverlayScript)

	for _, valid := range []string{
		`{layer: {name: pointer, show: true, at: "app #go"}}`,
		`{layer: {name: pointer, show: true, args: {text: "Point here"}}}`,
	} {
		step, err := loaded.ReadStep(test.Context(), valid)
		if err != nil {
			test.Errorf("ReadStep(%s) failed: %v", valid, err)
		} else if step.Act() == nil {
			test.Errorf("ReadStep(%s) returned nil Act", valid)
		}
	}

	for _, invalid := range []string{
		`{layer: {name: pointer, args: {unknown: "x"}}}`,
		`{layer: {name: pointer, state: detail}}`,
		`{layer: {name: pointer, args: {text: 42}}}`,
	} {
		if _, err := loaded.ReadStep(test.Context(), invalid); err == nil {
			test.Errorf("ReadStep(%s) succeeded, want validation error", invalid)
		}
	}
}

func TestReadSayExtractsCueMarksWithoutSplittingOrAlteringSpokenText(test *testing.T) {
	plain, err := ReadSay("First the input enters, then it locks in.")
	if err != nil {
		test.Fatal(err)
	}
	cued, err := ReadSay("First <@a> the input enters, <@b> then it locks in.")
	if err != nil {
		test.Fatal(err)
	}
	if len(cued.Parts) != 1 {
		test.Fatalf("got %d parts, want 1", len(cued.Parts))
	}
	if cued.Parts[0].Text != plain.Parts[0].Text || cued.Text() != plain.Text() {
		test.Fatalf("spoken text = %q, want %q", cued.Parts[0].Text, plain.Parts[0].Text)
	}
	wantCues := []CueMark{{Name: "a", Offset: 5}, {Name: "b", Offset: 23}}
	if !slices.Equal(cued.Parts[0].CueMarks, wantCues) {
		test.Fatalf("cue marks = %+v, want %+v", cued.Parts[0].CueMarks, wantCues)
	}

	bounded, err := ReadSay("<@start> Hello world <@end>")
	if err != nil {
		test.Fatal(err)
	}
	if len(bounded.Parts) != 1 || bounded.Parts[0].Text != "Hello world" {
		test.Fatalf("bounded parts = %+v", bounded.Parts)
	}
	wantBounded := []CueMark{{Name: "start", Offset: 0}, {Name: "end", Offset: 11}}
	if !slices.Equal(bounded.Parts[0].CueMarks, wantBounded) {
		test.Fatalf("bounded cues = %+v, want %+v", bounded.Parts[0].CueMarks, wantBounded)
	}

	mixed, err := ReadSay("Watch <bang:0.5:wait> and <@after> there <bang> it is <@tail>")
	if err != nil {
		test.Fatal(err)
	}
	if len(mixed.Parts) != 2 {
		test.Fatalf("mixed parts = %d, want 2", len(mixed.Parts))
	}
	if mixed.Parts[0].Text != "Watch" || len(mixed.Parts[0].CueMarks) != 0 {
		test.Fatalf("mixed part 0 = %+v", mixed.Parts[0])
	}
	if mixed.Parts[1].Text != "and there it is" {
		test.Fatalf("mixed part 1 text = %q", mixed.Parts[1].Text)
	}
	wantMixedCues := []CueMark{{Name: "after", Offset: 3}, {Name: "tail", Offset: 15}}
	if !slices.Equal(mixed.Parts[1].CueMarks, wantMixedCues) {
		test.Fatalf("mixed part 1 cues = %+v, want %+v", mixed.Parts[1].CueMarks, wantMixedCues)
	}

	trailingAfterWait, err := ReadSay("Watch <bang:wait> <@after>")
	if err != nil {
		test.Fatal(err)
	}
	if len(trailingAfterWait.Parts) != 2 || len(trailingAfterWait.Parts[1].CueMarks) != 1 || trailingAfterWait.Parts[1].CueMarks[0] != (CueMark{Name: "after", Offset: 0}) {
		test.Fatalf("trailing cue after waited sound = %+v", trailingAfterWait.Parts)
	}

	for _, invalid := range []string{
		"Bad <@> cue.",
		"Bad <@1bad> cue.",
		"Bad <@a:b> cue.",
		"Bad <@two words> cue.",
	} {
		if _, err := ReadSay(invalid); err == nil {
			test.Errorf("ReadSay(%q) succeeded, want error", invalid)
		}
	}
}

func TestReadStepRejectsCueAndUntilInLiveAct(test *testing.T) {
	loaded := mustLoadScript(test, minimalScript)
	for _, invalid := range []string{
		`{wait: {cue: hit}}`,
		`{layer: {name: main, state: detail, until: hit}}`,
	} {
		if _, err := loaded.ReadStep(test.Context(), invalid); err == nil {
			test.Errorf("ReadStep(%s) succeeded, want error", invalid)
		}
	}
}
