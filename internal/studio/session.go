package studio

import (
	"context"
	"log"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/setup"
	"github.com/gleno/moviefilm/internal/stage"
)

type ShotRequest struct {
	At       string         `json:"at,omitzero"`
	Only     string         `json:"only,omitzero"`
	Every    string         `json:"every,omitzero"`
	Template string         `json:"template,omitzero"`
	Size     string         `json:"size,omitzero"`
	State    string         `json:"state,omitzero"`
	Args     map[string]any `json:"args,omitzero"`
	Strict   bool           `json:"strict,omitzero"`
}

type ShotResult struct {
	Jpeg   []byte            `json:"-"`
	At     string            `json:"at,omitzero"`
	Range  string            `json:"range,omitzero"`
	Report stage.AuditReport `json:"report"`
}

type FilmRequest struct {
	Only    string  `json:"only,omitzero"`
	Output  string  `json:"output,omitzero"`
	Fps     int     `json:"fps,omitzero"`
	Density float64 `json:"density,omitzero"`
	Strict  bool    `json:"strict,omitzero"`
}

type Filmed struct {
	Path        string            `json:"path"`
	Duration    float64           `json:"duration"`
	Scenes      []int             `json:"scenes"`
	Diagnostics []film.Diagnostic `json:"diagnostics"`
}

type Assembled struct {
	Path   string `json:"path"`
	Scenes []int  `json:"scenes"`
}

type _Session struct {
	turn         sync.Mutex
	opening      Opening
	root         context.Context
	showRoot     context.Context
	cancelShows  context.CancelCauseFunc
	stage        *stage.Stage
	clock        *_Clock
	situation    *_Situation
	sources      _Sources
	loadedOnce   bool
	filmedScenes map[int]film.FilmedScene
	stopSetup    func()
	stopWatching func() error
}

func (session *_Session) showParent() context.Context {
	if session.showRoot != nil {
		return session.showRoot
	}
	return session.root
}

func (session *_Session) settle() {
	if session.sources.isStale() {
		session.reload()
	}
}

func (session *_Session) reload() {
	clear(session.filmedScenes)
	sources := _Sources{paths: session.sources.paths, fingerprint: fingerprintOf(session.sources.paths)}
	show, err := session.rehearse(&sources)
	session.sources = sources
	place := session.situation.place()
	if err != nil {
		session.situation.enter(_Broken{_Place: place, problem: err.Error()})
		return
	}
	clamped := show.clamp(place.at)
	if !session.loadedOnce {
		session.loadedOnce = true
		session.perform(show, film.ResolvedPoint{SceneIndex: clamped.Scene})
		return
	}
	session.situation.enter(_Showing{_Place: _Place{show: show, at: clamped}})
}

func (session *_Session) rehearse(sources *_Sources) (*_Show, error) {
	path := session.opening.ScriptPath
	session.announce("reading the script")
	loaded, err := script.Load(session.root, path)
	if err != nil {
		return nil, err
	}
	templateFiles := []string{path}
	for _, name := range slices.Sorted(maps.Keys(loaded.Templates)) {
		templateFiles = append(templateFiles, loaded.Templates[name].Jsx)
	}
	sources.watch(templateFiles)
	show := &_Show{loaded: loaded}
	show.ctx = ioc.WithProvided(session.opening.Provide(session.showParent(), loaded), ioc.As[film.PlayClock](session.clock))

	session.announce("making the voices and the sounds")
	plannedScenes, err := film.Plan(show.ctx)
	if err != nil {
		return nil, err
	}
	show.rehearse(plannedScenes)

	if err := session.setUpOnce(show.ctx); err != nil {
		return nil, err
	}
	session.announce("building the templates")
	var loadedSources []string
	if session.loadedOnce {
		loadedSources, err = session.stage.ReloadTemplates(show.ctx)
	} else {
		loadedSources, err = session.stage.Load(show.ctx)
	}
	if err != nil {
		return nil, err
	}
	if err := session.watchStage(); err != nil {
		return nil, err
	}
	sources.watch(append([]string{path}, loadedSources...))
	return show, nil
}

func (session *_Session) announce(note string) {
	session.situation.enter(_Loading{_Place: session.situation.place(), note: note})
}

func (session *_Session) setUpOnce(ctx context.Context) error {
	if session.stopSetup != nil {
		return nil
	}
	session.announce("starting what the script needs")
	served, stop, err := setup.Start(ctx)
	if err != nil {
		return err
	}
	session.stopSetup = stop
	context.AfterFunc(served, func() {
		cause := context.Cause(served)
		if session.cancelShows != nil {
			session.cancelShows(cause)
		}
		act(session, func(session *_Session) {
			session.situation.enter(_Broken{_Place: session.situation.place(), problem: cause.Error()})
		})
	})
	return nil
}

func (session *_Session) watchStage() error {
	if err := session.stopWatchingStage(); err != nil {
		log.Printf("studio: %v", err)
	}
	var err error
	session.stopWatching, err = session.stage.Watch(session.situation.audience)
	return err
}

func (session *_Session) stopWatchingStage() error {
	stop := session.stopWatching
	session.stopWatching = nil
	if stop == nil {
		return nil
	}
	return stop()
}

func (session *_Session) perform(show *_Show, from film.ResolvedPoint) {
	ctx, cancel := context.WithCancel(show.ctx)
	beat := show.nearestBeat(from.SceneIndex, from.Position)
	run := &_Run{
		situation:  session.situation,
		stage:      session.stage,
		clock:      session.clock,
		show:       show,
		at:         show.clamp(Position{Scene: from.SceneIndex, Beat: beat}),
		startPoint: from,
		cancel:     cancel,
		done:       make(chan struct{}),
	}
	session.situation.enter(run)
	go run.perform(ctx)
}

func (session *_Session) play() error {
	state, place := session.situation.snapshot()
	if state.Status == endedStatus || state.Status == brokenStatus || state.Status == showingStatus {
		beat := place.at.Beat
		pos := film.Position{}
		if place.at.Scene < len(place.show.beats) && beat < len(place.show.beats[place.at.Scene]) {
			pos = place.show.beats[place.at.Scene][beat]
		}
		if state.Status == endedStatus || state.Status == brokenStatus {
			place.at = place.show.clamp(Position{})
			pos = film.Position{}
		}
		session.perform(place.show, film.ResolvedPoint{SceneIndex: place.at.Scene, Position: pos})
	}
	session.clock.resume()
	session.situation.publish()
	return nil
}

func (session *_Session) pause() {
	session.clock.pause()
	session.situation.publish()
}

func (session *_Session) gotoAddress(ctx context.Context, written string, play bool) error {
	state, place := session.situation.snapshot()
	if state.Problem != "" {
		return fault.Errorf("%s", state.Problem)
	}
	resolved, err := place.show.resolveAddress(written)
	if err != nil {
		return err
	}
	if play {
		session.clock.resume()
	} else {
		session.clock.pause()
	}
	session.perform(place.show, resolved)
	if !play {
		session.awaitStillness(ctx)
	}
	return nil
}

func (session *_Session) awaitStillness(ctx context.Context) {
	session.situation.awaitStillness(ctx)
}

func (session *_Session) shoot(ctx context.Context, request ShotRequest) (ShotResult, error) {
	state, place := session.situation.snapshot()
	if state.Problem != "" {
		return ShotResult{}, fault.Errorf("%s", state.Problem)
	}
	show := place.show

	if request.Template != "" {
		shown, err := parseShown(show.loaded, request)
		if err != nil {
			return ShotResult{}, err
		}
		session.situation.enter(_Showing{_Place: place})
		if err := session.stage.ShowAlone(shown); err != nil {
			return ShotResult{}, err
		}
		shot, report, err := session.stage.ShotWithAudit()
		return ShotResult{Jpeg: shot, Report: report}, err
	}

	if request.Only != "" {
		every := 500 * time.Millisecond
		if request.Every != "" {
			parsed, err := time.ParseDuration(request.Every)
			if err != nil || parsed < shortestEvery {
				return ShotResult{}, fault.Errorf("every=%q must be a duration >= %s", request.Every, shortestEvery)
			}
			every = parsed
		}
		chosen, err := script.ParseRange(request.Only)
		if err != nil {
			return ShotResult{}, err
		}
		plannedRange, err := session.planRangeForShow(show, place, chosen)
		if err != nil {
			return ShotResult{}, err
		}
		session.situation.enter(_Showing{_Place: place})
		if err := session.stopWatchingStage(); err != nil {
			return ShotResult{}, err
		}
		frames, report, err := session.stage.CaptureVirtualRange(show.ctx, plannedRange, every)
		watchErr := session.watchStage()
		if err := fault.Coalesce(err, watchErr); err != nil {
			return ShotResult{}, err
		}
		jpegBytes, err := ComposeStripFrames(frames)
		return ShotResult{Jpeg: jpegBytes, Range: request.Only, Report: report}, err
	}

	if request.At != "" && strings.TrimSpace(request.At) != "here" {
		resolved, err := show.resolveAddress(request.At)
		if err != nil {
			return ShotResult{}, err
		}
		if resolved.FromLive {
			shot, report, err := session.stage.ShotWithAudit()
			return ShotResult{Jpeg: shot, At: request.At, Report: report}, err
		}
		session.situation.enter(_Showing{_Place: _Place{show: show, at: show.clamp(Position{Scene: resolved.SceneIndex, Beat: show.nearestBeat(resolved.SceneIndex, resolved.Position)})}})
		if err := session.stopWatchingStage(); err != nil {
			return ShotResult{}, err
		}
		hurry := film.BuildHurryScenes(show.loaded, resolved.SceneIndex)
		target := show.plannedScenes[resolved.SceneIndex].ScenePlay
		target.From = resolved.Position
		target.FromOffset = resolved.Offset
		overlays, kept := film.FoldStateBefore(show.loaded, resolved.SceneIndex)
		target.Overlays = overlays
		target.KeptLayers = kept
		shot, report, err := session.stage.CaptureVirtualPoint(show.ctx, hurry, target)
		watchErr := session.watchStage()
		return ShotResult{Jpeg: shot, At: request.At, Report: report}, fault.Coalesce(err, watchErr)
	}

	session.awaitStillness(ctx)
	if problem := session.situation.state().Problem; problem != "" {
		return ShotResult{}, fault.Errorf("%s", problem)
	}
	shot, report, err := session.stage.ShotWithAudit()
	return ShotResult{Jpeg: shot, At: "here", Report: report}, err
}

func (session *_Session) filmRange(ctx context.Context, request FilmRequest) (Filmed, error) {
	state, place := session.situation.snapshot()
	if state.Problem != "" {
		return Filmed{}, fault.Errorf("%s", state.Problem)
	}
	show := place.show

	loaded := show.loaded
	var densityOverride *float64
	var fpsOverride *int
	if request.Fps > 0 {
		fps := request.Fps
		fpsOverride = &fps
	}
	if request.Density > 0 {
		density := request.Density
		densityOverride = &density
	}
	if densityOverride != nil || fpsOverride != nil {
		updated, err := loaded.Moviefilm.WithOverrides(densityOverride, fpsOverride)
		if err != nil {
			return Filmed{}, err
		}
		loaded.Moviefilm = updated
	}

	filmBase, cancelFilm := context.WithCancelCause(ctx)
	defer cancelFilm(nil)
	if parent := session.showParent(); parent != nil {
		stopWatchParent := context.AfterFunc(parent, func() {
			cancelFilm(context.Cause(parent))
		})
		defer stopWatchParent()
	}
	filmCtx := ioc.WithProvided(session.opening.Provide(filmBase, loaded), ioc.As[film.ScenePlayer](session.stage))

	var plannedRange film.PlannedRange
	var err error
	if request.Only == "" {
		plannedRange, err = film.PlanRange(filmCtx, nil)
	} else {
		chosen, parseErr := script.ParseRange(request.Only)
		if parseErr != nil {
			return Filmed{}, parseErr
		}
		plannedRange, err = session.planRangeForContext(filmCtx, loaded, show, place, chosen)
	}
	if err != nil {
		return Filmed{}, err
	}

	output := request.Output
	if output == "" {
		if request.Only != "" {
			fromLabel := sanitizeLabel(plannedRange.FromLabel)
			toLabel := sanitizeLabel(plannedRange.ToLabel)
			output = filepath.Join(loaded.Workshop(), "clips", fromLabel+"--"+toLabel+".mp4")
		} else if session.opening.OutputPath != "" {
			output = session.opening.OutputPath
		} else {
			output = loaded.DefaultOutput()
		}
	}

	firstScene := plannedRange.Scenes[0].SceneIndex
	filmingPlace := _Place{show: show, at: show.clamp(Position{Scene: firstScene})}
	session.situation.enter(_Filming{_Place: filmingPlace})
	defer func() {
		lastScene := plannedRange.Scenes[len(plannedRange.Scenes)-1].SceneIndex
		session.situation.enter(_Showing{_Place: _Place{show: show, at: show.clamp(Position{Scene: lastScene})}})
	}()
	if err := session.stopWatchingStage(); err != nil {
		return Filmed{}, err
	}

	if request.Density > 0 && request.Density != show.loaded.Moviefilm.PixelDensity() {
		if _, err := session.stage.Load(filmCtx); err != nil {
			return Filmed{}, fault.Coalesce(err, session.watchStage())
		}
	}

	var filmedScenes []film.FilmedScene
	var before film.FilmedScene
	if prev, ok := session.filmedScenes[firstScene-1]; ok && len(plannedRange.HurryScenes) == 0 {
		before = prev
	}
	for _, hurry := range plannedRange.HurryScenes {
		if err := session.stage.HurryScene(filmCtx, hurry); err != nil {
			return Filmed{}, fault.Coalesce(fault.Wrapf(err, "moviefilm.scenes[%d]", hurry.SceneIndex), session.watchStage())
		}
	}
	for _, plannedScene := range plannedRange.Scenes {
		prepared := plannedScene.After(before)
		prepared.ScenePlay.Strict = request.Strict
		filmedScene, err := film.FilmScene(filmCtx, plannedScene.SceneIndex, prepared)
		if err != nil {
			return Filmed{}, fault.Coalesce(err, session.watchStage())
		}
		filmedScenes = append(filmedScenes, filmedScene)
		session.filmedScenes[plannedScene.SceneIndex] = filmedScene
		before = filmedScene
	}

	if err := film.AssembleFilmedScenesTo(filmCtx, output, filmedScenes); err != nil {
		return Filmed{}, fault.Coalesce(err, session.watchStage())
	}
	if err := session.watchStage(); err != nil {
		return Filmed{}, err
	}

	var totalDuration time.Duration
	var sceneIndices []int
	var diagnostics []film.Diagnostic
	for _, filmedScene := range filmedScenes {
		totalDuration += filmedScene.PictureFile.FrameRate.Rounded(filmedScene.Played.Length)
		sceneIndices = append(sceneIndices, filmedScene.PlannedScene.SceneIndex)
		diagnostics = append(diagnostics, filmedScene.Played.Diagnostics...)
	}
	if diagnostics == nil {
		diagnostics = []film.Diagnostic{}
	}
	return Filmed{
		Path:        output,
		Duration:    totalDuration.Seconds(),
		Scenes:      sceneIndices,
		Diagnostics: diagnostics,
	}, nil
}

func (session *_Session) assemble(ctx context.Context, output string) (Assembled, error) {
	scenes := slices.Sorted(maps.Keys(session.filmedScenes))
	if len(scenes) == 0 {
		return Assembled{}, fault.Errorf("no scene has been filmed yet")
	}
	var filmedScenes []film.FilmedScene
	for _, sceneIndex := range scenes {
		filmedScenes = append(filmedScenes, session.filmedScenes[sceneIndex])
	}
	show := session.situation.place().show
	if output == "" {
		if session.opening.OutputPath != "" {
			output = session.opening.OutputPath
		} else {
			output = show.loaded.DefaultOutput()
		}
	}
	if err := film.AssembleFilmedScenesTo(show.ctx, output, filmedScenes); err != nil {
		return Assembled{}, err
	}
	return Assembled{Path: output, Scenes: scenes}, nil
}

func (session *_Session) planRangeForShow(show *_Show, place _Place, chosen script.Range) (film.PlannedRange, error) {
	return session.planRangeForContext(show.ctx, show.loaded, show, place, chosen)
}

func (session *_Session) planRangeForContext(ctx context.Context, loaded script.Script, show *_Show, place _Place, chosen script.Range) (film.PlannedRange, error) {
	if chosen.From != nil && chosen.From.HasAnchor && chosen.From.Anchor == "here" {
		beat := place.at.Beat
		pos := film.Position{}
		if place.at.Scene < len(show.beats) && beat < len(show.beats[place.at.Scene]) {
			pos = show.beats[place.at.Scene][beat]
		}
		liveFrom := film.ResolvedPoint{
			SceneIndex: place.at.Scene,
			Position:   pos,
			Offset:     chosen.From.Offset,
			FromLive:   true,
		}
		return film.PlanLiveRange(loaded, show.plannedScenes, liveFrom, chosen)
	}
	return film.PlanRange(ctx, &chosen)
}

func (session *_Session) performStep(ctx context.Context, written string) error {
	session.awaitStillness(ctx)
	state, place := session.situation.snapshot()
	if state.Problem != "" {
		return fault.Errorf("%s", state.Problem)
	}
	step, err := place.show.loaded.ReadStep(ctx, written)
	if err != nil {
		return err
	}
	act := step.Act()
	if act == nil {
		return fault.Errorf("step %q has no live action", written)
	}
	return session.stage.Act(ioc.WithOverride(place.show.ctx, ioc.As[film.PlayClock](film.WallClock{})), act)
}

func (session *_Session) close() error {
	session.situation.close()
	watching := session.stopWatchingStage()
	if session.stopSetup != nil {
		session.stopSetup()
	}
	return fault.Coalesce(watching, session.stage.Close())
}

func parseShown(loaded script.Script, request ShotRequest) (stage.Shown, error) {
	template, isDeclared := loaded.Templates[request.Template]
	if !isDeclared {
		return stage.Shown{}, fault.Errorf("no template named %q; the script declares %v", request.Template, slices.Sorted(maps.Keys(loaded.Templates)))
	}
	shown := stage.Shown{
		Template: request.Template,
		TemplateChange: film.TemplateChange{
			State:     request.State,
			Arguments: request.Args,
		},
	}
	if shown.TemplateChange.State == "" && len(template.States) > 0 {
		shown.TemplateChange.State = template.States[0]
	}
	if request.Size != "" {
		parsed, err := script.ParseSize(request.Size)
		if err != nil {
			return stage.Shown{}, err
		}
		shown.Size = &parsed
	}
	return shown, nil
}

func sanitizeLabel(label string) string {
	if label == "" {
		return "clip"
	}
	replacer := strings.NewReplacer("/", "_", ":", "-", " ", "_", "+", "plus")
	return replacer.Replace(label)
}
