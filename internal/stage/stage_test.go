package stage

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

const pages = `<!doctype html><meta charset="utf-8"><style>
body { margin: 0; background: #ffff00; font: 14px sans-serif }
#go, #name, #anchor { position: absolute; left: 200px; top: 200px; width: 100px; height: 40px; background: #ffffff; border: 0; padding: 0 }
</style>`

var appPages = map[string]string{
	"/click": pages + `<button id="go"></button><script>
document.getElementById("go").addEventListener("click", () => {
  document.body.style.background = "#00ff00";
  setTimeout(() => document.body.insertAdjacentHTML("beforeend", '<div id="done">done</div>'), 200);
});
</script>`,
	"/type": pages + `<input id="name"><script>
document.getElementById("name").addEventListener("input", (event) => {
  if (event.target.value === "abc") document.body.style.background = "#0000ff";
});
</script>`,
	"/plain": pages + `<div id="anchor"></div>`,
	"/slow": pages + `<input id="name"><script>
document.getElementById("name").addEventListener("input", () => {
  const busyUntil = performance.now() + 30;
  while (performance.now() < busyUntil) {}
});
</script>`,
	"/late": pages + `<script>setTimeout(() => document.body.insertAdjacentHTML("beforeend", "<p>finished</p>"), 300);</script>`,
	"/seen": pages + `<div id="anchor"></div><script>
document.body.style.background = localStorage.getItem("seen") || document.cookie.includes("seen") ? "#00ff00" : "#ffff00";
localStorage.setItem("seen", "yes");
document.cookie = "seen=yes";
</script>`,
}

const stageScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

sounds:
  knock:
    description: a knock
    duration: 500ms

templates:
  swatch:
    jsx: ../mfs/swatch.tsx
    args:
      label: string?
    states: [red, blue]
  window:
    jsx: ../mfs/window.tsx
  callout:
    jsx: ../mfs/callout.tsx
    args:
      text: string
  broken:
    jsx: ../mfs/broken.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: %t, file: false}
  scenes:
    - id: swatch
      layers:
        - name: card
          template: swatch
      steps:
        - say: "Red red red."
        - layer: {name: card, state: blue}
        - say: "Blue blue blue."
    - id: click
      layers:
        - name: app
          browser:
            url: ${config.app + "/click"}
            ready: "#go"
      steps:
        - parallel:
            - say: "Now the pointer goes to the button and clicks it."
            - steps:
                - layer: {name: pointer, show: true, at: "app #go"}
                - click: "#go"
                - wait: {ready: "#done"}
    - id: type
      layers:
        - name: app
          browser:
            url: ${config.app + "/type"}
            ready: "#name"
      steps:
        - parallel:
            - say: "Typing."
            - steps:
                - click: "#name"
                - type: "abc"
    - id: framed
      layers:
        - name: frame
          template: window
        - name: app
          browser:
            url: ${config.app + "/plain"}
            ready: "#anchor"
          in: "frame #viewport"
      steps:
        - say: "Framed."
    - id: popover
      layers:
        - name: app
          browser:
            url: ${config.app + "/plain"}
            ready: "#anchor"
        - name: note
          template: callout
          show: false
          args: {text: Look}
          place: {popover: {side: above, of: "app #anchor"}, size: {width: 200, height: 80}}
      steps:
        - layer: {name: note, show: true}
        - say: "An inlay over the anchor."
        - wait: 300ms
        - layer: {name: note, show: false}
        - say: "And now without it."
    - id: late
      layers:
        - name: app
          browser:
            url: ${config.app + "/late"}
      steps:
        - parallel:
            - say: "Waiting."
            - wait: {ready: "${ (text, url) => text.includes('finished') && url.endsWith('/late') }"}
        - layer: {name: pointer, show: false}
    - id: broken
      layers:
        - name: bad
          template: broken
      steps:
        - say: "Broken."
    - id: click_sound
      layers:
        - name: app
          browser:
            url: ${config.app + "/click"}
            ready: "#go"
      steps:
        - parallel:
            - say: "Click."
            - steps:
                - layer: {name: pointer, show: true, at: "app #go"}
                - wait: 400ms
                - click: "#go"
                - play: knock:0.3
        - layer: {name: pointer, show: false}
    - id: inline_sound
      layers:
        - name: card
          template: swatch
      steps:
        - say: "One <knock:wait> two."
    - id: never
      layers:
        - name: app
          browser:
            url: ${config.app + "/plain"}
      steps:
        - parallel:
            - say: "Never."
            - wait: {ready: "#never"}
    - id: seen
      layers:
        - name: app
          browser:
            url: ${config.app + "/seen"}
      steps:
        - say: "Seen."
    - id: type_sound
      layers:
        - name: app
          browser:
            url: ${config.app + "/type"}
            ready: "#name"
      steps:
        - parallel:
            - say: "Typing aloud, key by key."
            - steps:
                - click: "#name"
                - type: {text: "abc", sound: knock:0.2}
    - id: type_aloud
      layers:
        - name: app
          browser:
            url: ${config.app + "/type"}
            ready: "#name"
      steps:
        - parallel:
            - say: "First."
            - click: "#name"
        - parallel:
            - say: "A b c."
            - type: {text: "abc", aloud: true, sound: knock:0.2}
`

type _RecordedPicture struct {
	lock   sync.Mutex
	frames []film.Frame
}

func (recorded *_RecordedPicture) WriteFrame(frame film.Frame) error {
	recorded.lock.Lock()
	defer recorded.lock.Unlock()
	recorded.frames = append(recorded.frames, frame)
	return nil
}

func (recorded *_RecordedPicture) Close() error { return nil }

func (recorded *_RecordedPicture) colorAt(test *testing.T, frame int, x int, y int) color.RGBA {
	test.Helper()
	recorded.lock.Lock()
	defer recorded.lock.Unlock()
	if frame < 0 {
		frame += len(recorded.frames)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(recorded.frames[frame].Jpeg))
	if err != nil {
		test.Fatal(err)
	}
	red, green, blue, _ := decoded.At(x, y).RGBA()
	return color.RGBA{R: uint8(red >> 8), G: uint8(green >> 8), B: uint8(blue >> 8), A: 255}
}

func (recorded *_RecordedPicture) hasFrameWith(test *testing.T, isWanted func(frame int) bool) bool {
	test.Helper()
	for frame := range recorded.frames {
		if isWanted(frame) {
			return true
		}
	}
	return false
}

func isRed(seen color.RGBA) bool     { return seen.R > 180 && seen.G < 80 && seen.B < 80 }
func isGreen(seen color.RGBA) bool   { return seen.G > 180 && seen.R < 80 && seen.B < 80 }
func isBlue(seen color.RGBA) bool    { return seen.B > 180 && seen.R < 80 && seen.G < 80 }
func isYellow(seen color.RGBA) bool  { return seen.R > 180 && seen.G > 180 && seen.B < 80 }
func isMagenta(seen color.RGBA) bool { return seen.R > 180 && seen.B > 180 && seen.G < 80 }
func isDark(seen color.RGBA) bool    { return seen.R < 90 && seen.G < 90 && seen.B < 90 }

type _Filmed struct {
	recorded *_RecordedPicture
	played   film.Played
	took     time.Duration
}

type _Opened struct {
	ctx    context.Context
	loaded script.Script
	stage  *Stage
}

func openStage(test *testing.T, burnCaptions bool) _Opened {
	test.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, appPages[request.URL.Path])
	}))
	test.Cleanup(server.Close)
	path := filepath.Join("testdata", "work", "script.jaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf(stageScript, server.URL, burnCaptions)), 0o644); err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	loaded, err := script.Load(ctx, path)
	if err != nil {
		test.Fatal(err)
	}
	ctx = ioc.WithProvided(ctx, loaded, ioc.As[speech.VoiceSynthesizer](speech.Silent{}), ioc.As[sound.Synthesizer](sound.Silent{}))
	stage, err := Open(ctx)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { stage.Close() })
	return _Opened{ctx: ctx, loaded: loaded, stage: stage}
}

func (opened _Opened) plan(test *testing.T, scene int) film.ScenePlay {
	test.Helper()
	plannedScene, err := film.PlanScene(opened.ctx, scene, opened.loaded.Moviefilm.Scenes[scene])
	if err != nil {
		test.Fatal(err)
	}
	return plannedScene.ScenePlay
}

func (opened _Opened) play(scenePlay film.ScenePlay) (_Filmed, error) {
	filmed := _Filmed{recorded: &_RecordedPicture{}}
	started := time.Now()
	var err error
	filmed.played, err = opened.stage.PlayScene(opened.ctx, scenePlay, filmed.recorded)
	filmed.took = time.Since(started)
	return filmed, err
}

func playScene(test *testing.T, scene int, burnCaptions bool) (_Filmed, error) {
	test.Helper()
	opened := openStage(test, burnCaptions)
	return opened.play(opened.plan(test, scene))
}

func mustPlayScene(test *testing.T, scene int) _Filmed {
	test.Helper()
	filmed, err := playScene(test, scene, false)
	if err != nil {
		test.Fatal(err)
	}
	return filmed
}

func TestATemplateSceneShowsItsStateAtEachStep(test *testing.T) {
	filmed := mustPlayScene(test, 0)

	if first := filmed.recorded.colorAt(test, 0, 320, 100); !isRed(first) {
		test.Errorf("the first frame is %v, not red", first)
	}
	if last := filmed.recorded.colorAt(test, -1, 320, 100); !isBlue(last) {
		test.Errorf("the last frame is %v, not blue", last)
	}
}

func TestAPlayedSceneLastsAsLongAsItsSpeech(test *testing.T) {
	filmed := mustPlayScene(test, 0)

	spoken := 28 * 60 * time.Millisecond
	if len(filmed.played.StretchStarts) != 1 || filmed.played.StretchStarts[0] < 0 || filmed.played.StretchStarts[0] > 500*time.Millisecond {
		test.Errorf("the stretch started at %v", filmed.played.StretchStarts)
	}
	if filmed.played.Length < spoken || filmed.played.Length > spoken+time.Second {
		test.Errorf("the scene lasted %s for a speech of %s", filmed.played.Length, spoken)
	}
	frames := filmed.recorded.frames
	if filmedFor := frames[len(frames)-1].At; filmedFor < spoken || filmedFor > spoken+time.Second {
		test.Errorf("the frames span %s for a speech of %s", filmedFor, spoken)
	}
}

func TestTheBlueStateComesWhenItsFirstWordIsSpoken(test *testing.T) {
	filmed := mustPlayScene(test, 0)

	blueStep := filmed.played.StretchStarts[0] + 13*60*time.Millisecond
	frames := filmed.recorded.frames
	for frame := range frames {
		at := frames[frame].At
		seen := filmed.recorded.colorAt(test, frame, 320, 100)
		if at < blueStep-100*time.Millisecond && !isRed(seen) {
			test.Fatalf("at %s, before the blue step at %s, the frame is %v", at, blueStep, seen)
		}
		if at > blueStep+250*time.Millisecond && !isBlue(seen) {
			test.Fatalf("at %s, after the blue step at %s, the frame is %v", at, blueStep, seen)
		}
	}
}

func TestABrowserSceneClicksWhereTheScriptSays(test *testing.T) {
	filmed := mustPlayScene(test, 1)

	if first := filmed.recorded.colorAt(test, 0, 500, 100); !isYellow(first) {
		test.Errorf("the page starts %v, not yellow", first)
	}
	if last := filmed.recorded.colorAt(test, -1, 500, 100); !isGreen(last) {
		test.Errorf("after the click the page is %v, not green", last)
	}
}

func TestThePointerIsDrawnOnTheElementItPointsAt(test *testing.T) {
	filmed := mustPlayScene(test, 1)

	if first := filmed.recorded.colorAt(test, 0, 255, 232); isDark(first) {
		test.Errorf("the pointer is on the button before it was shown")
	}
	if last := filmed.recorded.colorAt(test, -1, 255, 232); !isDark(last) {
		test.Errorf("just below the button's middle the last frame is %v, not the pointer", last)
	}
}

func TestTypedTextGoesIntoThePage(test *testing.T) {
	filmed := mustPlayScene(test, 2)

	if last := filmed.recorded.colorAt(test, -1, 500, 100); !isBlue(last) {
		test.Errorf("after typing the page is %v, not blue", last)
	}
}

func TestAFrameSetsThePageIntoItsElement(test *testing.T) {
	filmed := mustPlayScene(test, 3)

	if corner := filmed.recorded.colorAt(test, -1, 50, 50); !isRed(corner) {
		test.Errorf("the corner is %v, not the frame", corner)
	}
	if middle := filmed.recorded.colorAt(test, -1, 320, 130); !isYellow(middle) {
		test.Errorf("the middle is %v, not the page", middle)
	}
	if below := filmed.recorded.colorAt(test, -1, 320, 300); !isRed(below) {
		test.Errorf("below the element the picture is %v, not the frame", below)
	}
}

func TestAPopoverLayerShowsOverItsAnchorOnlyWhileShown(test *testing.T) {
	filmed := mustPlayScene(test, 4)

	overTheAnchor := func(frame int) bool { return isMagenta(filmed.recorded.colorAt(test, frame, 250, 150)) }
	if !filmed.recorded.hasFrameWith(test, overTheAnchor) {
		test.Errorf("no frame shows the popover above its anchor")
	}
	if overTheAnchor(len(filmed.recorded.frames) - 1) {
		test.Errorf("the popover is still there in the last frame")
	}
}

func TestAPopoverLayerCoversOnlyItsOwnBox(test *testing.T) {
	filmed := mustPlayScene(test, 4)

	for frame := range filmed.recorded.frames {
		if !isMagenta(filmed.recorded.colorAt(test, frame, 250, 150)) {
			continue
		}
		if beside := filmed.recorded.colorAt(test, frame, 100, 150); !isYellow(beside) {
			test.Fatalf("left of the popover the picture is %v, not the page", beside)
		}
		if below := filmed.recorded.colorAt(test, frame, 250, 300); !isYellow(below) {
			test.Fatalf("below the anchor the picture is %v, not the page", below)
		}
		return
	}
	test.Fatal("no frame shows the popover")
}

func TestAReadyFunctionIsAskedAsThePageChanges(test *testing.T) {
	filmed := mustPlayScene(test, 5)

	if filmed.played.Length < 250*time.Millisecond {
		test.Errorf("the scene ended after %s, before the page said it had finished", filmed.played.Length)
	}
}

func TestBurnedCaptionsAreDrawnWhileTheirSayIsSpoken(test *testing.T) {
	filmed, err := playScene(test, 0, true)
	if err != nil {
		test.Fatal(err)
	}

	if !filmed.recorded.hasFrameWith(test, func(frame int) bool { return isDark(filmed.recorded.colorAt(test, frame, 320, 309)) }) {
		test.Errorf("no frame shows a caption box near the bottom")
	}
}

func TestWithoutBurnedCaptionsNoCaptionIsDrawn(test *testing.T) {
	filmed := mustPlayScene(test, 0)

	if filmed.recorded.hasFrameWith(test, func(frame int) bool { return isDark(filmed.recorded.colorAt(test, frame, 320, 309)) }) {
		test.Errorf("a caption box was drawn")
	}
}

func TestATemplateThatThrowsFailsTheScene(test *testing.T) {
	_, err := playScene(test, 6, false)

	if err == nil || !strings.Contains(err.Error(), "broken on purpose") {
		test.Errorf("expected the template's own error, got %v", err)
	}
}

func TestAnActionThatStartsASoundSaysWhenItStarted(test *testing.T) {
	filmed := mustPlayScene(test, 7)

	actionSounds := filmed.played.ActionSounds
	if len(actionSounds) != 1 || actionSounds[0].SoundCue != (script.SoundCue{Sound: "knock", Volume: 0.3}) {
		test.Fatalf("the click sounded as %+v", actionSounds)
	}
	if at := actionSounds[0].At; at < 400*time.Millisecond || at > filmed.played.Length {
		test.Errorf("the click after a wait of 400ms sounded at %s of %s", at, filmed.played.Length)
	}
}

func TestTheCaptionStaysWhileItsStepWaitsForASound(test *testing.T) {
	opened := openStage(test, true)
	filmed, err := opened.play(opened.plan(test, 8))
	if err != nil {
		test.Fatal(err)
	}

	frames := filmed.recorded.frames
	for frame := range frames {
		at := frames[frame].At
		if at < 150*time.Millisecond || at > 800*time.Millisecond {
			continue
		}
		if !isDark(filmed.recorded.colorAt(test, frame, 320, 309)) {
			test.Fatalf("at %s, while the step waits for its sound, no caption is drawn", at)
		}
	}
	if spoken := 7 * 60 * time.Millisecond; filmed.played.Length < spoken+500*time.Millisecond {
		test.Errorf("the scene lasted %s, less than its speech and its sound", filmed.played.Length)
	}
}

func TestAScenePlayedFromALaterStepHurriesThroughTheStepsBeforeIt(test *testing.T) {
	opened := openStage(test, false)
	scenePlay := opened.plan(test, 0)
	scenePlay.From = film.Position{Stretch: 0, Step: 2}

	filmed, err := opened.play(scenePlay)
	if err != nil {
		test.Fatal(err)
	}

	frames := filmed.recorded.frames
	for frame := range frames {
		at := frames[frame].At
		if seen := filmed.recorded.colorAt(test, frame, 320, 100); at > 150*time.Millisecond && !isBlue(seen) {
			test.Fatalf("at %s a scene played from its blue step is %v", at, seen)
		}
	}
	if blueSpeech := 15 * 60 * time.Millisecond; filmed.played.Length < blueSpeech || filmed.played.Length > blueSpeech+600*time.Millisecond {
		test.Errorf("the rest of the scene lasted %s for a speech of %s", filmed.played.Length, blueSpeech)
	}
	var sceneSet, stretchStarted time.Time
	for moment, err := range opened.stage.Perform(opened.ctx, scenePlay) {
		if err != nil {
			test.Fatal(err)
		}
		switch moment.Kind {
		case film.SceneSet:
			sceneSet = moment.At
		case film.StretchStarted:
			stretchStarted = moment.At
		}
	}
	if skipped := sceneSet.Sub(stretchStarted); skipped < 12*60*time.Millisecond || skipped > 13*60*time.Millisecond+200*time.Millisecond {
		test.Errorf("the stretch is said to have started %s before the scene was set, not by the speech skipped", skipped)
	}
}

func TestAScenePlayedFromItsEndOnlyDoesItsActionsAndDoesNotWaitForItsSpeech(test *testing.T) {
	opened := openStage(test, false)
	scenePlay := opened.plan(test, 1)
	scenePlay.From = scenePlay.End()
	began := time.Now()

	var moments []film.Moment
	for moment, err := range opened.stage.Perform(opened.ctx, scenePlay) {
		if err != nil {
			test.Fatal(err)
		}
		moments = append(moments, moment)
	}

	if took := time.Since(began); took > 2*time.Second {
		test.Errorf("hurrying through a speech of three seconds took %s", took)
	}
	if len(moments) != 1 || moments[0].Kind != film.SceneSet {
		test.Errorf("a hurried scene told of %+v", moments)
	}
	clicked, err := opened.stage.app().Locator("#done").Count()
	if err != nil || clicked != 1 {
		test.Errorf("the hurried click did not reach the page: %d, %v", clicked, err)
	}
}

func TestOneActionAtATimeIsPerformedOnTheStageWithoutAScenePlay(test *testing.T) {
	opened := openStage(test, false)
	scenePlay := opened.plan(test, 1)
	scenePlay.From = scenePlay.End()
	for _, err := range opened.stage.Perform(opened.ctx, scenePlay) {
		if err != nil {
			test.Fatal(err)
		}
	}
	browserUrl := opened.loaded.Moviefilm.Scenes[1].BrowserLayer().Browser.Url

	if err := opened.stage.Act(opened.ctx, script.OpenPage{Url: browserUrl}); err != nil {
		test.Fatal(err)
	}
	if clicked, err := opened.stage.app().Locator("#done").Count(); err != nil || clicked != 0 {
		test.Fatalf("going to %s again left %d clicks behind, %v", browserUrl, clicked, err)
	}
	for _, step := range opened.loaded.Moviefilm.Scenes[1].Steps[0].Parallel[1].Steps {
		if err := opened.stage.Act(opened.ctx, step.Act()); err != nil {
			test.Fatal(err)
		}
	}

	clicked, err := opened.stage.app().Locator("#done").Count()
	if err != nil || clicked != 1 {
		test.Errorf("the click performed alone did not reach the page: %d, %v", clicked, err)
	}
}

func TestAPerformanceThatWaitsForWhatNeverComesEndsWhenItIsCancelled(test *testing.T) {
	opened := openStage(test, false)
	ctx, cancel := context.WithCancel(opened.ctx)
	time.AfterFunc(500*time.Millisecond, cancel)
	began := time.Now()

	var playErr error
	for _, err := range opened.stage.Perform(ctx, opened.plan(test, 9)) {
		playErr = err
	}

	if playErr == nil || time.Since(began) > 3*time.Second {
		test.Errorf("after %s the performance ended with %v", time.Since(began), playErr)
	}
}

func TestLoadingTheTemplatesNamesTheFilesTheyWereBundledFrom(test *testing.T) {
	opened := openStage(test, false)

	sources, err := opened.stage.Load(opened.ctx)
	if err != nil {
		test.Fatal(err)
	}

	var names []string
	for _, source := range sources {
		if !filepath.IsAbs(source) {
			test.Errorf("the source %q is not an absolute path", source)
		}
		names = append(names, filepath.Base(source))
	}
	if strings.Join(names, " ") != "broken.tsx callout.tsx swatch.tsx window.tsx" {
		test.Errorf("the templates were bundled from %v", sources)
	}
}

func TestAResetPageRemembersNothingOfItsEarlierVisit(test *testing.T) {
	opened := openStage(test, false)
	scenePlay := opened.plan(test, 10)
	if first, err := opened.play(scenePlay); err != nil || !isYellow(first.recorded.colorAt(test, -1, 500, 100)) {
		test.Fatalf("the first visit did not show a page that was never seen: %v", err)
	}

	if err := opened.stage.ResetApp(); err != nil {
		test.Fatal(err)
	}
	again, err := opened.play(scenePlay)
	if err != nil {
		test.Fatal(err)
	}

	if seen := again.recorded.colorAt(test, -1, 500, 100); !isYellow(seen) {
		test.Errorf("after a reset the page is %v: it remembers its earlier visit", seen)
	}
}
