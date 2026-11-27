package stage

import (
	"context"
	"encoding/json/v2"
	"strings"
	"time"

	"github.com/gleno/fault"
	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

type Side string

const (
	OnStage Side = "stage"
	InApp   Side = "app"
)

type Shown struct {
	Template       string
	TemplateChange film.TemplateChange
	Size           *script.Size
}

type LayerReport struct {
	Name      string         `json:"name"`
	Kind      string         `json:"kind"`
	Visible   bool           `json:"visible"`
	Box       []int          `json:"box,omitzero"`
	Opacity   *float64       `json:"opacity,omitzero"`
	Overflow  map[string]int `json:"overflow,omitzero"`
	Offscreen map[string]int `json:"offscreen,omitzero"`
}

type AuditReport struct {
	Stage         script.Size       `json:"stage"`
	Layers        []LayerReport     `json:"layers"`
	Diagnostics   []film.Diagnostic `json:"diagnostics"`
	PageErrors    []string          `json:"pageErrors"`
	ConsoleErrors []string          `json:"consoleErrors"`
}

func (report AuditReport) HardError() error {
	var messages []string
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Severity == "error" {
			messages = append(messages, diagnostic.Code+" ("+diagnostic.Layer+"): "+diagnostic.Detail)
		}
	}
	for _, pageErr := range report.PageErrors {
		messages = append(messages, "page error: "+pageErr)
	}
	if len(messages) == 0 {
		return nil
	}
	return fault.Errorf("stage: overlay audit failed: %s", strings.Join(messages, "; "))
}

func (report AuditReport) WarningError() error {
	var messages []string
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Severity == "warn" || diagnostic.Severity == "warning" {
			if diagnostic.Layer != "" {
				messages = append(messages, diagnostic.Code+" ("+diagnostic.Layer+"): "+diagnostic.Detail)
			} else {
				messages = append(messages, diagnostic.Code+": "+diagnostic.Detail)
			}
		}
	}
	for _, consoleErr := range report.ConsoleErrors {
		messages = append(messages, "console.error: "+consoleErr)
	}
	if len(messages) == 0 {
		return nil
	}
	return fault.Errorf("stage: strict audit failed: %s", strings.Join(messages, "; "))
}

func (stage *Stage) Audit() (AuditReport, error) {
	return stage.audit(true)
}

func (stage *Stage) PeekAudit() (AuditReport, error) {
	return stage.audit(false)
}

func (stage *Stage) audit(drain bool) (AuditReport, error) {
	if _, err := stage.call("afterPaint"); err != nil {
		return AuditReport{}, err
	}
	return stage.auditNow(drain)
}

func (stage *Stage) auditNow(drain bool) (AuditReport, error) {
	raw, err := stage.call("audit")
	if err != nil {
		return AuditReport{}, err
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return AuditReport{}, fault.Wrap(err, "stage: reading audit")
	}
	var parsed struct {
		Stage      script.Size       `json:"stage"`
		Layers     []LayerReport     `json:"layers"`
		HardErrors []film.Diagnostic `json:"hardErrors"`
		Warnings   []film.Diagnostic `json:"warnings"`
	}
	if err := json.Unmarshal(encoded, &parsed); err != nil {
		return AuditReport{}, fault.Wrap(err, "stage: parsing audit")
	}
	diagnostics := append(parsed.HardErrors, parsed.Warnings...)
	if diagnostics == nil {
		diagnostics = []film.Diagnostic{}
	}
	var pageErrors, consoleErrors []string
	if drain {
		pageErrors = stage.takePageErrors()
		consoleErrors = stage.takeConsoleErrors()
	} else {
		pageErrors = stage.peekPageErrors()
		consoleErrors = stage.peekConsoleErrors()
	}
	if pageErrors == nil {
		pageErrors = []string{}
	}
	if consoleErrors == nil {
		consoleErrors = []string{}
	}
	return AuditReport{
		Stage:         parsed.Stage,
		Layers:        parsed.Layers,
		Diagnostics:   diagnostics,
		PageErrors:    pageErrors,
		ConsoleErrors: consoleErrors,
	}, nil
}

func (stage *Stage) Shot() ([]byte, error) {
	if _, err := stage.call("afterPaint"); err != nil {
		return nil, err
	}
	return stage.shotNow()
}

func (stage *Stage) shotNow() ([]byte, error) {
	shot, err := stage.page.Screenshot(playwright.PageScreenshotOptions{
		Type:    playwright.ScreenshotTypeJpeg,
		Quality: playwright.Int(90),
		Caret:   playwright.ScreenshotCaretInitial,
	})
	return shot, fault.Wrap(err, "stage: taking a shot")
}

func (stage *Stage) ShotWithAudit() ([]byte, AuditReport, error) {
	shot, err := stage.Shot()
	if err != nil {
		return nil, AuditReport{}, err
	}
	report, err := stage.Audit()
	return shot, report, err
}

func (stage *Stage) shotWithAuditNow() ([]byte, AuditReport, error) {
	shot, err := stage.shotNow()
	if err != nil {
		return nil, AuditReport{}, err
	}
	report, err := stage.auditNow(true)
	return shot, report, err
}

func (stage *Stage) CaptureVirtualRange(ctx context.Context, plannedRange film.PlannedRange, every time.Duration) ([]film.Frame, AuditReport, error) {
	for _, hurry := range plannedRange.HurryScenes {
		if err := stage.HurryScene(ctx, hurry); err != nil {
			return nil, AuditReport{}, err
		}
	}
	var sampled []film.Frame
	var runtimeDiagnostics []film.Diagnostic
	var sceneOffset time.Duration
	var nextSample time.Duration
	var before film.FilmedScene
	for _, plannedScene := range plannedRange.Scenes {
		prepared := plannedScene.After(before)
		collector := &_SampleCollector{
			every:      every,
			sceneStart: sceneOffset,
			nextSample: &nextSample,
			sampled:    &sampled,
		}
		if err := stage.drawCurtain(prepared.ScenePlay.OpensOn, prepared.ScenePlay.Scene.Transition); err != nil {
			return nil, AuditReport{}, fault.Coalesce(err, stage.dropCurtain())
		}
		played, err := stage.filmPerformance(ctx, prepared.ScenePlay, collector, true)
		dropErr := stage.dropCurtain()
		if err := fault.Coalesce(err, dropErr); err != nil {
			return nil, AuditReport{}, err
		}
		runtimeDiagnostics = append(runtimeDiagnostics, played.Diagnostics...)
		sceneOffset += played.Length
		before = film.FilmedScene{PlannedScene: plannedScene, Played: played}
	}
	report, err := stage.Audit()
	report.Diagnostics = append(report.Diagnostics, runtimeDiagnostics...)
	return sampled, report, err
}

type _SampleCollector struct {
	every      time.Duration
	sceneStart time.Duration
	nextSample *time.Duration
	sampled    *[]film.Frame
	lastFrame  film.Frame
	hasFrame   bool
}

func (collector *_SampleCollector) WriteFrame(frame film.Frame) error {
	globalAt := collector.sceneStart + frame.At
	collector.lastFrame = film.Frame{Jpeg: frame.Jpeg, At: globalAt}
	collector.hasFrame = true
	if collector.every <= 0 {
		return nil
	}
	if globalAt >= *collector.nextSample {
		*collector.sampled = append(*collector.sampled, collector.lastFrame)
		for *collector.nextSample <= globalAt {
			*collector.nextSample += collector.every
		}
	}
	return nil
}

func (collector *_SampleCollector) Close() error { return nil }

func (stage *Stage) CaptureVirtualPoint(ctx context.Context, hurryScenes []film.ScenePlay, target film.ScenePlay) ([]byte, AuditReport, error) {
	for _, hurry := range hurryScenes {
		if err := stage.HurryScene(ctx, hurry); err != nil {
			return nil, AuditReport{}, err
		}
	}
	stopPos := target.From
	stopOffset := target.FromOffset
	target.FromOffset = 0
	target.To = &stopPos
	target.ToOffset = &stopOffset
	target.IncludeAtStop = true
	var shot []byte
	var report AuditReport
	played, err := stage.filmPerformanceWhileHeld(ctx, target, nil, true, func() error {
		var captureErr error
		shot, report, captureErr = stage.shotWithAuditNow()
		return captureErr
	})
	if err != nil {
		return nil, AuditReport{}, err
	}
	report.Diagnostics = append(report.Diagnostics, played.Diagnostics...)
	return shot, report, nil
}

const forgetStored = `() => {
	try {
		localStorage.clear();
		sessionStorage.clear();
	} catch (refused) {}
}`

func (stage *Stage) ResetApp() error {
	if app := stage.app(); app != nil {
		if _, err := app.Evaluate(forgetStored); err != nil {
			return fault.Wrap(err, "stage: clearing what the page stored")
		}
	}
	if err := stage.page.Context().ClearCookies(); err != nil {
		return fault.Wrap(err, "stage: clearing the cookies")
	}
	if _, err := stage.call("resetApp"); err != nil {
		return err
	}
	stage.clearBrowserState()
	return nil
}

func (stage *Stage) ShowAlone(shown Shown) error {
	stage.clearErrors()
	if _, err := stage.call("clearLayers", []string{}); err != nil {
		return err
	}
	stage.clearLayerState()
	if _, err := stage.call("hideApp"); err != nil {
		return err
	}
	if _, err := stage.call("setCaption", "", ""); err != nil {
		return err
	}
	var box any
	if shown.Size != nil && shown.Size.Width > 0 && shown.Size.Height > 0 {
		box = _Box{
			X:      float64(stage.size.Width-shown.Size.Width) / 2,
			Y:      float64(stage.size.Height-shown.Size.Height) / 2,
			Width:  float64(shown.Size.Width),
			Height: float64(shown.Size.Height),
		}
	}
	payload := map[string]any{
		"args":  nonNilMap(shown.TemplateChange.Arguments),
		"state": shown.TemplateChange.State,
	}
	if _, err := stage.call("mountLayer", "preview", shown.Template, payload, box, 100); err != nil {
		return err
	}
	return stage.takePageError()
}

func (stage *Stage) Evaluate(side Side, expression string) (any, error) {
	var answer any
	var err error
	if side == InApp {
		app, appErr := stage.requireApp()
		if appErr != nil {
			return nil, appErr
		}
		answer, err = app.Evaluate(expression)
	} else {
		answer, err = stage.page.Evaluate(expression)
	}
	return answer, fault.Wrapf(err, "stage: evaluating on the %s", side)
}

func (stage *Stage) Inspect(side Side, selector string) (any, error) {
	if side != InApp {
		return stage.call("inspect", selector)
	}
	app, err := stage.requireApp()
	if err != nil {
		return nil, err
	}
	source, err := stage.call("inspectSource")
	if err != nil {
		return nil, err
	}
	answer, err := app.Evaluate("(selector) => ("+source.(string)+")(selector)", selector)
	return answer, fault.Wrap(err, "stage: inspecting the app")
}
