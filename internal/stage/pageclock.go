package stage

import (
	_ "embed"
	"strings"
	"sync"
	"time"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/gleno/fault"
	"github.com/mxschmitt/playwright-go"
)

//go:embed runtime/clock.ts
var pageClockSource string

var buildPageClock = sync.OnceValues(func() (string, error) {
	built := api.Transform(pageClockSource, api.TransformOptions{Loader: api.LoaderTS, Format: api.FormatIIFE, Target: api.ES2022})
	if len(built.Errors) > 0 {
		return "", fault.Errorf("stage: building the page clock: %s", strings.Join(describe(built.Errors), "; "))
	}
	return string(built.Code), nil
})

const (
	holdPageClock     = "() => window.moviefilmClock.hold()"
	stepPageClock     = "(by) => window.moviefilmClock.step(by)"
	stepHeldPageClock = "(by) => window.moviefilmClock.stepHeld(by)"
	finishPageAnims   = "() => window.moviefilmClock.finishAnimations()"
	livePageClock     = "() => window.moviefilmClock.live()"
)

func (stage *Stage) startPageClocks() error {
	pageClock, err := buildPageClock()
	if err != nil {
		return err
	}
	if err := stage.page.AddInitScript(playwright.Script{Content: playwright.String(pageClock)}); err != nil {
		return fault.Wrap(err, "stage: giving every page its clock")
	}
	_, err = stage.page.Evaluate(pageClock)
	return fault.Wrap(err, "stage: starting the page clock")
}

func (stage *Stage) holdPageClocks() error {
	return stage.inEveryFrame(nil, holdPageClock)
}

func (stage *Stage) stepPageClocks(by time.Duration, cut <-chan struct{}) error {
	return stage.inEveryFrame(cut, stepHeldPageClock, float64(by)/float64(time.Millisecond))
}

func (stage *Stage) stepMainFrameClock(by time.Duration) error {
	if by <= 0 {
		return nil
	}
	_, err := stage.page.MainFrame().Evaluate(stepPageClock, float64(by)/float64(time.Millisecond))
	return fault.Wrap(err, "stage: stepping the stage clock")
}

func (stage *Stage) finishStageAnimations() error {
	_, err := stage.page.MainFrame().Evaluate(finishPageAnims)
	return fault.Wrap(err, "stage: settling stage animations")
}

func (stage *Stage) letPageClocksLive() error {
	return stage.inEveryFrame(nil, livePageClock)
}

func (stage *Stage) inEveryFrame(cut <-chan struct{}, function string, arguments ...any) error {
	main := stage.page.MainFrame()
	frames := stage.page.Frames()
	mainAnswered := make(chan error, 1)
	answered := make(chan struct{}, len(frames))
	for _, frame := range frames {
		go func() {
			_, err := frame.Evaluate(function, arguments...)
			if frame == main {
				mainAnswered <- err
			}
			answered <- struct{}{}
		}()
	}
	for range frames {
		select {
		case <-answered:
		case <-cut:
			return nil
		}
	}
	return fault.Wrap(<-mainAnswered, "stage: moving the page clock")
}
