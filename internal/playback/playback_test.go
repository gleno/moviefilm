package playback

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gleno/ioc"
	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

const swatchScript = `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}
templates:
  swatch: {jsx: mfs/swatch.tsx, states: [red, blue]}
moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  scenes:
    - id: one
      layers: [{name: card, template: swatch}]
      steps: [{wait: 100ms}]
`

const swatchTemplate = `export function Swatch({ state }: { state: string }) { return <div id="swatch" data-state={state} style={{ position: "absolute", inset: 0, background: state === "blue" ? "#0000ff" : "#ff0000" }} />; }`

func runTool(test *testing.T, name string, arguments ...string) {
	test.Helper()
	if complaints, err := exec.Command(name, arguments...).CombinedOutput(); err != nil {
		test.Fatalf("%s: %v\n%s", name, err, complaints)
	}
}

func writeSwatchPlayback(test *testing.T) string {
	test.Helper()
	directory := test.TempDir()
	if err := os.MkdirAll(filepath.Join(directory, "mfs"), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "mfs", "swatch.tsx"), []byte(swatchTemplate), 0o644); err != nil {
		test.Fatal(err)
	}
	scriptPath := filepath.Join(directory, "script.jaml")
	if err := os.WriteFile(scriptPath, []byte(swatchScript), 0o644); err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	loaded, err := script.Load(ctx, scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	soundtrack := filepath.Join(directory, "soundtrack.m4a")
	runTool(test, "ffmpeg", "-y", "-loglevel", "error", "-f", "lavfi", "-t", "3", "-i", "sine=frequency=440:sample_rate=44100", "-c:a", "aac", soundtrack)
	cassette := filepath.Join(directory, "cassette.mp4")
	runTool(test, "ffmpeg", "-y", "-loglevel", "error", "-f", "lavfi", "-t", "1.5", "-i", "color=c=0x00ff00:s=320x180:r=30", "-c:v", "libx264", "-pix_fmt", "yuv420p", cassette)
	mount := func(state string) []any {
		return []any{"card", "swatch", map[string]any{"args": map[string]any{}, "state": state}, nil, 10}
	}
	output := filepath.Join(directory, "out", "film.html")
	err = NewWriter().WritePlayback(ioc.WithProvided(ctx, loaded), film.Playback{
		Output:     output,
		Title:      "swatch <film>",
		Size:       loaded.Moviefilm.Size,
		FrameRate:  30,
		Length:     3 * time.Second,
		Soundtrack: soundtrack,
		Scenes: []film.PlaybackScene{
			{Id: "slides", Length: 1500 * time.Millisecond, Tape: []film.TapedCall{
				{Call: "clearLayers", Arguments: []any{[]any{}}},
				{Call: "mountLayer", Arguments: mount("red")},
				{At: time.Second, Call: "mountLayer", Arguments: mount("blue")},
				{At: 1200 * time.Millisecond, Call: "key"},
			}},
			{Id: "demo", Starts: 1500 * time.Millisecond, Length: 1500 * time.Millisecond, Cassette: &film.PictureFile{Path: cassette}, Tape: []film.TapedCall{
				{Call: "placeApp", Arguments: []any{"", "", 5}},
			}},
		},
	})
	if err != nil {
		test.Fatal(err)
	}
	return output
}

type _Watched struct {
	page     playwright.Page
	problems *[]string
	hasCodec bool
}

func watch(test *testing.T, output string) _Watched {
	test.Helper()
	driver, err := playwright.Run(&playwright.RunOptions{Browsers: []string{"chromium"}, Verbose: false})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { driver.Stop() })
	hasCodec := true
	browser, err := driver.Chromium.Launch(playwright.BrowserTypeLaunchOptions{Channel: playwright.String("chrome"), Headless: playwright.Bool(true)})
	if err != nil {
		hasCodec = false
		if browser, err = driver.Chromium.Launch(playwright.BrowserTypeLaunchOptions{Headless: playwright.Bool(true)}); err != nil {
			test.Fatal(err)
		}
	}
	test.Cleanup(func() { browser.Close() })
	page, err := browser.NewPage(playwright.BrowserNewPageOptions{Viewport: &playwright.Size{Width: 1000, Height: 700}})
	if err != nil {
		test.Fatal(err)
	}
	if err := page.Context().SetOffline(true); err != nil {
		test.Fatal(err)
	}
	problems := &[]string{}
	page.OnPageError(func(thrown error) { *problems = append(*problems, thrown.Error()) })
	page.OnConsole(func(message playwright.ConsoleMessage) {
		if message.Type() == "error" {
			*problems = append(*problems, message.Text())
		}
	})
	if _, err := page.Goto("file://" + output); err != nil {
		test.Fatal(err)
	}
	return _Watched{page: page, problems: problems, hasCodec: hasCodec}
}

func (watched _Watched) await(test *testing.T, condition string) {
	test.Helper()
	if _, err := watched.page.WaitForFunction(condition, nil, playwright.PageWaitForFunctionOptions{Timeout: playwright.Float(20000)}); err != nil {
		shown, _ := watched.page.Evaluate(`() => JSON.stringify({...document.body.dataset})`)
		test.Fatalf("waiting for %s: %v (page is %v, problems %v)", condition, err, shown, *watched.problems)
	}
}

func (watched _Watched) read(test *testing.T, expression string) any {
	test.Helper()
	answer, err := watched.page.Evaluate(expression)
	if err != nil {
		test.Fatalf("%s: %v", expression, err)
	}
	return answer
}

const (
	stageDocument = `document.querySelector("#scaler iframe").contentDocument`
	swatchState   = stageDocument + `.querySelector("#swatch")?.dataset.state`
	positionNow   = `Number(document.body.dataset.position)`
)

func TestAPlaybackPagePlaysPausesAndSeeksFromDiskWithoutANetwork(test *testing.T) {
	output := writeSwatchPlayback(test)
	written, err := os.ReadFile(output)
	if err != nil {
		test.Fatal(err)
	}
	page := string(written)
	if !strings.Contains(page, "<title>swatch &lt;film&gt;</title>") || !strings.Contains(page, `<script id="soundtrack" type="text/plain">`) || strings.Count(page, `<script class="cassette" type="text/plain">`) != 1 {
		test.Fatalf("the page misses its title, soundtrack or cassette")
	}
	for _, outside := range []string{`src="http`, `href="http`, "soundtrack.m4a", "cassette.mp4"} {
		if strings.Contains(page, outside) {
			test.Errorf("the page points outside itself: %s", outside)
		}
	}

	watched := watch(test, output)
	watched.await(test, `() => document.body.dataset.state === "paused" && `+swatchState+` === "red"`)
	if seen := watched.read(test, `document.querySelectorAll("#scaler iframe").length`); seen != 1 {
		test.Errorf("the page holds %v stages", seen)
	}
	if seen := watched.read(test, `document.getElementById("time").textContent`); seen != "0:00 / 0:03" {
		test.Errorf("the time reads %q", seen)
	}
	fits := watched.read(test, `(() => { const box = document.getElementById("scaler").getBoundingClientRect(); const screen = document.getElementById("screen").getBoundingClientRect(); return Math.abs(box.width / box.height - 640 / 360) < 0.01 && box.left >= screen.left - 1 && box.right <= screen.right + 1 && box.top >= screen.top - 1 && box.bottom <= screen.bottom + 1 && (Math.abs(box.width - screen.width) < 2 || Math.abs(box.height - screen.height) < 2); })()`)
	if fits != true {
		test.Errorf("the stage does not fit its screen")
	}

	watched.read(test, `(() => { window.keys = 0; `+stageDocument+`.defaultView.addEventListener("moviefilm:key", () => window.keys++); })()`)
	if err := watched.page.Locator("#start").Click(); err != nil {
		test.Fatal(err)
	}
	watched.await(test, `() => `+swatchState+` === "blue"`)
	if at := watched.read(test, positionNow); toFloat(at) < 1000 || toFloat(at) > 1500 {
		test.Errorf("the card turned blue at %vms, expected just after 1000ms", at)
	}
	watched.await(test, `() => `+positionNow+` > 1700 && `+stageDocument+`.querySelector("#moviefilm-app video") !== null`)
	if seen := watched.read(test, `window.keys`); seen != 1 {
		test.Errorf("the stage heard %v struck keys, expected 1", seen)
	}
	if watched.hasCodec {
		watched.await(test, `() => `+stageDocument+`.querySelector("#moviefilm-app video").currentTime > 0.1`)
		if silent := watched.read(test, `document.querySelector("audio") === null`); silent != true {
			test.Errorf("the page holds an audio element with an outside source")
		}
	}

	if err := watched.page.Keyboard().Press("Space"); err != nil {
		test.Fatal(err)
	}
	watched.await(test, `() => document.body.dataset.state === "paused"`)
	held := watched.read(test, positionNow)
	time.Sleep(400 * time.Millisecond)
	if later := watched.read(test, positionNow); later != held {
		test.Errorf("the paused film moved from %v to %v", held, later)
	}
	if watched.hasCodec {
		if paused := watched.read(test, stageDocument+`.querySelector("#moviefilm-app video").paused`); paused != true {
			test.Errorf("the cassette kept playing while paused")
		}
	}

	watched.read(test, `window.moviefilmPlayer.seek(300).then(() => window.moviefilmPlayer.settled())`)
	watched.await(test, `() => `+positionNow+` === 300 && `+swatchState+` === "red" && document.querySelectorAll("#scaler iframe").length === 1`)
	if seated := watched.read(test, stageDocument+`.querySelector("#moviefilm-app video") === null`); seated != true {
		test.Errorf("the cassette is still seated in the first scene")
	}

	if err := watched.page.Locator("#toggle").Click(); err != nil {
		test.Fatal(err)
	}
	watched.await(test, `() => document.body.dataset.state === "paused" && `+positionNow+` === 3000`)
	if seen := watched.read(test, swatchState); seen != "blue" {
		test.Errorf("the film ended with the card %v", seen)
	}
	if err := watched.page.Locator("#toggle").Click(); err != nil {
		test.Fatal(err)
	}
	watched.await(test, `() => document.body.dataset.state === "playing" && `+positionNow+` < 1000 && `+swatchState+` === "red"`)
	if len(*watched.problems) > 0 {
		test.Errorf("the page complained: %v", *watched.problems)
	}
}

func toFloat(value any) float64 {
	switch number := value.(type) {
	case float64:
		return number
	case int:
		return float64(number)
	}
	return -1
}
