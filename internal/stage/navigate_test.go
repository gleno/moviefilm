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

var leavingPages = map[string]string{
	"/leaving": pages + `<button id="go"></button><script>
document.getElementById("go").addEventListener("click", () => {
  setInterval(() => document.body.setAttribute("data-busy", String(Math.random())), 1);
  setTimeout(() => { location.href = "/arrived"; }, 60);
});
</script>`,
	"/arrived": `<!doctype html><meta charset="utf-8"><style>body { margin: 0; background: #00ff00 }</style><p>arrived</p>`,
}

const leavingScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: leaving
      layers:
        - name: app
          browser:
            url: ${config.app + "/leaving"}
            ready: "#go"
      steps:
        - parallel:
            - say: "Leaving."
            - steps:
                - click: "#go"
                - wait: {ready: "${ (text, url) => url.endsWith('/arrived') && text.includes('arrived') }"}
`

func TestAReadyFunctionOutlastsAPageThatGoesToAnother(test *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, leavingPages[request.URL.Path])
	}))
	test.Cleanup(app.Close)
	path := filepath.Join("testdata", "work", "leaving.jaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf(leavingScript, app.URL)), 0o644); err != nil {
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

	for visit := range 6 {
		recorded := &_RecordedPicture{}
		if _, err := stage.PlayScene(ctx, plannedScene.ScenePlay, recorded); err != nil {
			test.Fatalf("visit %d: the wait for the page it went to failed: %v", visit, err)
		}
		if last := recorded.colorAt(test, -1, 320, 100); !isGreen(last) {
			test.Fatalf("visit %d: the last frame is %v, not the green page it went to", visit, last)
		}
	}
}
