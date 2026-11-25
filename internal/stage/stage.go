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

	layerLock        sync.Mutex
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
	stage.clearLayerState()
	if _, err := stage.page.AddScriptTag(playwright.PageAddScriptTagOptions{Content: playwright.String(bundle.code)}); err != nil {
		return nil, fault.Wrap(err, "stage: starting the templates")
	}
	stage.site = site
	stage.loaded = true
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
	stage.clearLayerState()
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
	if stage.driver == nil {
		stage.lock.Unlock()
		started.Close()
		return fault.Errorf("stage: the stage is closed")
	}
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

const consoleLinesKept = 200

func (stage *Stage) notePageError(thrown error) {
	if thrown == nil {
		return
	}
	stage.lock.Lock()
	defer stage.lock.Unlock()
	stage.pageErrors = append(stage.pageErrors, thrown.Error())
	if extra := len(stage.pageErrors) - consoleLinesKept; extra > 0 {
		stage.pageErrors = slices.Delete(stage.pageErrors, 0, extra)
	}
}

func (stage *Stage) noteConsoleLine(message playwright.ConsoleMessage) {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	stage.consoleLines = append(stage.consoleLines, message.Type()+": "+message.Text())
	if extra := len(stage.consoleLines) - consoleLinesKept; extra > 0 {
		stage.consoleLines = slices.Delete(stage.consoleLines, 0, extra)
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

func cloneLayer(state *_LayerState) *_LayerState {
	if state == nil {
		return nil
	}
	copied := *state
	copied.arguments = maps.Clone(state.arguments)
	return &copied
}

func (stage *Stage) clearLayerState() {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	stage.liveLayers = map[string]*_LayerState{}
	stage.browserLayerName = ""
	stage.browserIn = ""
}

func (stage *Stage) clearBrowserState() {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	stage.browserLayerName = ""
	stage.browserIn = ""
}

func (stage *Stage) setBrowserState(name string, keep bool, in *string) string {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	stage.browserLayerName = name
	if !keep {
		stage.browserIn = ""
	}
	if in != nil {
		stage.browserIn = *in
	}
	return stage.browserIn
}

func (stage *Stage) isBrowserLayer(name string) bool {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	return stage.browserLayerName != "" && name == stage.browserLayerName
}

func (stage *Stage) snapshotLayerState() (map[string]*_LayerState, string) {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	copied := make(map[string]*_LayerState, len(stage.liveLayers))
	for name, state := range stage.liveLayers {
		copied[name] = cloneLayer(state)
	}
	return copied, stage.browserLayerName
}

func (stage *Stage) replaceLiveLayers(next map[string]*_LayerState) {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	stored := make(map[string]*_LayerState, len(next))
	for name, state := range next {
		stored[name] = cloneLayer(state)
	}
	stage.liveLayers = stored
}

func (stage *Stage) applyLayerUpdate(update script.LayerUpdate) (_LayerState, error) {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	if stage.liveLayers == nil {
		stage.liveLayers = map[string]*_LayerState{}
	}
	state := stage.liveLayers[update.Name]
	if state == nil {
		if update.Name == script.BuiltinPointer {
			state = &_LayerState{
				name:      script.BuiltinPointer,
				template:  builtinPointer,
				arguments: map[string]any{},
				zIndex:    1500,
				isOverlay: true,
			}
			stage.liveLayers[update.Name] = state
		} else {
			return _LayerState{}, fault.Errorf("stage: no layer named %q", update.Name)
		}
	}
	if len(update.Arguments) > 0 {
		if state.arguments == nil {
			state.arguments = map[string]any{}
		}
		maps.Copy(state.arguments, update.Arguments)
	}
	if update.State != "" {
		state.state = update.State
	}
	if update.Show != nil {
		state.visible = *update.Show
	}
	if update.At != "" {
		state.at = update.At
	}
	return *cloneLayer(state), nil
}

func (stage *Stage) markLayerMounted(name string) {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	if state := stage.liveLayers[name]; state != nil {
		state.mounted = true
	}
}
