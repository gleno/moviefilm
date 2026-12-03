package playback

import (
	"context"
	"encoding/base64"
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

var tinyPng = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
	0xde, 0x00, 0x00, 0x00, 0x0c, 0x49, 0x44, 0x41, 0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
	0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d, 0xb0, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e,
	0x44, 0xae, 0x42, 0x60, 0x82,
}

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

	mount := func(state string) []any {
		return []any{"card", "swatch", map[string]any{"args": map[string]any{}, "state": state}, nil, 10}
	}
	demoCassette := &film.DomCassette{
		Events: []film.CassetteEvent{
			{
				At:   0,
				Kind: "snapshot",
				Data: map[string]any{
					"base": "http://localhost:9999/",
					"root": map[string]any{
						"id":  1,
						"t":   "el",
						"tag": "html",
						"kids": []any{
							map[string]any{
								"id":  2,
								"t":   "el",
								"tag": "head",
								"kids": []any{
									map[string]any{
										"id":  3,
										"t":   "el",
										"tag": "style",
										"css": `body { margin: 0; background: #fff } #btn:hover, #btn.mf-hover { color: rgb(255, 0, 0); }`,
									},
								},
							},
							map[string]any{
								"id":  4,
								"t":   "el",
								"tag": "body",
								"kids": []any{
									map[string]any{"id": 5, "t": "el", "tag": "img", "attrs": map[string]any{"id": "pic", "src": "mf-asset://abc123def456"}},
									map[string]any{"id": 6, "t": "el", "tag": "input", "attrs": map[string]any{"id": "name"}, "val": ""},
									map[string]any{"id": 7, "t": "el", "tag": "button", "attrs": map[string]any{"id": "btn"}, "kids": []any{map[string]any{"id": 8, "t": "txt", "v": "Go"}}},
									map[string]any{"id": 9, "t": "el", "tag": "div", "attrs": map[string]any{"id": "answer"}},
								},
							},
						},
					},
				},
			},
			{
				At:   250 * time.Millisecond,
				Kind: "input",
				Data: map[string]any{"id": 6, "val": "Ada"},
			},
			{
				At:   350 * time.Millisecond,
				Kind: "state",
				Data: map[string]any{"hover": []any{7, 4, 1}},
			},
			{
				At:   400 * time.Millisecond,
				Kind: "mutation",
				Data: map[string]any{
					"adds": []any{
						map[string]any{
							"parent": 9,
							"next":   nil,
							"node": map[string]any{
								"id":    10,
								"t":     "el",
								"tag":   "p",
								"attrs": map[string]any{"id": "greeting"},
								"kids":  []any{map[string]any{"id": 11, "t": "txt", "v": "Hello, Ada!"}},
							},
						},
					},
				},
			},
		},
	}

	output := filepath.Join(directory, "out", "film.html")
	err = NewWriter().WritePlayback(ioc.WithProvided(ctx, loaded), film.Playback{
		Output:     output,
		Title:      "swatch <film>",
		Size:       loaded.Moviefilm.Size,
		FrameRate:  30,
		Length:     3 * time.Second,
		Soundtrack: soundtrack,
		Assets: map[string]film.CassetteAsset{
			"abc123def456": {Mime: "image/png", Data: base64.StdEncoding.EncodeToString(tinyPng)},
		},
		Scenes: []film.PlaybackScene{
			{Id: "slides", Length: 1500 * time.Millisecond, Tape: []film.TapedCall{
				{Call: "clearLayers", Arguments: []any{[]any{}}},
				{Call: "mountLayer", Arguments: mount("red")},
				{At: time.Second, Call: "mountLayer", Arguments: mount("blue")},
				{At: 1200 * time.Millisecond, Call: "key"},
			}},
			{Id: "demo", Starts: 1500 * time.Millisecond, Length: 1500 * time.Millisecond, Cassette: demoCassette, Tape: []film.TapedCall{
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
}

func watch(test *testing.T, output string) _Watched {
	test.Helper()
	driver, err := playwright.Run(&playwright.RunOptions{Browsers: []string{"chromium"}, Verbose: false})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { driver.Stop() })
	browser, err := driver.Chromium.Launch(playwright.BrowserTypeLaunchOptions{Channel: playwright.String("chrome"), Headless: playwright.Bool(true)})
	if err != nil {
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
	return _Watched{page: page, problems: problems}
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
	stageDocument    = `document.querySelector("#scaler iframe").contentDocument`
	cassetteDocument = stageDocument + `.querySelector("#moviefilm-app iframe")?.contentDocument`
	swatchState      = stageDocument + `.querySelector("#swatch")?.dataset.state`
	positionNow      = `Number(document.body.dataset.position)`
)

func TestAPlaybackPagePlaysDomCassettesPausesAndSeeksFromDiskWithoutANetwork(test *testing.T) {
	output := writeSwatchPlayback(test)
	written, err := os.ReadFile(output)
	if err != nil {
		test.Fatal(err)
	}
	page := string(written)
	if !strings.Contains(page, "<title>swatch &lt;film&gt;</title>") || !strings.Contains(page, `<script id="soundtrack" type="text/plain">`) {
		test.Fatalf("the page misses its title or soundtrack")
	}
	if strings.Contains(page, `class="cassette"`) {
		test.Fatalf("obsolete video cassette script tag still present")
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
	watched.await(test, `() => `+cassetteDocument+`?.getElementById("greeting")?.textContent === "Hello, Ada!"`)
	if seen := watched.read(test, `window.keys`); seen != 1 {
		test.Errorf("the stage heard %v struck keys, expected 1", seen)
	}
	if hasVideo := watched.read(test, stageDocument+`.querySelector("#moviefilm-app video") !== null`); hasVideo != false {
		test.Errorf("browser layer unexpectedly rendered a <video> instead of DOM cassette")
	}
	if val := watched.read(test, cassetteDocument+`?.getElementById("name")?.value`); val != "Ada" {
		test.Errorf("input value = %v, want Ada", val)
	}
	if hovered := watched.read(test, cassetteDocument+`?.defaultView?.getComputedStyle(`+cassetteDocument+`.getElementById("btn")).color`); hovered != "rgb(255, 0, 0)" {
		test.Errorf("button .mf-hover computed color = %v, want rgb(255, 0, 0)", hovered)
	}
	if imgLoaded := watched.read(test, `(() => { const img = `+cassetteDocument+`?.getElementById("pic"); return Boolean(img && img.complete && img.naturalWidth === 1); })()`); imgLoaded != true {
		test.Errorf("offline embedded image asset did not load inside DOM cassette")
	}

	if err := watched.page.Keyboard().Press("Space"); err != nil {
		test.Fatal(err)
	}
	watched.await(test, `() => document.body.dataset.state === "paused"`)
	held := watched.read(test, positionNow)
	time.Sleep(350 * time.Millisecond)
	if later := watched.read(test, positionNow); later != held {
		test.Errorf("the paused film moved from %v to %v", held, later)
	}

	// Backward seek inside scene 2 before typing/mutation happened (1600ms = 100ms into demo scene).
	watched.read(test, `window.moviefilmPlayer.seek(1600).then(() => window.moviefilmPlayer.settled())`)
	watched.await(test, `() => `+positionNow+` === 1600 && `+cassetteDocument+`?.getElementById("name")?.value === "" && `+cassetteDocument+`?.getElementById("greeting") === null`)

	// Backward seek to scene 1 (300ms).
	watched.read(test, `window.moviefilmPlayer.seek(300).then(() => window.moviefilmPlayer.settled())`)
	watched.await(test, `() => `+positionNow+` === 300 && `+swatchState+` === "red" && document.querySelectorAll("#scaler iframe").length === 1`)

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
