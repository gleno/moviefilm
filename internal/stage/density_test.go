package stage

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

const denseScript = `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  swatch:
    jsx: ../mfs/swatch.tsx
    args:
      label: string?
    states: [red, blue]

moviefilm:
  size: {width: 640, height: 360}
  density: %v
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: dense
      layers:
        - name: card
          template: swatch
      steps:
        - say: "Red."
`

type _Scripted struct {
	ctx    context.Context
	loaded script.Script
}

func scriptAtDensity(test *testing.T, density float64) _Scripted {
	test.Helper()
	path := filepath.Join("testdata", "work", fmt.Sprintf("density-%v.jaml", density))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf(denseScript, density)), 0o644); err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(test.Context(), time.Minute)
	test.Cleanup(cancel)
	loaded, err := script.Load(ctx, path)
	if err != nil {
		test.Fatal(err)
	}
	ctx = ioc.WithProvided(ctx, loaded, ioc.As[speech.VoiceSynthesizer](speech.Silent{}), ioc.As[sound.Synthesizer](sound.Silent{}))
	return _Scripted{ctx: ctx, loaded: loaded}
}

func (scripted _Scripted) open(test *testing.T) *Stage {
	test.Helper()
	stage, err := Open(scripted.ctx)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { stage.Close() })
	return stage
}

func (scripted _Scripted) lastFrameFilmedOn(test *testing.T, stage *Stage) script.Size {
	test.Helper()
	plannedScene, err := film.PlanScene(scripted.ctx, 0, scripted.loaded.Moviefilm.Scenes[0])
	if err != nil {
		test.Fatal(err)
	}
	recorded := &_RecordedPicture{}
	if _, err := stage.PlayScene(scripted.ctx, plannedScene.ScenePlay, recorded); err != nil {
		test.Fatal(err)
	}
	frame, err := jpeg.DecodeConfig(bytes.NewReader(recorded.frames[len(recorded.frames)-1].Jpeg))
	if err != nil {
		test.Fatal(err)
	}
	return script.Size{Width: frame.Width, Height: frame.Height}
}

func pixelsToAPointOn(test *testing.T, stage *Stage) string {
	test.Helper()
	ratio, err := stage.Evaluate(OnStage, "window.devicePixelRatio")
	if err != nil {
		test.Fatal(err)
	}
	return fmt.Sprint(ratio)
}

func TestASceneIsFilmedAtTheFilmsDensity(test *testing.T) {
	dense := scriptAtDensity(test, 1.5)
	stage := dense.open(test)

	if frame := dense.lastFrameFilmedOn(test, stage); frame != (script.Size{Width: 960, Height: 540}) {
		test.Errorf("a 640x360 film at density 1.5 was filmed in frames of %v", frame)
	}
	if ratio := pixelsToAPointOn(test, stage); ratio != "1.5" {
		test.Errorf("the page draws %s pixels to a point, not 1.5", ratio)
	}
}

func TestAStageLoadedWithAScriptOfAnotherDensityFilmsAtThatOne(test *testing.T) {
	plain, dense := scriptAtDensity(test, 1), scriptAtDensity(test, 1.5)
	stage := plain.open(test)

	if _, err := stage.Load(dense.ctx); err != nil {
		test.Fatal(err)
	}

	if frame := dense.lastFrameFilmedOn(test, stage); frame != (script.Size{Width: 960, Height: 540}) {
		test.Errorf("after the script of density 1.5 was loaded, a frame is %v", frame)
	}
	if ratio := pixelsToAPointOn(test, stage); ratio != "1.5" {
		test.Errorf("after the script of density 1.5 was loaded, the page draws %s pixels to a point", ratio)
	}

	if _, err := stage.Load(plain.ctx); err != nil {
		test.Fatal(err)
	}

	if frame := plain.lastFrameFilmedOn(test, stage); frame != (script.Size{Width: 640, Height: 360}) {
		test.Errorf("after the script of density 1 was loaded again, a frame is %v", frame)
	}
}

func TestAWatchOfAPageThatANewDensityReplacedEndsWithoutComplaint(test *testing.T) {
	plain, dense := scriptAtDensity(test, 1), scriptAtDensity(test, 1.5)
	stage := plain.open(test)
	stopWatching, err := stage.Watch(&_RecordedPicture{})
	if err != nil {
		test.Fatal(err)
	}

	if _, err := stage.Load(dense.ctx); err != nil {
		test.Fatal(err)
	}

	if err := stopWatching(); err != nil {
		test.Errorf("ending the watch of the replaced page complained: %v", err)
	}
}
