package stage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
)

type _CassetteAssembler struct {
	lock   sync.Mutex
	opened map[string]*_RecordedPicture
	files  map[string]film.PictureFile
}

func (assembler *_CassetteAssembler) OpenPicture(_ context.Context, pictureFile film.PictureFile) (film.Picture, error) {
	assembler.lock.Lock()
	defer assembler.lock.Unlock()
	if assembler.opened == nil {
		assembler.opened = map[string]*_RecordedPicture{}
		assembler.files = map[string]film.PictureFile{}
	}
	recorded := &_RecordedPicture{}
	assembler.opened[pictureFile.Path] = recorded
	assembler.files[pictureFile.Path] = pictureFile
	return recorded, nil
}

func (assembler *_CassetteAssembler) AssembleFilm(context.Context, film.Assembly) error { return nil }

const tapedScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  window: {jsx: mfs/window.tsx}
  swatch: {jsx: mfs/swatch.tsx, states: [red, blue]}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: slides
      layers:
        - name: card
          template: swatch
          state: red
      steps:
        - wait: 500ms
        - layer: {name: card, state: blue}
        - wait: 500ms
    - id: demo
      layers:
        - name: frame
          template: window
        - name: app
          browser:
            url: ${config.app}
            ready: "#shown"
          in: "frame #viewport"
        - name: cover
          template: swatch
          state: blue
          place: {size: {width: 100, height: 60}, x: 270, y: 150, of: top left}
      steps:
        - wait: 400ms
`

func TestATapedSceneRecordsItsStageCallsAtTheirFilmTimesAndFilmsTheAppAloneIntoACassette(test *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, `<!doctype html><style>html, body { margin: 0; height: 100%; background: #00ff00 }</style><p id="shown">.</p>`)
	}))
	test.Cleanup(server.Close)
	opened, dir := openInlineStage(test, fmt.Sprintf(tapedScript, server.URL), map[string]string{
		"mfs/window.tsx": `export function Window() { return <div style={{ position: "absolute", inset: 0, background: "#ff0000" }}><div id="viewport" style={{ position: "absolute", inset: 100 }} /></div>; }`,
		"mfs/swatch.tsx": `export function Swatch({ state }: { state: string }) { return <div style={{ position: "absolute", inset: 0, background: state === "blue" ? "#0000ff" : "#ff0000" }} />; }`,
	})
	assembler := &_CassetteAssembler{}
	ctx := ioc.WithProvided(opened.ctx, ioc.As[film.FilmAssembler](assembler))

	slides, err := film.PlanScene(ctx, 0, opened.loaded.Moviefilm.Scenes[0])
	if err != nil {
		test.Fatal(err)
	}
	slides.ScenePlay.Taped = true
	played, err := opened.stage.PlayScene(ctx, slides.ScenePlay, &_RecordedPicture{})
	if err != nil {
		test.Fatal(err)
	}
	if played.Cassette != nil {
		test.Errorf("a scene without a browser layer got a cassette %v", played.Cassette)
	}
	var mounts []time.Duration
	for _, taped := range played.Tape {
		if taped.Call == "measureInLayer" || taped.Call == "audit" || taped.Call == "raiseApp" {
			test.Errorf("a read-only call was taped: %s", taped.Call)
		}
		if taped.Call == "mountLayer" && taped.Arguments[0] == "card" {
			mounts = append(mounts, taped.At)
		}
	}
	if len(mounts) != 2 || mounts[0] != 0 || mounts[1] < 450*time.Millisecond || mounts[1] > 600*time.Millisecond {
		test.Errorf("the card was mounted at %v, expected at 0s and about 500ms", mounts)
	}
	if !slices.IsSortedFunc(played.Tape, func(left film.TapedCall, right film.TapedCall) int { return int(left.At - right.At) }) {
		test.Errorf("the tape is out of order: %v", played.Tape)
	}

	demo, err := film.PlanScene(ctx, 1, opened.loaded.Moviefilm.Scenes[1])
	if err != nil {
		test.Fatal(err)
	}
	demo.ScenePlay.Taped = true
	demo.ScenePlay.CassettePath = dir + "/cassette.mp4"
	whole := &_RecordedPicture{}
	played, err = opened.stage.PlayScene(ctx, demo.ScenePlay, whole)
	if err != nil {
		test.Fatal(err)
	}
	if played.Cassette == nil || played.Cassette.Size.Width != 440 || played.Cassette.Size.Height != 160 || played.Cassette.FrameRate != 30 {
		test.Fatalf("the cassette is %+v, expected a 440x160 picture at 30fps", played.Cassette)
	}
	cassette := assembler.opened[demo.ScenePlay.CassettePath]
	if len(cassette.frames) != len(whole.frames) {
		test.Errorf("the cassette has %d frames, the scene has %d", len(cassette.frames), len(whole.frames))
	}
	for index := range cassette.frames {
		if cassette.frames[index].At != whole.frames[index].At {
			test.Fatalf("cassette frame %d is at %s, the scene's is at %s", index, cassette.frames[index].At, whole.frames[index].At)
		}
		if seen := cassette.colorAt(test, index, 220, 80); !isGreen(seen) {
			test.Fatalf("cassette frame %d shows %v where the cover sits over the app, expected the app's green", index, seen)
		}
	}
	if seen := whole.colorAt(test, -1, 320, 180); !isBlue(seen) {
		test.Errorf("the film shows %v where the cover sits, expected blue: the app was left raised", seen)
	}
	if opened.stage.recordingNow() != nil {
		test.Errorf("the stage is still recording after the scene")
	}
}

func TestPlaybackScriptsCarryTheClockAndTheTemplates(test *testing.T) {
	opened, _ := openInlineStage(test, `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}
templates:
  swatch: {jsx: mfs/swatch.tsx}
moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  scenes:
    - id: one
      layers: [{name: card, template: swatch}]
      steps: [{wait: 100ms}]
`, map[string]string{"mfs/swatch.tsx": `export function Swatch() { return <div id="unmistakable-swatch" />; }`})
	scripts, err := PlaybackScriptsOf(opened.ctx, opened.loaded)
	if err != nil {
		test.Fatal(err)
	}
	if !strings.Contains(scripts.Clock, "moviefilmClock") || !strings.Contains(scripts.Bundle, "unmistakable-swatch") || !strings.Contains(scripts.Bundle, "raiseApp") {
		test.Errorf("the playback scripts miss the clock or the templates")
	}
}
