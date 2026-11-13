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
  output: out/film.mp4
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  screens:
    - browser:
        start: ${config.app + "/plain"}
        frame: {template: {name: counted}, selector: "#viewport"}
        steps:
          - say: "One."
    - browser:
        frame: {template: {name: counted}, selector: "#viewport"}
        steps:
          - say: "Two."
    - browser:
        frame: {template: {name: window}, selector: "#viewport"}
        steps:
          - say: "Three."
    - browser:
        frame: {template: {name: counted}, selector: "#viewport"}
        steps:
          - say: "Four."
`

func TestAFrameThatStaysFromScreenToScreenIsNotBuiltAgain(test *testing.T) {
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
	playScreens := func(screens ...int) any {
		test.Helper()
		for _, screen := range screens {
			plannedScreen, err := film.PlanScreen(ctx, loaded.Moviefilm.Screens[screen])
			if err != nil {
				test.Fatal(err)
			}
			if _, err := stage.PlayScreen(ctx, plannedScreen.ScreenPlay, &_RecordedPicture{}); err != nil {
				test.Fatal(err)
			}
		}
		mounted, err := stage.Evaluate(OnStage, "window.framesMounted")
		if err != nil {
			test.Fatal(err)
		}
		return mounted
	}

	if mounted := playScreens(0, 1); mounted != 1 {
		test.Errorf("two screens in the same frame built it %v times", mounted)
	}
	if mounted := playScreens(2, 3); mounted != 2 {
		test.Errorf("coming back to the frame after another one built it %v times in all, not twice", mounted)
	}
}
