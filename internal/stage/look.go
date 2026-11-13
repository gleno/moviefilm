package stage

import (
	"github.com/gleno/fault"
	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/film"
)

type Side string

const (
	OnStage Side = "stage"
	InApp   Side = "app"
)

type Shown struct {
	Template       string
	TemplateChange film.TemplateChange
}

func (stage *Stage) Shot() ([]byte, error) {
	if _, err := stage.call("afterPaint"); err != nil {
		return nil, err
	}
	shot, err := stage.page.Screenshot(playwright.PageScreenshotOptions{
		Type:    playwright.ScreenshotTypeJpeg,
		Quality: playwright.Int(90),
		Caret:   playwright.ScreenshotCaretInitial,
	})
	return shot, fault.Wrap(err, "stage: taking a shot")
}

const forgetStored = `() => {
	try {
		localStorage.clear();
		sessionStorage.clear();
	} catch (refused) {}
}`

func (stage *Stage) ResetApp() error {
	if _, err := stage.app().Evaluate(forgetStored); err != nil {
		return fault.Wrap(err, "stage: clearing what the page stored")
	}
	if err := stage.page.Context().ClearCookies(); err != nil {
		return fault.Wrap(err, "stage: clearing the cookies")
	}
	_, err := stage.call("resetApp")
	return err
}

func (stage *Stage) ShowAlone(shown Shown) error {
	for _, layer := range []string{"frame", "inlay"} {
		if _, err := stage.call("hide", layer); err != nil {
			return err
		}
	}
	if _, err := stage.call("hideApp"); err != nil {
		return err
	}
	if _, err := stage.call("caption", ""); err != nil {
		return err
	}
	if _, err := stage.call("show", "screen", shown.Template, asShown(shown.TemplateChange)); err != nil {
		return err
	}
	return stage.takePageError()
}

func (stage *Stage) Evaluate(side Side, expression string) (any, error) {
	var answer any
	var err error
	if side == InApp {
		answer, err = stage.app().Evaluate(expression)
	} else {
		answer, err = stage.page.Evaluate(expression)
	}
	return answer, fault.Wrapf(err, "stage: evaluating on the %s", side)
}

func (stage *Stage) Inspect(side Side, selector string) (any, error) {
	if side != InApp {
		return stage.call("inspect", selector)
	}
	source, err := stage.call("inspectSource")
	if err != nil {
		return nil, err
	}
	answer, err := stage.app().Evaluate("(selector) => ("+source.(string)+")(selector)", selector)
	return answer, fault.Wrap(err, "stage: inspecting the app")
}
