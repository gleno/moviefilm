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
	appName          = "moviefilm-app"
	changedName      = "moviefilmChanged"
	cassettePushName = "__moviefilmCassettePush"
	builtinPointer   = "__builtin_pointer__"
	blankPage        = `<!doctype html><html><head><meta charset="utf-8"></head><body></body></html>`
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

	lock          sync.Mutex
	clockLock     sync.Mutex
	closeOnce     sync.Once
	closeErr      error
	stopClose     func() bool
	clocksHeld    bool
	pageErrors    []string
	consoleLines  []string
	consoleErrors []string
	recording     *_Recording
	assetLock     sync.Mutex
	assetWait     sync.WaitGroup
	assetCache    map[string]_CapturedResponse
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
	stopClose := context.AfterFunc(ctx, func() { stage.Close() })
	stage.lock.Lock()
	if stage.driver == nil {
		stage.lock.Unlock()
		stopClose()
	} else {
		stage.stopClose = stopClose
		stage.lock.Unlock()
	}
	return stage, nil
}

func (stage *Stage) Density() float64 {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	return stage.density
}

func (stage *Stage) setDensity(density float64) {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	stage.density = density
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
	stage.loaded = false
	if err := stage.page.SetViewportSize(loaded.Moviefilm.Size.Width, loaded.Moviefilm.Size.Height); err != nil {
		return nil, fault.Wrap(err, "stage: sizing the page")
	}
	site, _ := siteOfTheFirstFilmedPage(loaded.Moviefilm.Scenes)
	if err := stage.openBlankPageOnTheSiteOf(loaded.Moviefilm.Scenes); err != nil {
		return nil, err
	}
	stage.clearLayerState()
	stage.clearErrors()
	if _, err := stage.page.AddScriptTag(playwright.PageAddScriptTagOptions{Content: playwright.String(bundle.code)}); err != nil {
		return nil, fault.Wrap(err, "stage: starting the templates")
	}
	if err := stage.takePageError(); err != nil {
		return bundle.sources, err
	}
	stage.size = loaded.Moviefilm.Size
	stage.site = site
	stage.loaded = true
	return bundle.sources, nil
}

func (stage *Stage) NeedsLoad(loaded script.Script) bool {
	site, _ := siteOfTheFirstFilmedPage(loaded.Moviefilm.Scenes)
	return !stage.loaded || stage.Density() != loaded.Moviefilm.PixelDensity() || stage.size != loaded.Moviefilm.Size || stage.site != site
}

func (stage *Stage) ReloadTemplates(ctx context.Context) ([]string, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	if stage.NeedsLoad(loaded) {
		return stage.Load(ctx)
	}
	bundle, err := bundleTemplates(ctx, loaded)
	if err != nil {
		return nil, err
	}
	if err := checkTemplateExports(loaded); err != nil {
		return nil, err
	}
	stage.clearErrors()
	if _, err := stage.page.AddScriptTag(playwright.PageAddScriptTagOptions{Content: playwright.String(bundle.code)}); err != nil {
		return nil, fault.Wrap(err, "stage: hot-reloading templates")
	}
	stage.pruneRemovedTemplates(loaded.Templates)
	return bundle.sources, stage.takePageError()
}

const blankPagePath = "/.moviefilm-stage"

func (stage *Stage) openBlankPageOnTheSiteOf(scenes []script.Scene) error {
	site, filmsASite := siteOfTheFirstFilmedPage(scenes)
	if !filmsASite {
		if _, err := stage.page.Goto("about:blank"); err != nil {
			return fault.Wrap(err, "stage: clearing the blank page")
		}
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
	if stage.Density() == density {
		return nil
	}
	stage.setDensity(0)
	stage.loaded = false
	if err := stage.openPageAt(density); err != nil {
		return err
	}
	stage.setDensity(density)
	return nil
}

func (stage *Stage) openPageAt(density float64) error {
	browser, err := stage.restartBrowserAt(density)
	if err != nil {
		return err
	}
	stage.clearLayerState()
	stage.clearErrors()
	if stage.page, err = browser.NewPage(playwright.BrowserNewPageOptions{DeviceScaleFactor: playwright.Float(density)}); err != nil {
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
	stage.page.OnResponse(stage.noteResponse)
	stage.page.OnFrameNavigated(func(frame playwright.Frame) {
		stage.noteChanged()
		if stage.areClocksHeld() {
			go stage.holdNavigatedFrame(frame)
		}
		if frame.Name() == appName {
			if recording := stage.recordingNow(); recording != nil && recording.isCassetteActive() {
				recording.navWait.Add(1)
				go func() {
					defer recording.navWait.Done()
					stage.captureNavigatedAppCassette(frame, recording)
				}()
			}
		}
	})
	if err := stage.page.ExposeBinding(cassettePushName, func(_ *playwright.BindingSource, args ...any) any {
		if len(args) > 0 {
			if payload, ok := args[0].(string); ok {
				stage.receiveCassetteBatch(payload)
			}
		}
		return nil
	}); err != nil {
		return fault.Wrap(err, "stage: listening to cassette events")
	}
	return fault.Wrap(stage.page.ExposeBinding(changedName, func(*playwright.BindingSource, ...any) any {
		stage.noteChanged()
		return nil
	}), "stage: listening to the page")
}

func (stage *Stage) restartBrowserAt(density float64) (playwright.Browser, error) {
	stage.lock.Lock()
	driver, running := stage.driver, stage.browser
	stage.browser = nil
	stage.lock.Unlock()
	if driver == nil {
		return nil, fault.Errorf("stage: the stage is closed")
	}
	if running != nil {
		running.Close()
	}
	started, err := driver.Chromium.Launch(playwright.BrowserTypeLaunchOptions{Headless: playwright.Bool(true), Args: browserArguments(density)})
	if err != nil {
		return nil, fault.Wrap(err, "stage: starting the browser")
	}
	stage.lock.Lock()
	if stage.driver == nil {
		stage.lock.Unlock()
		started.Close()
		return nil, fault.Errorf("stage: the stage is closed")
	}
	stage.browser = started
	stage.lock.Unlock()
	return started, nil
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
	stage.closeOnce.Do(func() {
		stage.lock.Lock()
		browser, driver, stopClose := stage.browser, stage.driver, stage.stopClose
		stage.browser, stage.driver, stage.stopClose = nil, nil, nil
		stage.lock.Unlock()
		if stopClose != nil {
			stopClose()
		}
		if browser != nil {
			browser.Close()
		}
		if driver != nil {
			stage.closeErr = driver.Stop()
		}
	})
	return stage.closeErr
}

func (stage *Stage) setClocksHeld(held bool) {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	stage.clocksHeld = held
}

func (stage *Stage) areClocksHeld() bool {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	return stage.clocksHeld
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
	if message.Type() == "error" {
		stage.consoleErrors = append(stage.consoleErrors, message.Text())
		if extra := len(stage.consoleErrors) - consoleLinesKept; extra > 0 {
			stage.consoleErrors = slices.Delete(stage.consoleErrors, 0, extra)
		}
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
	return slices.Clone(stage.consoleErrors)
}

func (stage *Stage) takeConsoleErrors() []string {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	consoleErrors := stage.consoleErrors
	stage.consoleErrors = nil
	return consoleErrors
}

func (stage *Stage) peekConsoleErrors() []string {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	return slices.Clone(stage.consoleErrors)
}

func (stage *Stage) clearErrors() {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	stage.consoleErrors = nil
	stage.pageErrors = nil
}

func (stage *Stage) takePageErrors() []string {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	pageErrors := stage.pageErrors
	stage.pageErrors = nil
	return pageErrors
}

func (stage *Stage) peekPageErrors() []string {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	return slices.Clone(stage.pageErrors)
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
	if tapedCalls[function] {
		stage.tape(function, given)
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
	if stage.page == nil {
		return nil
	}
	return stage.page.Frame(playwright.PageFrameOptions{Name: playwright.String(appName)})
}

func (stage *Stage) requireApp() (playwright.Frame, error) {
	app := stage.app()
	if app == nil {
		return nil, fault.Errorf("stage: no app frame is available")
	}
	return app, nil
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

func (stage *Stage) hasLayer(name string) bool {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	return stage.liveLayers[name] != nil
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

func (stage *Stage) pruneRemovedTemplates(templates map[string]script.Template) {
	stage.layerLock.Lock()
	defer stage.layerLock.Unlock()
	for name, state := range stage.liveLayers {
		if strings.HasPrefix(state.template, "__builtin_") {
			continue
		}
		if _, exists := templates[state.template]; !exists {
			delete(stage.liveLayers, name)
		}
	}
}
