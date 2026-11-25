package stage

import (
	"context"
	"encoding/json/v2"
	"maps"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"
	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/script"
)

const (
	appName        = "moviefilm-app"
	changedName    = "moviefilmChanged"
	builtinPointer = "__builtin_pointer__"
	blankPage      = `<!doctype html><html><head><meta charset="utf-8"></head><body></body></html>`
)

type _LayerState struct {
	name      string
	template  string
	arguments map[string]any
	state     string
	visible   bool
	mounted   bool
	place     *script.Place
	zIndex    int
	isOverlay bool
	at        string
}

type Stage struct {
	driver   *playwright.Playwright
	browser  playwright.Browser
	page     playwright.Page
	devtools playwright.CDPSession
	size     script.Size
	density  float64
	site     string
	loaded   bool
	changed  chan struct{}

	browserLayerName string
	browserIn        string
	liveLayers       map[string]*_LayerState

	lock         sync.Mutex
	pageErrors   []string
	consoleLines []string
}

func Open(ctx context.Context) (*Stage, error) {
	stage, err := openAt(ctx, ioc.GetProvided[script.Script](ctx).Moviefilm.PixelDensity())
	if err != nil {
		return nil, err
	}
	if _, err := stage.Load(ctx); err != nil {
		stage.Close()
		return nil, err
	}
	return stage, nil
}

func OpenEmpty(ctx context.Context) (*Stage, error) {
	return openAt(ctx, 1)
}

func openAt(ctx context.Context, density float64) (*Stage, error) {
	stage := &Stage{
		changed:    make(chan struct{}, 1),
		liveLayers: map[string]*_LayerState{},
	}
	if err := stage.start(density); err != nil {
		stage.Close()
		return nil, err
	}
	context.AfterFunc(ctx, func() { stage.Close() })
	return stage, nil
}

func (stage *Stage) Load(ctx context.Context) ([]string, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	bundle, err := bundleTemplates(ctx, loaded)
	if err != nil {
		return nil, err
	}
	if err := checkTemplateExports(loaded); err != nil {
		return nil, err
	}
	if err := stage.drawAt(loaded.Moviefilm.PixelDensity()); err != nil {
		return nil, err
	}
	stage.size = loaded.Moviefilm.Size
	if err := stage.page.SetViewportSize(stage.size.Width, stage.size.Height); err != nil {
		return nil, fault.Wrap(err, "stage: sizing the page")
	}
	site, _ := siteOfTheFirstFilmedPage(loaded.Moviefilm.Scenes)
	if err := stage.openBlankPageOnTheSiteOf(loaded.Moviefilm.Scenes); err != nil {
		return nil, err
	}
	if _, err := stage.page.AddScriptTag(playwright.PageAddScriptTagOptions{Content: playwright.String(bundle.code)}); err != nil {
		return nil, fault.Wrap(err, "stage: starting the templates")
	}
	stage.site = site
	stage.loaded = true
	stage.liveLayers = map[string]*_LayerState{}
	return bundle.sources, stage.takePageError()
}

func (stage *Stage) ReloadTemplates(ctx context.Context) ([]string, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	site, _ := siteOfTheFirstFilmedPage(loaded.Moviefilm.Scenes)
	if !stage.loaded || stage.density != loaded.Moviefilm.PixelDensity() || stage.size != loaded.Moviefilm.Size || stage.site != site {
		return stage.Load(ctx)
	}
	bundle, err := bundleTemplates(ctx, loaded)
	if err != nil {
		return nil, err
	}
	if err := checkTemplateExports(loaded); err != nil {
		return nil, err
	}
	if _, err := stage.page.AddScriptTag(playwright.PageAddScriptTagOptions{Content: playwright.String(bundle.code)}); err != nil {
		return nil, fault.Wrap(err, "stage: hot-reloading templates")
	}
	return bundle.sources, stage.takePageError()
}

const blankPagePath = "/.moviefilm-stage"

func (stage *Stage) openBlankPageOnTheSiteOf(scenes []script.Scene) error {
	site, filmsASite := siteOfTheFirstFilmedPage(scenes)
	if !filmsASite {
		return fault.Wrap(stage.page.SetContent(blankPage), "stage: opening the blank page")
	}
	address := site + blankPagePath
	serveBlankPage := func(route playwright.Route) {
		route.Fulfill(playwright.RouteFulfillOptions{ContentType: playwright.String("text/html"), Body: blankPage})
	}
	if err := stage.page.Route(address, serveBlankPage, 1); err != nil {
		return fault.Wrap(err, "stage: standing in for the blank page")
	}
	_, err := stage.page.Goto(address)
	return fault.Wrapf(err, "stage: opening the blank page on %s", site)
}

func siteOfTheFirstFilmedPage(scenes []script.Scene) (string, bool) {
	for _, scene := range scenes {
		browser := scene.BrowserLayer()
		if browser == nil || browser.Browser == nil || browser.Browser.Url == "" {
			continue
		}
		start, err := url.Parse(browser.Browser.Url)
		if err != nil || start.Host == "" {
			return "", false
		}
		return start.Scheme + "://" + start.Host, true
	}
	return "", false
}

func (stage *Stage) start(density float64) error {
	var err error
	if stage.driver, err = playwright.Run(&playwright.RunOptions{Browsers: []string{"chromium"}, Verbose: false}); err != nil {
		return fault.Wrap(err, "stage: starting the browser driver")
	}
	return stage.drawAt(density)
}

func (stage *Stage) drawAt(density float64) error {
	if stage.density == density {
		return nil
	}
	stage.density = 0
	stage.loaded = false
	if err := stage.openPageAt(density); err != nil {
		return err
	}
	stage.density = density
	return nil
}

func (stage *Stage) openPageAt(density float64) error {
	if err := stage.restartBrowserAt(density); err != nil {
		return err
	}
	var err error
	if stage.page, err = stage.browser.NewPage(playwright.BrowserNewPageOptions{DeviceScaleFactor: playwright.Float(density)}); err != nil {
		return fault.Wrap(err, "stage: opening the page")
	}
	if stage.devtools, err = stage.page.Context().NewCDPSession(stage.page); err != nil {
		return fault.Wrap(err, "stage: reaching the page's devtools")
	}
	if err := stage.startPageClocks(); err != nil {
		return err
	}
	stage.page.OnPageError(stage.notePageError)
	stage.page.OnConsole(stage.noteConsoleLine)
	stage.page.OnFrameNavigated(func(playwright.Frame) { stage.noteChanged() })
	return fault.Wrap(stage.page.ExposeBinding(changedName, func(*playwright.BindingSource, ...any) any {
		stage.noteChanged()
		return nil
	}), "stage: listening to the page")
}

func (stage *Stage) restartBrowserAt(density float64) error {
	stage.lock.Lock()
	driver, running := stage.driver, stage.browser
	stage.browser = nil
	stage.lock.Unlock()
	if driver == nil {
		return fault.Errorf("stage: the stage is closed")
	}
	if running != nil {
		running.Close()
	}
	started, err := driver.Chromium.Launch(playwright.BrowserTypeLaunchOptions{Headless: playwright.Bool(true), Args: browserArguments(density)})
	if err != nil {
		return fault.Wrap(err, "stage: starting the browser")
	}
	stage.lock.Lock()
	stage.browser = started
	stage.lock.Unlock()
	return nil
}

var drawWithoutWaitingForAScreen = []string{"--disable-frame-rate-limit", "--disable-gpu-vsync"}

const drawOnTheMacGraphicsChip = "--use-angle=metal"

func browserArguments(density float64) []string {
	arguments := append(slices.Clone(drawWithoutWaitingForAScreen), "--force-device-scale-factor="+strconv.FormatFloat(density, 'f', -1, 64))
	if runtime.GOOS == "darwin" {
		return append(arguments, drawOnTheMacGraphicsChip)
	}
	return arguments
}

func (stage *Stage) Close() error {
	stage.lock.Lock()
	browser, driver := stage.browser, stage.driver
	stage.browser, stage.driver = nil, nil
	stage.lock.Unlock()
	if browser != nil {
		browser.Close()
	}
	if driver != nil {
		return driver.Stop()
	}
	return nil
}

func (stage *Stage) noteChanged() {
	select {
	case stage.changed <- struct{}{}:
	default:
	}
}

func (stage *Stage) notePageError(thrown error) {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	stage.pageErrors = append(stage.pageErrors, thrown.Error())
}

const consoleLinesKept = 200

func (stage *Stage) noteConsoleLine(message playwright.ConsoleMessage) {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	stage.consoleLines = append(stage.consoleLines, message.Type()+": "+message.Text())
	if extra := len(stage.consoleLines) - consoleLinesKept; extra > 0 {
		stage.consoleLines = stage.consoleLines[extra:]
	}
}

func (stage *Stage) Console() []string {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	return slices.Clone(stage.consoleLines)
}

func (stage *Stage) ConsoleErrors() []string {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	var errors []string
	for _, line := range stage.consoleLines {
		if strings.HasPrefix(line, "error: ") {
			errors = append(errors, strings.TrimPrefix(line, "error: "))
		}
	}
	return errors
}

func (stage *Stage) takePageErrors() []string {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	pageErrors := stage.pageErrors
	stage.pageErrors = nil
	return pageErrors
}

func (stage *Stage) takePageError() error {
	pageErrors := stage.takePageErrors()
	if len(pageErrors) == 0 {
		return nil
	}
	return fault.Errorf("stage: the page threw: %s", strings.Join(pageErrors, "; "))
}

func (stage *Stage) call(function string, arguments ...any) (any, error) {
	given, err := asPlainData(arguments)
	if err != nil {
		return nil, fault.Wrapf(err, "stage: %s", function)
	}
	answer, err := stage.page.Evaluate("(given) => window.moviefilm."+function+"(...given)", given)
	return answer, fault.Wrapf(err, "stage: %s", function)
}

func asPlainData(arguments []any) (any, error) {
	written, err := json.Marshal(arguments)
	if err != nil {
		return nil, err
	}
	var plainData any
	return plainData, json.Unmarshal(written, &plainData)
}

func (stage *Stage) app() playwright.Frame {
	return stage.page.Frame(playwright.PageFrameOptions{Name: playwright.String(appName)})
}

func (stage *Stage) cloneLayerState(name string) *_LayerState {
	existing := stage.liveLayers[name]
	if existing == nil {
		return nil
	}
	copied := *existing
	copied.arguments = maps.Clone(existing.arguments)
	return &copied
}
