package stage

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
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

const steadyFramesPerSecond = 60

const steadyScript = `
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  meter:
    jsx: ../mfs/meter.tsx
    args:
      slow: boolean?

moviefilm:
  size: {width: 640, height: 360}
  fps: 60
  captions: {burn: false, file: false}
  scenes:
    - id: quick
      layers:
        - name: meter
          template: meter
      steps:
        - wait: 1500ms
    - id: app
      layers:
        - name: app
          browser:
            url: ${config.app + "/meter"}
            ready: "#strip"
      steps:
        - wait: 1s
    - id: slow
      layers:
        - name: meter
          template: meter
          args: {slow: true}
      steps:
        - wait: 1s
`

const meterPage = `<!doctype html><meta charset="utf-8"><style>
body { margin: 0; background: #808080 }
#strip { position: absolute; left: 10px; top: 10px; display: flex; gap: 10px }
#strip i { display: block; width: 40px; height: 40px; background: #000 }
#strip i.on { background: #fff }
</style><div id="strip">` + "<i></i><i></i><i></i><i></i><i></i><i></i><i></i><i></i><i></i><i></i><i></i><i></i>" + `</div><script>
let start = null;
requestAnimationFrame(function tick(now) {
  if (start === null) start = now;
  const reading = Math.round((now - start) * 0.24);
  const strip = document.getElementById("strip");
  for (let index = 0; index < 12; index++) strip.children[index].className = (reading >> index) & 1 ? "on" : "";
  requestAnimationFrame(tick);
});
</script>`

func openSteadyStage(test *testing.T) _Opened {
	test.Helper()
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		fmt.Fprint(response, meterPage)
	}))
	test.Cleanup(app.Close)
	path := filepath.Join("testdata", "work", "steady.jaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf(steadyScript, app.URL)), 0o644); err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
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
	return _Opened{ctx: ctx, loaded: loaded, stage: stage}
}

type _Seen struct {
	at      time.Duration
	picture image.Image
}

func filmSteadyScene(test *testing.T, scene int) (film.Played, []_Seen) {
	test.Helper()
	opened := openSteadyStage(test)
	filmed, err := opened.play(opened.plan(test, scene))
	if err != nil {
		test.Fatal(err)
	}
	return filmed.played, filmed.recorded.seen(test)
}

func (recorded *_RecordedPicture) seen(test *testing.T) []_Seen {
	test.Helper()
	recorded.lock.Lock()
	defer recorded.lock.Unlock()
	var seen []_Seen
	for _, frame := range recorded.frames[:len(recorded.frames)-1] {
		picture, err := jpeg.Decode(bytes.NewReader(frame.Jpeg))
		if err != nil {
			test.Fatal(err)
		}
		seen = append(seen, _Seen{at: frame.At, picture: picture})
	}
	return seen
}

func isLit(picture image.Image, x int, y int) bool {
	red, green, blue, _ := picture.At(x, y).RGBA()
	return (red+green+blue)/3 > 0x8000
}

func (seen _Seen) pageClock() int {
	reading := 0
	for cell := range 12 {
		if isLit(seen.picture, 30+cell*50, 30) {
			reading |= 1 << cell
		}
	}
	return reading
}

func (seen _Seen) boxLeft() int {
	for x := range 640 {
		if !isLit(seen.picture, x, 120) {
			return x
		}
	}
	return -1
}

func (seen _Seen) lampIsLit() bool { return isLit(seen.picture, 30, 220) }

func stepsOf(readings []int) string {
	var steps []string
	for index := 1; index < len(readings); index++ {
		steps = append(steps, fmt.Sprint(readings[index]-readings[index-1]))
	}
	return strings.Join(steps, " ")
}

func pageClocksOf(seen []_Seen) []int {
	var readings []int
	for _, one := range seen {
		readings = append(readings, one.pageClock())
	}
	return readings
}

func isEveryStep(readings []int, isWanted func(step int) bool) bool {
	for index := 1; index < len(readings); index++ {
		if !isWanted(readings[index] - readings[index-1]) {
			return false
		}
	}
	return len(readings) > 1
}

const pageClockTicksPerFrame = 240 / steadyFramesPerSecond

const (
	quickScene = 0
	appScene   = 1
	slowScene  = 2
)

func TestEveryFilmedFrameShowsThePageOneFrameLaterThanTheLast(test *testing.T) {
	_, seen := filmSteadyScene(test, quickScene)

	readings := pageClocksOf(seen)

	if !isEveryStep(readings, func(step int) bool { return step == pageClockTicksPerFrame }) {
		test.Errorf("from frame to frame the page's clock moved by %s; an even film moves it by %d every time", stepsOf(readings), pageClockTicksPerFrame)
	}
}

func TestAPageThatIsSlowToDrawIsStillFilmedOneFrameAtATime(test *testing.T) {
	_, seen := filmSteadyScene(test, slowScene)

	readings := pageClocksOf(seen)

	if !isEveryStep(readings, func(step int) bool { return step == pageClockTicksPerFrame }) {
		test.Errorf("from frame to frame the page's clock moved by %s; an even film moves it by %d every time", stepsOf(readings), pageClockTicksPerFrame)
	}
}

func TestAFilmedSceneHasOnePictureForEveryFrameOfItsLength(test *testing.T) {
	played, seen := filmSteadyScene(test, quickScene)

	if len(seen) != film.FrameRate(steadyFramesPerSecond).FramesIn(played.Length) {
		test.Errorf("a scene of %s was filmed in %d pictures", played.Length, len(seen))
	}
	if played.Length < 1500*time.Millisecond || played.Length > 1550*time.Millisecond {
		test.Errorf("a scene planned for 1.5s was filmed for %s", played.Length)
	}
	for index, one := range seen {
		if one.at != time.Duration(index)*time.Second/steadyFramesPerSecond {
			test.Fatalf("picture %d is placed at %s", index, one.at)
		}
	}
}

func TestACssAnimationMovesTheSameDistanceInEveryFilmedFrameOfASlowPage(test *testing.T) {
	_, seen := filmSteadyScene(test, slowScene)

	var lefts []int
	for _, one := range seen {
		lefts = append(lefts, one.boxLeft())
	}

	if !isEveryStep(lefts, func(step int) bool { return step >= 4 && step <= 6 }) {
		test.Errorf("from frame to frame the box moved by %s pixels; an even film moves it by 5 every time", stepsOf(lefts))
	}
}

func TestATimerOfThePageFiresOnTheClockItsAnimationsRunOn(test *testing.T) {
	_, seen := filmSteadyScene(test, quickScene)

	for _, one := range seen {
		if one.lampIsLit() {
			if reading := one.pageClock(); reading < 108 || reading > 128 {
				test.Errorf("a timer set for 500ms fired when the page's clock read %dms", reading*1000/240)
			}
			return
		}
	}
	test.Error("the timer never fired while the scene was filmed")
}

func TestAPageInTheAppFrameIsFilmedOnTheSameClock(test *testing.T) {
	_, seen := filmSteadyScene(test, appScene)

	readings := pageClocksOf(seen)

	if !isEveryStep(readings, func(step int) bool { return step == pageClockTicksPerFrame }) {
		test.Errorf("from frame to frame the app's clock moved by %s; an even film moves it by %d every time", stepsOf(readings), pageClockTicksPerFrame)
	}
}

func TestThePageLivesOnWhenTheCameraStops(test *testing.T) {
	opened := openSteadyStage(test)
	if _, err := opened.play(opened.plan(test, quickScene)); err != nil {
		test.Fatal(err)
	}

	before, err := opened.stage.page.Evaluate("performance.now()")
	if err != nil {
		test.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	after, err := opened.stage.page.Evaluate("performance.now()")
	if err != nil {
		test.Fatal(err)
	}

	if passed := asMilliseconds(after) - asMilliseconds(before); passed < 200 || passed > 600 {
		test.Errorf("in 300ms after the camera stopped the page's clock moved by %.0fms", passed)
	}
}

func asMilliseconds(read any) float64 {
	switch number := read.(type) {
	case float64:
		return number
	case int:
		return float64(number)
	}
	return -1
}
