package studio

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/ffmpeg"
	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
	"github.com/gleno/moviefilm/internal/stage"
)

const swatchTemplate = `type SwatchProps = { args: { label?: string }; state: string };

export function Swatch({ args, state }: SwatchProps) {
  const background = state === "blue" ? "#0000ff" : "%s";
  return <div className="swatch" style={{ position: "absolute", inset: 0, background }}>{args.label}</div>;
}
`

const clickPage = `<!doctype html><meta charset="utf-8"><style>body { margin: 0; background: #ffff00 } #go { position: absolute; left: 200px; top: 200px; width: 100px; height: 40px }</style>
<button id="go" data-testid="go"></button><script>
document.getElementById("go").addEventListener("click", () => {
  document.body.style.background = "#00ff00";
  document.body.insertAdjacentHTML("beforeend", '<div id="done">done</div>');
});
</script>`

const studioScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

sounds:
  knock:
    description: a knock
    duration: 500ms
  music:
    description: music
    duration: 2s
    loop: true

templates:
  swatch:
    jsx: mfs/swatch.tsx
    args:
      label: string?
    states: [red, blue]

moviefilm:
  output: out/film.mp4
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  screens:
    - template:
        name: swatch
        background: {sound: music, volume: 0.5, fade: {in: 200ms, out: 300ms}}
        steps:
          - say: "Red red red."
          - say: "Blue blue <knock:0.4> blue."
            state: blue
    - browser:
        start: ${config.app + "/click"}
        ready: "#go"
        steps:
          - say: "Now it clicks."
            actions:
              - emit: {event: click, selector: "#go"}
                sound: knock
              - wait: {duration: 0s, ready: "#done"}
          - say: "It has clicked."
    - template:
        name: swatch
        steps:
          - say: "Red again."
    - browser:
        steps:
          - say: "Still the same page."
`

type _Opened struct {
	studio *Studio
	path   string
}

func writeStudioFile(test *testing.T, path string, content string) {
	test.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		test.Fatal(err)
	}
}

func openStudio(test *testing.T) _Opened {
	test.Helper()
	return openStudioWithSetup(test, "")
}

func openStudioWithSetup(test *testing.T, setup string) _Opened {
	test.Helper()
	return openSitting(test, setup, Open)
}

func openSitting(test *testing.T, setup string, open func(context.Context, Opening) (*Studio, error)) _Opened {
	test.Helper()
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		io.WriteString(response, clickPage)
	}))
	test.Cleanup(app.Close)
	work, err := filepath.Abs(filepath.Join("testdata", "work"))
	if err != nil {
		test.Fatal(err)
	}
	path := filepath.Join(work, "script.jaml")
	writeStudioFile(test, filepath.Join(work, "mfs", "swatch.tsx"), fmt.Sprintf(swatchTemplate, "#ff0000"))
	writeStudioFile(test, path, setup+fmt.Sprintf(studioScript, app.URL))
	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	studio, err := open(ctx, Opening{ScriptPath: path, Provide: func(ctx context.Context, loaded script.Script) context.Context {
		return ioc.WithProvided(ctx, loaded,
			ioc.As[speech.VoiceSynthesizer](speech.Silent{}),
			ioc.As[sound.Synthesizer](sound.Silent{}),
			ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()),
		)
	}})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { studio.Close() })
	if problem := studio.State().Problem; problem != "" {
		test.Fatal(problem)
	}
	opened := _Opened{studio: studio, path: path}
	opened.awaitStillness(ctx)
	return opened
}

func (opened _Opened) awaitStillness(ctx context.Context) {
	act(opened.studio.session, func(session *_Session) { session.awaitStillness(ctx) })
}

func colorAt(test *testing.T, shot []byte, x int, y int) color.RGBA {
	test.Helper()
	decoded, err := jpeg.Decode(bytes.NewReader(shot))
	if err != nil {
		test.Fatal(err)
	}
	red, green, blue, _ := decoded.At(x, y).RGBA()
	return color.RGBA{R: uint8(red >> 8), G: uint8(green >> 8), B: uint8(blue >> 8), A: 255}
}

func (opened _Opened) shotAt(test *testing.T, look Look) color.RGBA {
	test.Helper()
	shot, err := opened.studio.Shot(test.Context(), look)
	if err != nil {
		test.Fatal(err)
	}
	return colorAt(test, shot, 500, 100)
}

func isRed(seen color.RGBA) bool    { return seen.R > 180 && seen.G < 80 && seen.B < 80 }
func isGreen(seen color.RGBA) bool  { return seen.G > 180 && seen.R < 80 && seen.B < 80 }
func isBlue(seen color.RGBA) bool   { return seen.B > 180 && seen.R < 80 && seen.G < 80 }
func isYellow(seen color.RGBA) bool { return seen.R > 180 && seen.G > 180 && seen.B < 80 }

func (opened _Opened) eventsUntil(test *testing.T, isLast func(Event) bool, act func()) []Event {
	test.Helper()
	ctx, cancel := context.WithTimeout(test.Context(), 30*time.Second)
	defer cancel()
	listened := opened.studio.Listen(ctx)
	act()
	var events []Event
	for event := range listened {
		events = append(events, event)
		if isLast(event) {
			return events
		}
	}
	test.Fatalf("the awaited event never came; heard %d events", len(events))
	return nil
}

func hasStatus(status string) func(Event) bool {
	return func(event Event) bool { return event.Kind == stateEvent && event.State.Status == status }
}

func TestAStudioOpensPausedOnItsFirstBeatAndListsEveryBeat(test *testing.T) {
	opened := openStudio(test)

	state := opened.studio.State()

	if state.Status != pausedStatus || state.Position != (Position{}) || state.Size.Width != 640 {
		test.Errorf("the studio opened %s at %+v with size %+v", state.Status, state.Position, state.Size)
	}
	if len(state.Screens) != 4 || state.Screens[0].Kind != "template" || state.Screens[0].Name != "swatch" || state.Screens[1].Kind != "browser" {
		test.Fatalf("the screens are %+v", state.Screens)
	}
	beats := state.Screens[0].Beats
	if len(beats) != 2 || beats[0].Caption != "Red red red." || beats[1].Caption != "Blue blue blue." || beats[1].At != 0.78 {
		test.Errorf("the first screen's beats are %+v", beats)
	}
	if clicks := state.Screens[1].Beats[0]; clicks.Actions != 2 {
		test.Errorf("the clicking beat is %+v", clicks)
	}
	if first := opened.shotAt(test, Look{}); !isRed(first) {
		test.Errorf("the stage opens %v, not on the red first beat", first)
	}
}

func TestAStudioSentToABeatHoldsThereAndShowsIt(test *testing.T) {
	opened := openStudio(test)

	seen := opened.shotAt(test, Look{At: &Position{Screen: 0, Beat: 1}})

	if !isBlue(seen) {
		test.Errorf("at the blue beat the stage is %v", seen)
	}
	time.Sleep(300 * time.Millisecond)
	if state := opened.studio.State(); state.Status != pausedStatus || state.Position != (Position{Screen: 0, Beat: 1}) {
		test.Errorf("the studio is %s at %+v", state.Status, state.Position)
	}
}

func TestAPlayingStudioSoundsItsVoicesAndSoundsAndSaysWhenItHasEnded(test *testing.T) {
	opened := openStudio(test)

	events := opened.eventsUntil(test, hasStatus(endedStatus), func() { opened.studio.Play() })

	heard := map[string]int{}
	for _, event := range events {
		heard[event.Kind]++
		if event.Clip != "" {
			if _, isKept := opened.studio.Clip(event.Clip); !isKept {
				test.Errorf("the %s event names the clip %s, which the studio does not keep", event.Kind, event.Clip)
			}
		}
	}
	if heard[voiceEvent] != 5 || heard[soundEvent] != 1 || heard[bedEvent] != 1 || heard[bedEndEvent] != 1 {
		test.Errorf("a film of five stretches, one clicked sound and one background was heard as %v", heard)
	}
	for _, event := range events {
		if event.Kind == bedEvent && (event.Volume != 0.5 || !event.Loop || event.Fade != 0.2) {
			test.Errorf("the background began as %+v", event)
		}
		if event.Kind == bedEndEvent && event.Fade != 0.3 {
			test.Errorf("the background ended as %+v", event)
		}
		if event.Kind == voiceEvent && len(event.Sounds) == 1 && (event.Sounds[0].Volume != 0.4 || event.Sounds[0].Delay < 1.3 || event.Sounds[0].Delay > 1.4) {
			test.Errorf("the marked sound is cued as %+v", event.Sounds[0])
		}
	}
	if last := opened.shotAt(test, Look{}); !isGreen(last) {
		test.Errorf("after the film the stage is %v, not the clicked page", last)
	}
}

func TestTheBedOfAPlayingStudioFinishesFadingWhenItsScreenEnds(test *testing.T) {
	opened := openStudio(test)
	screenLength := opened.studio.State().Screens[0].Length

	events := opened.eventsUntil(test, func(event Event) bool { return event.Kind == bedEndEvent }, func() { opened.studio.Play() })

	if ending := events[len(events)-1]; math.Abs(ending.Delay+ending.Fade-screenLength) > 0.05 || ending.Fade != 0.3 {
		test.Errorf("a bed under a screen of %.2fs with a fade out of 0.3s is told to end as %+v", screenLength, ending)
	}
}

func TestABedSharedByNeighbouringScreensIsToldToEndOnlyOnTheLast(test *testing.T) {
	shared := &film.Bed{Cue: film.Cue{Volume: 1}, Fade: script.Fade{Out: script.Duration(500 * time.Millisecond)}}
	stretches := []film.Stretch{{Length: time.Second, Linger: time.Second, Steps: []film.StepPlay{{}}}, {Length: 2 * time.Second, Steps: []film.StepPlay{{}}}}
	onTheBed := film.PlannedScreen{ScreenPlay: film.ScreenPlay{Stretches: stretches}, Heard: make([]film.Heard, 2), Bed: shared}
	show := &_Show{plannedScreens: []film.PlannedScreen{onTheBed, onTheBed, {ScreenPlay: film.ScreenPlay{Stretches: stretches[:1]}, Heard: make([]film.Heard, 1)}}}

	for _, event := range show.heardFrom(_PlayingStretch{screen: 0, stretch: 0}, 0) {
		if event.Kind == bedEndEvent {
			test.Errorf("the first screen of a shared bed ends it as %+v", event)
		}
	}
	heard := show.heardFrom(_PlayingStretch{screen: 1, stretch: 0}, 500*time.Millisecond)
	if len(heard) != 2 || heard[1].Kind != bedEndEvent || heard[1].Delay != 3 || heard[1].Fade != 0.5 {
		test.Errorf("half a second into the last screen of a shared bed, it is told %+v", heard)
	}
}

func TestASoundToldAheadOfItsMomentIsCuedAfterTheWaitThatIsLeft(test *testing.T) {
	run := &_Run{situation: newSituation(), clock: newPausedClock(), show: &_Show{plannedScreens: []film.PlannedScreen{{}}}}
	ctx, cancel := context.WithTimeout(test.Context(), 5*time.Second)
	defer cancel()
	listened := run.situation.audience.listenAfter(ctx, nil)
	key := script.SoundCue{Sound: "key", Volume: 0.2}

	run.follow(0, film.Moment{Kind: film.ActionSounded, At: run.clock.Now(), SoundCue: key})
	run.follow(0, film.Moment{Kind: film.ActionSounded, At: run.clock.Now().Add(300 * time.Millisecond), SoundCue: key})

	now, later := <-listened, <-listened
	if now.Kind != soundEvent || now.Delay != 0 || now.Volume != 0.2 {
		test.Errorf("a sound told at its moment is cued as %+v", now)
	}
	if later.Kind != soundEvent || later.Delay != 0.3 {
		test.Errorf("a sound told 300ms ahead is cued as %+v", later)
	}
}

func TestAStudioPlayedFromALaterBeatSkipsTheSpeechBeforeIt(test *testing.T) {
	opened := openStudio(test)

	isSkippedInto := func(event Event) bool { return event.Kind == voiceEvent && event.Offset > 0 }
	events := opened.eventsUntil(test, isSkippedInto, func() {
		opened.studio.Goto(test.Context(), Position{Screen: 0, Beat: 1})
	})

	if voice := events[len(events)-1]; voice.Offset != 0.78 || voice.Clip == "" {
		test.Errorf("from the blue beat the voice is cued as %+v", voice)
	}
	if opening := events[2:4]; opening[0].Kind != bedEvent || opening[1].Kind != voiceEvent || opening[1].Offset != 0 {
		test.Errorf("a listener who comes to a studio holding at its first beat is first told %+v", opening)
	}
}

func TestAListenerWhoComesLateIsToldWhatIsSoundingNow(test *testing.T) {
	opened := openStudio(test)
	opened.studio.Goto(test.Context(), Position{Screen: 0, Beat: 1})
	opened.awaitStillness(test.Context())

	ctx, cancel := context.WithCancel(test.Context())
	defer cancel()
	listened := opened.studio.Listen(ctx)

	told := []Event{<-listened, <-listened, <-listened, <-listened, <-listened}
	if told[0].Kind != stateEvent || told[1].Kind != hushEvent || told[2].Kind != bedEvent || told[3].Kind != voiceEvent || told[4].Kind != bedEndEvent {
		test.Fatalf("a late listener is told %+v", told)
	}
	if voice := told[3]; voice.Offset != 0.78 || len(voice.Sounds) != 1 || voice.Sounds[0].Delay < 0.5 || voice.Sounds[0].Delay > 0.6 {
		test.Errorf("the voice that is sounding is cued as %+v", voice)
	}
	if left := told[0].State.Screens[0].Length - 0.78; math.Abs(told[4].Delay+told[4].Fade-left) > 0.05 || told[4].Fade != 0.3 {
		test.Errorf("with %.2fs of the screen left, the bed is told to end as %+v", left, told[4])
	}
}

func TestAPausedStudioDoesNotMoveOnAndAResumedOneDoes(test *testing.T) {
	opened := openStudio(test)
	opened.studio.Goto(test.Context(), Position{Screen: 2, Beat: 0})

	time.Sleep(900 * time.Millisecond)
	if state := opened.studio.State(); state.Status != pausedStatus || state.Position.Screen != 2 {
		test.Fatalf("a paused studio is %s at %+v", state.Status, state.Position)
	}

	opened.eventsUntil(test, hasStatus(endedStatus), func() { opened.studio.Play() })
}

func TestAnEditedTemplateIsTakenUpWithoutRestarting(test *testing.T) {
	opened := openStudio(test)
	if before := opened.shotAt(test, Look{}); !isRed(before) {
		test.Fatalf("before the edit the stage is %v", before)
	}

	writeStudioFile(test, filepath.Join(filepath.Dir(opened.path), "mfs", "swatch.tsx"), fmt.Sprintf(swatchTemplate, "#00ff00"))

	if after := opened.shotAt(test, Look{}); !isGreen(after) {
		test.Errorf("after the edit the stage is %v", after)
	}
}

func TestAnEditedTemplateReachesAWatcherWhoAsksNothing(test *testing.T) {
	opened := openStudio(test)

	wasLoading := false
	reloaded := func(event Event) bool {
		wasLoading = wasLoading || hasStatus(loadingStatus)(event)
		return wasLoading && hasStatus(pausedStatus)(event)
	}
	opened.eventsUntil(test, reloaded, func() {
		writeStudioFile(test, filepath.Join(filepath.Dir(opened.path), "mfs", "swatch.tsx"), fmt.Sprintf(swatchTemplate, "#00ff00"))
	})

	opened.awaitStillness(test.Context())
	shot, err := opened.studio.session.stage.Shot()
	if err != nil {
		test.Fatal(err)
	}
	if seen := colorAt(test, shot, 500, 100); !isGreen(seen) {
		test.Errorf("the watcher sees %v", seen)
	}
}

func TestABrokenScriptIsExplainedAndAMendedOnePlaysAgain(test *testing.T) {
	opened := openStudio(test)
	written, err := os.ReadFile(opened.path)
	if err != nil {
		test.Fatal(err)
	}

	writeStudioFile(test, opened.path, strings.Replace(string(written), "state: blue", "state: purple", 1))
	opened.studio.Settle(test.Context())

	if state := opened.studio.State(); state.Status != brokenStatus || !strings.Contains(state.Problem, `the template declares no state "purple"`) {
		test.Fatalf("a broken script left the studio %s: %s", state.Status, state.Problem)
	}
	if _, err := opened.studio.Shot(test.Context(), Look{}); err == nil {
		test.Errorf("a shot of a broken script was handed out")
	}

	writeStudioFile(test, opened.path, string(written))
	opened.studio.Settle(test.Context())

	if state := opened.studio.State(); state.Status != pausedStatus || state.Problem != "" {
		test.Errorf("the mended script left the studio %s: %s", state.Status, state.Problem)
	}
}

func TestABrokenTemplateIsExplainedWithItsFileAndLine(test *testing.T) {
	opened := openStudio(test)
	template := filepath.Join(filepath.Dir(opened.path), "mfs", "swatch.tsx")

	writeStudioFile(test, template, "export function Swatch() {\n  return <div>\n}\n")
	opened.studio.Settle(test.Context())
	state := opened.studio.State()

	if state.Status != brokenStatus || !strings.Contains(state.Problem, "swatch.tsx:") {
		test.Fatalf("a template that does not compile left the studio %s: %s", state.Status, state.Problem)
	}

	writeStudioFile(test, template, fmt.Sprintf(swatchTemplate, "#ff0000"))
	if mended := opened.shotAt(test, Look{}); !isRed(mended) {
		test.Errorf("the mended template shows %v", mended)
	}
}

func TestGoingIntoABrowserScreenDoesTheActionsBeforeTheBeat(test *testing.T) {
	opened := openStudio(test)

	if clicked := opened.shotAt(test, Look{At: &Position{Screen: 1, Beat: 1}}); !isGreen(clicked) {
		test.Errorf("at the beat after the click the page is %v", clicked)
	}
	if fresh := opened.shotAt(test, Look{At: &Position{Screen: 1, Beat: 0}}); !isGreen(fresh) && !isYellow(fresh) {
		test.Errorf("back at the clicking beat the page is %v", fresh)
	}
}

func TestGoingToABrowserScreenThatContinuesAnEarlierOneReplaysTheEarlierOne(test *testing.T) {
	opened := openStudio(test)

	if continued := opened.shotAt(test, Look{At: &Position{Screen: 3, Beat: 0}}); !isGreen(continued) {
		test.Errorf("the screen that continues the clicked page shows %v", continued)
	}
}

func TestAShotCanLetTheBeatPlayForAWhileFirst(test *testing.T) {
	opened := openStudio(test)

	if early := opened.shotAt(test, Look{At: &Position{}, After: 200 * time.Millisecond}); !isRed(early) {
		test.Errorf("200ms into the red beat the stage is %v", early)
	}
	if later := opened.shotAt(test, Look{After: 900 * time.Millisecond}); !isBlue(later) {
		test.Errorf("900ms later the stage is %v", later)
	}
}

func TestAStripShowsTheScreenAsItPlays(test *testing.T) {
	opened := openStudio(test)

	strip, err := opened.studio.Strip(test.Context(), Strip{At: &Position{}, Every: 400 * time.Millisecond, Length: 1200 * time.Millisecond})
	if err != nil {
		test.Fatal(err)
	}

	sheet, err := jpeg.Decode(bytes.NewReader(strip))
	if err != nil {
		test.Fatal(err)
	}
	if size := sheet.Bounds().Size(); size.X != 4*thumbnailWidth || size.Y != thumbnailWidth*360/640+labelHeight {
		test.Fatalf("a strip of four shots is %v", size)
	}
	if first, last := colorAt(test, strip, 240, 100), colorAt(test, strip, 3*thumbnailWidth+240, 100); !isRed(first) || !isBlue(last) {
		test.Errorf("the strip begins %v and ends %v", first, last)
	}
	if _, err := opened.studio.Strip(test.Context(), Strip{Every: 10 * time.Millisecond, Length: time.Second}); err == nil {
		test.Errorf("a strip of a shot every 10ms was accepted")
	}
}

func TestOneTemplateCanBeShownAloneOutsideTheScript(test *testing.T) {
	opened := openStudio(test)

	if err := opened.studio.ShowAlone(stage.Shown{Template: "swatch", TemplateChange: film.TemplateChange{State: "blue", Arguments: map[string]any{"label": "alone"}}}); err != nil {
		test.Fatal(err)
	}

	if seen := opened.shotAt(test, Look{}); !isBlue(seen) {
		test.Errorf("the template shown alone is %v", seen)
	}
	if state := opened.studio.State(); state.Status != showingStatus {
		test.Errorf("the studio is %s", state.Status)
	}
	if err := opened.studio.ShowAlone(stage.Shown{Template: "swatsh"}); err == nil || !strings.Contains(err.Error(), "[swatch]") {
		test.Errorf("an unknown template was answered with %v", err)
	}
}

func TestInspectingSaysWhatIsOnTheStageAndInTheFilmedPage(test *testing.T) {
	opened := openStudio(test)

	outline, err := opened.studio.Inspect(test.Context(), Question{Side: stage.OnStage})
	if err != nil {
		test.Fatal(err)
	}
	if written := fmt.Sprint(outline); !strings.Contains(written, "div.swatch 0,0 640x360") {
		test.Errorf("the outline of the stage is %s", written)
	}

	opened.studio.Goto(test.Context(), Position{Screen: 1, Beat: 1})
	found, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Selector: "[data-testid]"})
	if err != nil {
		test.Fatal(err)
	}
	if written := fmt.Sprint(found); !strings.Contains(written, "button#go[data-testid=go]") || !strings.Contains(written, "200,200 100x40") {
		test.Errorf("the filmed page's marked elements are %s", written)
	}
	title, err := opened.studio.Evaluate(test.Context(), Question{Side: stage.InApp, Expression: "document.getElementById('done').textContent"})
	if err != nil || title != "done" {
		test.Errorf("evaluating in the filmed page answered %v, %v", title, err)
	}
}

func TestTheStudioAnswersOverHttp(test *testing.T) {
	opened := openStudio(test)
	handler, err := opened.studio.Handler()
	if err != nil {
		test.Fatal(err)
	}
	server := httptest.NewServer(handler)
	test.Cleanup(server.Close)
	get := func(path string) (*http.Response, []byte) {
		response, err := http.Get(server.URL + path)
		if err != nil {
			test.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			test.Fatal(err)
		}
		return response, body
	}

	if _, page := get("/"); !strings.Contains(string(page), "moviefilm preview") || strings.Contains(string(page), "/*PREVIEW*/") || !strings.Contains(string(page), "EventSource") {
		test.Errorf("the preview page is %d bytes and lacks its script", len(page))
	}
	if _, help := get("/help"); !strings.Contains(string(help), "/strip?") {
		test.Errorf("the help is %s", help)
	}
	var state State
	if _, written := get("/goto?at=0.1"); json.Unmarshal(written, &state) != nil || state.Position != (Position{Screen: 0, Beat: 1}) || state.Status != pausedStatus {
		test.Errorf("going to 0.1 answered %s", written)
	}
	if response, shot := get("/shot"); response.Header.Get("Content-Type") != "image/jpeg" || !isBlue(colorAt(test, shot, 500, 100)) {
		test.Errorf("the shot is %s of %d bytes", response.Header.Get("Content-Type"), len(shot))
	}
	if response, refusal := get("/goto?at=soon"); response.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(refusal), "is not a position") {
		test.Errorf("a position that cannot be read was answered %d: %s", response.StatusCode, refusal)
	}
	if response, refusal := get("/act?do=" + url.QueryEscape(`{emit: {event: hover}}`)); response.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(refusal), "hover") {
		test.Errorf("an action nobody knows was answered %d: %s", response.StatusCode, refusal)
	}
	if _, found := get("/inspect?selector=.swatch"); !strings.Contains(string(found), `"found":1`) || !strings.Contains(string(found), "rgb(0, 0, 255)") {
		test.Errorf("inspecting the swatch answered %s", found)
	}
	response, frame := get("/frame")
	if number := response.Header.Get("X-Frame"); number == "" || number == "0" || !isBlue(colorAt(test, frame, 500, 100)) {
		test.Errorf("the newest frame is number %q", number)
	}
	waited := make(chan []byte, 1)
	go func() {
		_, next := get("/frame?after=" + response.Header.Get("X-Frame"))
		waited <- next
	}()
	select {
	case <-waited:
		test.Errorf("a frame newer than the newest was handed out while the picture stood still")
	case <-time.After(300 * time.Millisecond):
	}
	get("/goto?at=0.0")
	if next := <-waited; !isRed(colorAt(test, next, 500, 100)) && !isBlue(colorAt(test, next, 500, 100)) {
		test.Errorf("the next frame is neither beat's colour")
	}
	if _, clip := get("/clip/" + state.Clips[0]); len(clip) == 0 {
		test.Errorf("the first clip is empty")
	}
}

func TestGoingElsewhereLeavesNoPointerBehind(test *testing.T) {
	opened := openStudio(test)
	if _, err := opened.studio.Evaluate(test.Context(), Question{Side: stage.OnStage, Expression: `window.moviefilm.movePointer({visible: true, x: 100, y: 100, glide: 0})`}); err != nil {
		test.Fatal(err)
	}

	opened.studio.Goto(test.Context(), Position{Screen: 2, Beat: 0})

	opacity, err := opened.studio.Evaluate(test.Context(), Question{Side: stage.OnStage, Expression: `document.getElementById("moviefilm-pointer").style.opacity`})
	if err != nil || opacity != "0" {
		test.Errorf("after going elsewhere the pointer's opacity is %v, %v", opacity, err)
	}
}

func TestClosingTheStudioEndsWhatItsSetupServesBeforeItReturns(test *testing.T) {
	opened := openStudioWithSetup(test, `
setup:
  - cmd: "sleep 30 & echo $! > child; echo up; wait"
    serve: true
    ready: "up"
`)
	written, err := os.ReadFile(filepath.Join(filepath.Dir(opened.path), "child"))
	if err != nil {
		test.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(written)))
	if err != nil {
		test.Fatal(err)
	}

	opened.studio.Close()

	if state, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(child)).Output(); len(state) > 0 && !strings.HasPrefix(string(state), "Z") {
		test.Errorf("the served child %d outlived the studio in state %q", child, strings.TrimSpace(string(state)))
	}
	if _, err := opened.studio.Shot(test.Context(), Look{}); err == nil {
		test.Errorf("a closed studio still took a shot")
	}
}

func TestAServedCommandThatEndsWhilePreviewingBreaksTheStudio(test *testing.T) {
	opened := openStudioWithSetup(test, `
setup:
  - cmd: "echo up; sleep 1; echo then it died; exit 1"
    serve: true
    ready: "up"
`)

	events := opened.eventsUntil(test, hasStatus(brokenStatus), func() {})

	if problem := events[len(events)-1].State.Problem; !strings.Contains(problem, "setup[0]") || !strings.Contains(problem, "then it died") {
		test.Errorf("the studio broke with %q", problem)
	}
}

func TestOneActionCanBePerformedOutsideTheScript(test *testing.T) {
	opened := openStudio(test)
	if clicked := opened.shotAt(test, Look{At: &Position{Screen: 3, Beat: 0}}); !isGreen(clicked) {
		test.Fatalf("the page that was clicked is %v", clicked)
	}

	if err := opened.studio.PerformAction(test.Context(), `{navigate: "${config.app + '/again'}"}`); err != nil {
		test.Fatal(err)
	}
	if fresh := opened.shotAt(test, Look{}); !isYellow(fresh) {
		test.Errorf("after going to the page again it is %v", fresh)
	}
	if err := opened.studio.PerformAction(test.Context(), `{emit: {event: click, selector: "#go"}}`); err != nil {
		test.Fatal(err)
	}
	if clicked := opened.shotAt(test, Look{}); !isGreen(clicked) {
		test.Errorf("after the click the page is %v", clicked)
	}
	if state := opened.studio.State(); state.Status != pausedStatus || state.Position != (Position{Screen: 3, Beat: 0}) {
		test.Errorf("an action outside the script left the studio %s at %+v", state.Status, state.Position)
	}
	if err := opened.studio.PerformAction(test.Context(), `{emit: {event: hover, selector: "#go"}}`); err == nil || !strings.Contains(err.Error(), "hover") {
		test.Errorf("an action nobody knows was answered with %v", err)
	}
}

func TestAStudioOnItsWayToABeatSaysSoAndAnswersOnceItIsThere(test *testing.T) {
	opened := openStudio(test)
	there := Position{Screen: 3, Beat: 0}
	wasOnItsWay := false
	isThere := func(event Event) bool {
		if event.Kind != stateEvent {
			return false
		}
		wasOnItsWay = wasOnItsWay || (event.State.Status == loadingStatus && event.State.Note == "going to the beat")
		return wasOnItsWay && event.State.Status == pausedStatus && event.State.Position == there
	}

	opened.eventsUntil(test, isThere, func() {
		opened.studio.Goto(test.Context(), there)
		if state := opened.studio.State(); state.Status != pausedStatus || state.Position != there {
			test.Errorf("going to a beat answered while the studio was %s at %+v", state.Status, state.Position)
		}
	})
}

func TestAnEditedDensityIsTakenUpWithoutRestarting(test *testing.T) {
	opened := openStudio(test)
	written, err := os.ReadFile(opened.path)
	if err != nil {
		test.Fatal(err)
	}

	writeStudioFile(test, opened.path, strings.Replace(string(written), "fps: 30", "fps: 30\n  density: 2", 1))

	shot, err := opened.studio.Shot(test.Context(), Look{})
	if err != nil {
		test.Fatal(err)
	}
	if picture, err := jpeg.DecodeConfig(bytes.NewReader(shot)); err != nil || picture.Width != 1280 || picture.Height != 720 {
		test.Errorf("after the density became 2, a shot of the 640x360 stage is %dx%d (%v)", picture.Width, picture.Height, err)
	}
	if seen := colorAt(test, shot, 1000, 200); !isRed(seen) {
		test.Errorf("after the density became 2, the stage is %v", seen)
	}
}

func TestAWatcherStillSeesTheStageAfterItsDensityWasEdited(test *testing.T) {
	opened := openStudio(test)
	written, err := os.ReadFile(opened.path)
	if err != nil {
		test.Fatal(err)
	}
	writeStudioFile(test, opened.path, strings.Replace(string(written), "fps: 30", "fps: 30\n  density: 2", 1))
	if _, err := opened.studio.Shot(test.Context(), Look{}); err != nil {
		test.Fatal(err)
	}
	audience := opened.studio.situation.audience
	audience.lock.Lock()
	watched := audience.lastFrame.number
	audience.lock.Unlock()

	if err := opened.studio.Goto(test.Context(), Position{Screen: 0, Beat: 1}); err != nil {
		test.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(test.Context(), 20*time.Second)
	defer cancel()
	frame, err := audience.frameAfter(ctx, watched)
	if err != nil {
		test.Fatalf("the watcher saw nothing of the blue beat at the new density: %v", err)
	}
	if picture, err := jpeg.DecodeConfig(bytes.NewReader(frame.jpeg)); err != nil || picture.Width != 640 || picture.Height != 360 {
		test.Errorf("the watcher of the 640x360 stage at density 2 is shown a frame of %dx%d (%v)", picture.Width, picture.Height, err)
	}
}
