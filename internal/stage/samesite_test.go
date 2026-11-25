package stage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

const strictCookiePage = `<!doctype html><meta charset="utf-8"><style>body { margin: 0; background: #ffff00 }</style><script>
document.cookie = "kept=yes; Path=/; SameSite=Strict";
fetch("/asked").then((answer) => answer.text()).then((seen) => {
  document.body.style.background = seen === "kept" ? "#00ff00" : "#ff0000";
  document.body.insertAdjacentHTML("beforeend", "<p id=answered>answered</p>");
});
</script>`

const strictCookieScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: strict
      layers:
        - name: app
          browser:
            url: ${config.app + "/strict"}
            ready: "#answered"
      steps:
        - say: "Kept."
`

func TestAFilmedPageKeepsACookieItSetsForItsOwnSiteOnly(test *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/asked" {
			if strings.Contains(request.Header.Get("Cookie"), "kept=yes") {
				fmt.Fprint(response, "kept")
			}
			return
		}
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, strictCookiePage)
	}))
	test.Cleanup(app.Close)
	path := filepath.Join("testdata", "work", "strict.jaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf(strictCookieScript, app.URL)), 0o644); err != nil {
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

	if last := recorded.colorAt(test, -1, 320, 100); !isGreen(last) {
		test.Errorf("the page's own request went out without its SameSite=Strict cookie: the last frame is %v, not green", last)
	}
}
