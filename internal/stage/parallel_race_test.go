package stage

import (
	"fmt"
	"sync"
	"testing"

	"github.com/gleno/moviefilm/internal/film"
)

func TestParallelBranchesUpdateLayersAndEmitActionSoundsWithoutRaces(test *testing.T) {
	files := map[string]string{
		"mfs/panel.tsx": `
export function Panel({ args }: { args: { color?: string } }) {
  return <div style={{ width: "100%", height: "100%", background: args.color || "#ff0000" }} />;
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

sounds:
  chime: {description: chime, duration: 500ms}
  knock: {description: knock, duration: 500ms}

templates:
  panel:
    jsx: mfs/panel.tsx
    args:
      color: string?

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: parallel_layers
      layers:
        - name: left
          template: panel
          args: {color: "#ff0000"}
          place: {size: {width: 320, height: 360}, x: 0, y: 0, of: "top left"}
        - name: right
          template: panel
          args: {color: "#ff0000"}
          place: {size: {width: 320, height: 360}, x: 320, y: 0, of: "top left"}
      steps:
        - parallel:
            - steps:
                - play: chime
                - layer: {name: left, args: {color: "#00ff00"}}
                - play: chime
                - layer: {name: left, args: {color: "#0000ff"}}
            - steps:
                - play: knock
                - layer: {name: right, args: {color: "#ff00ff"}}
                - play: knock
                - layer: {name: right, args: {color: "#00ff00"}}
        - wait: 50ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	playedScene, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	if leftColor := playedScene.recorded.colorAt(test, -1, 160, 180); !isBlue(leftColor) {
		test.Errorf("left layer final color was %v, expected blue", leftColor)
	}
	if rightColor := playedScene.recorded.colorAt(test, -1, 480, 180); !isGreen(rightColor) {
		test.Errorf("right layer final color was %v, expected green", rightColor)
	}
	soundCounts := map[string]int{}
	for _, sounded := range playedScene.played.ActionSounds {
		soundCounts[sounded.Sound]++
	}
	if soundCounts["chime"] != 2 || soundCounts["knock"] != 2 {
		test.Errorf("expected 2 chime and 2 knock action sounds, got %+v", soundCounts)
	}

	yieldCounts := map[string]int{}
	activeYields := 0
	for moment, performErr := range opened.stage.Perform(opened.ctx, opened.plan(test, 0)) {
		if performErr != nil {
			test.Fatal(performErr)
		}
		activeYields++
		if activeYields != 1 {
			test.Fatalf("Perform yielded concurrently: active=%d", activeYields)
		}
		if moment.Kind == film.ActionSounded {
			yieldCounts[moment.SoundCue.Sound]++
		}
		activeYields--
	}
	if yieldCounts["chime"] != 2 || yieldCounts["knock"] != 2 {
		test.Errorf("Perform yielded %+v action sounds, expected 2 chime and 2 knock", yieldCounts)
	}

	seenSound := false
	for moment, performErr := range opened.stage.Perform(opened.ctx, opened.plan(test, 0)) {
		if performErr != nil {
			test.Fatal(performErr)
		}
		if moment.Kind == film.ActionSounded {
			seenSound = true
			break
		}
	}
	if !seenSound {
		test.Errorf("expected to receive at least one ActionSounded before breaking early")
	}
}

func TestShowAloneResetsLayerMirrorSoSubsequentPlaySceneRemountsLayers(test *testing.T) {
	files := map[string]string{
		"mfs/background.tsx": `
export function Background() {
  return <div style={{ width: "100%", height: "100%", background: "#0000ff" }} />;
}
`,
		"mfs/badge.tsx": `
export function Badge() {
  return <div style={{ width: "100%", height: "100%", background: "#00ff00" }} />;
}
`,
		"mfs/preview.tsx": `
export function Preview() {
  return <div style={{ width: "100%", height: "100%", background: "#ff0000" }} />;
}
`,
	}

	scriptBody := `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  background: {jsx: mfs/background.tsx}
  badge: {jsx: mfs/badge.tsx}
  preview: {jsx: mfs/preview.tsx}

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  overlays:
    - name: badge
      template: badge
      show: false
      place: {size: {width: 120, height: 120}, x: 20, y: 20, of: "top left"}
  scenes:
    - id: with_overlay
      layers:
        - name: background
          template: background
      steps:
        - layer: {name: badge, show: true}
        - wait: 50ms
`

	opened, _ := openInlineStage(test, scriptBody, files)

	first, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	if seen := first.recorded.colorAt(test, -1, 60, 60); !isGreen(seen) {
		test.Fatalf("first play did not paint badge overlay green: %v", seen)
	}

	if err := opened.stage.ShowAlone(Shown{Template: "preview"}); err != nil {
		test.Fatal(err)
	}

	second, err := opened.play(opened.plan(test, 0))
	if err != nil {
		test.Fatal(err)
	}
	if seen := second.recorded.colorAt(test, -1, 60, 60); !isGreen(seen) {
		test.Errorf("after ShowAlone, subsequent PlayScene did not remount badge overlay: got %v, expected green", seen)
	}
}

func TestPageErrorsAreCappedToConsoleLinesKept(test *testing.T) {
	stage := &Stage{}
	total := consoleLinesKept + 100
	for index := range total {
		stage.notePageError(fmt.Errorf("error %d", index))
	}

	collected := stage.takePageErrors()
	if len(collected) != consoleLinesKept {
		test.Fatalf("expected %d page errors, got %d", consoleLinesKept, len(collected))
	}
	if collected[0] != "error 100" || collected[len(collected)-1] != fmt.Sprintf("error %d", total-1) {
		test.Errorf("unexpected retained error range: first=%q last=%q", collected[0], collected[len(collected)-1])
	}
	if remaining := stage.takePageErrors(); len(remaining) != 0 {
		test.Errorf("expected empty page errors after take, got %d", len(remaining))
	}

	var waitGroup sync.WaitGroup
	for worker := range 4 {
		waitGroup.Add(1)
		go func(worker int) {
			defer waitGroup.Done()
			for step := range 100 {
				stage.notePageError(fmt.Errorf("worker %d step %d", worker, step))
			}
		}(worker)
	}
	waitGroup.Wait()
	if concurrent := stage.takePageErrors(); len(concurrent) != consoleLinesKept {
		test.Errorf("expected %d page errors after concurrent notes, got %d", consoleLinesKept, len(concurrent))
	}
}
