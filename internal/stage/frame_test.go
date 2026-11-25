package stage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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

const framedScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  counted:
    jsx: ../mfs/counted.tsx
  window:
    jsx: ../mfs/window.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: one
      layers:
        - name: frame
          template: counted
        - name: app
          browser:
            url: ${config.app + "/plain"}
          in: "frame #viewport"
      steps:
        - say: "One."
    - id: two
      layers:
        - keep: frame
        - keep: app
      steps:
        - say: "Two."
    - id: three
      layers:
        - name: frame
          template: window
        - keep: app
      steps:
        - say: "Three."
    - id: four
      layers:
        - name: frame
          template: counted
        - keep: app
      steps:
        - say: "Four."
`

func TestAKeptFrameLayerIsNotRebuiltAcrossScenes(test *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, appPages[request.URL.Path])
	}))
	test.Cleanup(app.Close)
	path := filepath.Join("testdata", "work", "framed.jaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf(framedScript, app.URL)), 0o644); err != nil {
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
	playScenes := func(scenes ...int) any {
		test.Helper()
		for _, sceneIndex := range scenes {
			plannedScene, err := film.PlanScene(ctx, sceneIndex, loaded.Moviefilm.Scenes[sceneIndex])
			if err != nil {
				test.Fatal(err)
			}
			if _, err := stage.PlayScene(ctx, plannedScene.ScenePlay, &_RecordedPicture{}); err != nil {
				test.Fatal(err)
			}
		}
		mounted, err := stage.Evaluate(OnStage, "window.framesMounted")
		if err != nil {
			test.Fatal(err)
		}
		return mounted
	}

	if mounted := playScenes(0, 1); mounted != 1 {
		test.Errorf("two scenes keeping the same frame built it %v times", mounted)
	}
	if mounted := playScenes(2, 3); mounted != 2 {
		test.Errorf("coming back to the frame after another one built it %v times in all, not twice", mounted)
	}
}
