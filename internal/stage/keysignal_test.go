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

const typedInAFrameScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  listening:
    jsx: ../mfs/listening.tsx

moviefilm:
  output: out/film.mp4
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  screens:
    - browser:
        start: ${config.app + "/type"}
        frame: {template: {name: listening}, selector: "#viewport"}
        steps:
          - say: "Typed."
            actions:
              - emit: {event: click, selector: "#name"}
              - emit: {event: type, text: "abc"}
              - emit: {event: key, key: Enter}
`

func TestAFrameHearsEveryKeyStruckInThePageItHolds(test *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, appPages[request.URL.Path])
	}))
	test.Cleanup(app.Close)
	path := filepath.Join("testdata", "work", "typed-in-a-frame.jaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf(typedInAFrameScript, app.URL)), 0o644); err != nil {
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
	plannedScreen, err := film.PlanScreen(ctx, loaded.Moviefilm.Screens[0])
	if err != nil {
		test.Fatal(err)
	}

	if _, err := stage.PlayScreen(ctx, plannedScreen.ScreenPlay, &_RecordedPicture{}); err != nil {
		test.Fatal(err)
	}

	heard, err := stage.Evaluate(OnStage, "window.keysHeard ?? 0")
	if err != nil {
		test.Fatal(err)
	}
	if heard != 4 {
		test.Errorf("three typed letters and Enter were heard by the frame as %v keys", heard)
	}
	typed, err := stage.app().Locator("#name").InputValue()
	if err != nil || typed != "abc" {
		test.Errorf("the page holds %q, %v", typed, err)
	}
}
