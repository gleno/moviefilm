package stage

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

const picturedScript = `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  pictured:
    jsx: ../mfs/pictured.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: pictured
      layers:
        - name: pictured
          template: pictured
      steps:
        - say: "A picture."
`

func TestATemplateShowsAPictureItImports(test *testing.T) {
	path := filepath.Join("testdata", "work", "pictured.jaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(picturedScript), 0o644); err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(test.Context(), time.Minute)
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
	plannedScene, err := film.PlanScene(ctx, 0, loaded.Moviefilm.Scenes[0])
	if err != nil {
		test.Fatal(err)
	}

	recorded := &_RecordedPicture{}
	if _, err := stage.PlayScene(ctx, plannedScene.ScenePlay, recorded); err != nil {
		test.Fatal(err)
	}

	if seen := recorded.colorAt(test, -1, 320, 180); !isMagenta(seen) {
		test.Errorf("the template that imports a magenta picture shows %v", seen)
	}
	sources, err := stage.Load(ctx)
	if err != nil {
		test.Fatal(err)
	}
	if !slices.ContainsFunc(sources, func(source string) bool { return filepath.Base(source) == "dot.png" }) {
		test.Errorf("the imported picture is not among the files the templates were bundled from: %v", sources)
	}
}
