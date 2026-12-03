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
	Html    bool    `json:"html,omitzero"`
	Fps     int     `json:"fps,omitzero"`
	Density float64 `json:"density,omitzero"`
	Strict  bool    `json:"strict,omitzero"`
}

type Filmed struct {
	Path        string            `json:"path"`
	Html        string            `json:"html,omitzero"`
	Duration    float64           `json:"duration"`
	Scenes      []int             `json:"scenes"`
	Diagnostics []film.Diagnostic `json:"diagnostics"`
}

type Assembled struct {
	Path   string `json:"path"`
	Scenes []int  `json:"scenes"`
}

type _Session struct {
	turn              sync.Mutex
	opening           Opening
	root              context.Context
	showRoot          context.Context
	cancelShows       context.CancelCauseFunc
	stage             *stage.Stage
	stageDensity      float64
	stageNeedsRestore bool
	clock             *_Clock
	situation         *_Situation
	sources           _Sources
	loadedOnce        bool
	filmedScenes      map[int]film.FilmedScene
	stopSetup         func()
	stopSetupWatch    func() bool
	stopWatching      func() error
}

func (session *_Session) showParent() context.Context {
	if session.showRoot != nil {
		return session.showRoot
	}
	return session.root
}

func (session *_Session) commandContext(ctx context.Context, base context.Context) (context.Context, context.CancelFunc) {
	if base == nil {
		base = session.showParent()
	}
	if base == nil {
		base = context.Background()
	}
	bridged, cancel := context.WithCancelCause(base)
	var stopCaller func() bool
	if ctx != nil {
		if ctx.Err() != nil {
			cancel(context.Cause(ctx))
		} else {
			stopCaller = context.AfterFunc(ctx, func() {
				cancel(context.Cause(ctx))
			})
		}
	}
	var stopParent func() bool
	if parent := session.showParent(); parent != nil && parent != base {
		if parent.Err() != nil {
			cancel(context.Cause(parent))
		} else {
			stopParent = context.AfterFunc(parent, func() {
				cancel(context.Cause(parent))
			})
		}
	}
	return bridged, func() {
		if stopCaller != nil {
			stopCaller()
		}
		if stopParent != nil {
			stopParent()
		}
		cancel(nil)
	}
}

func (session *_Session) clearSetup() {
	if session.stopSetupWatch != nil {
		session.stopSetupWatch()
		session.stopSetupWatch = nil
	}
	if session.stopSetup != nil {
		session.stopSetup()
		session.stopSetup = nil
	}
}

func (session *_Session) settle() {
	if session.sources.isStale() {
		session.reload()
	}
}

func (session *_Session) reload() {
	clear(session.filmedScenes)
	if session.showRoot != nil && session.showRoot.Err() != nil && session.root.Err() == nil {
		session.clearSetup()
		session.showRoot, session.cancelShows = context.WithCancelCause(session.root)
	}
	sources := _Sources{paths: session.sources.paths, fingerprint: fingerprintOf(session.sources.paths)}
	show, stageReset, err := session.rehearse(&sources)
	session.sources = sources
	place := session.situation.place()
	if err != nil {
		session.situation.enter(_Broken{_Place: place, problem: err.Error()})
		return
	}
	clamped := show.clamp(place.at)
	if !session.loadedOnce {
		session.loadedOnce = true
		session.stageNeedsRestore = false
		session.perform(show, film.ResolvedPoint{SceneIndex: clamped.Scene})
		return
	}
	if stageReset || session.stageNeedsRestore {
		if err := session.restoreStageTo(show.ctx, show, clamped.Scene, show.positionAt(clamped)); err != nil {
			session.situation.enter(_Broken{_Place: _Place{show: show, at: clamped}, problem: err.Error()})
			return
		}
		session.stageNeedsRestore = false
	}
	session.situation.enter(_Showing{_Place: _Place{show: show, at: clamped}})
}

func (session *_Session) rehearse(sources *_Sources) (*_Show, bool, error) {
	path := session.opening.ScriptPath
	session.announce("reading the script")
	loaded, err := script.Load(session.root, path)
	if err != nil {
		return nil, false, err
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
		return nil, false, err
	}
	show.rehearse(plannedScenes)

	if err := session.setUpOnce(show.ctx); err != nil {
		return nil, false, err
	}
	session.announce("building the templates")
	stageReset := !session.loadedOnce || (session.stage != nil && session.stage.NeedsLoad(loaded))
	var loadedSources []string
	if stageReset {
		session.stageNeedsRestore = true
		loadedSources, err = session.stage.Load(show.ctx)
	} else {
		loadedSources, err = session.stage.ReloadTemplates(show.ctx)
	}
	if err != nil {
		return nil, false, err
	}
	session.stageDensity = loaded.Moviefilm.PixelDensity()
	if err := session.watchStage(); err != nil {
		return nil, false, err
	}
	sources.watch(append([]string{path}, loadedSources...))
	return show, stageReset, nil
}

func (session *_Session) restoreStageTo(ctx context.Context, show *_Show, sceneIndex int, position film.Position) error {
	if show == nil || session.stage == nil || sceneIndex < 0 || sceneIndex >= len(show.plannedScenes) {
		return nil
	}
	performCtx := ioc.WithOverride(ctx, show.loaded, ioc.As[film.PlayClock](film.WallClock{}))
	for _, hurryScene := range film.BuildHurryScenes(show.loaded, sceneIndex) {
		if err := session.stage.HurryScene(performCtx, hurryScene); err != nil {
			return fault.Wrapf(err, "moviefilm.scenes[%d]", hurryScene.SceneIndex)
		}
	}
	zero := time.Duration(0)
	stopPosition := position
	scenePlay := show.plannedScenes[sceneIndex].ScenePlay
	scenePlay.From = position
	scenePlay.FromOffset = 0
	scenePlay.FromLive = false
	scenePlay.To = &stopPosition
	scenePlay.ToOffset = &zero
	scenePlay.IncludeAtStop = false
	overlays, kept := film.FoldStateBefore(show.loaded, sceneIndex)
	scenePlay.Overlays = overlays
	scenePlay.KeptLayers = kept
	for _, err := range session.stage.Perform(performCtx, scenePlay) {
		if err != nil {
			return fault.Wrapf(err, "moviefilm.scenes[%d]", sceneIndex)
		}
	}
	return nil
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
	showRoot := session.showRoot
	cancelShows := session.cancelShows
	session.stopSetupWatch = context.AfterFunc(served, func() {
		cause := context.Cause(served)
		if cancelShows != nil {
			cancelShows(cause)
		}
		act(session, func(session *_Session) {
			if session.showRoot != showRoot {
				return
			}
			problem := "setup stopped"
			if cause != nil {
				problem = cause.Error()
			}
			session.situation.enter(_Broken{_Place: session.situation.place(), problem: problem})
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

func readyShow(state State, place _Place, action string) (*_Show, error) {
	if state.Problem != "" {
		return nil, fault.Errorf("%s", state.Problem)
	}
	if state.Status == brokenStatus {
		return nil, fault.Errorf("the studio is broken")
	}
	if place.show == nil || place.show.ctx == nil {
		return nil, fault.Errorf("the script is not loaded")
	}
	if place.show.ctx.Err() != nil {
		return nil, fault.Wrapf(context.Cause(place.show.ctx), "cannot %s", action)
	}
	return place.show, nil
}

func (session *_Session) play() error {
	state, place := session.situation.snapshot()
	show, err := readyShow(state, place, "play")
	if err != nil {
		return err
	}
	if state.Status == endedStatus || state.Status == showingStatus {
		position := show.positionAt(place.at)
		if state.Status == endedStatus {
			place.at = show.clamp(Position{})
			position = film.Position{}
		}
		session.perform(show, film.ResolvedPoint{SceneIndex: place.at.Scene, Position: position})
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
	if err := ctx.Err(); err != nil {
		return err
	}
	state, place := session.situation.snapshot()
	show, err := readyShow(state, place, "goto")
	if err != nil {
		return err
	}
	resolved, err := show.resolveAddress(written)
	if err != nil {
		return err
	}
	if resolved.FromLive {
		if resolved.Offset != 0 {
			return fault.Errorf("cannot goto %q: live point here does not support a time offset", written)
		}
		_, place, show, _, err = session.settleLive(ctx, "goto")
		if err != nil {
			return err
		}
		resolved.SceneIndex = place.at.Scene
		resolved.Position = show.positionAt(place.at)
	}
	if play {
		session.clock.resume()
	} else {
		session.clock.pause()
	}
	if !resolved.FromLive {
		session.stageNeedsRestore = false
	}
	session.perform(show, resolved)
	if !play {
		if err := session.awaitStillness(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (session *_Session) awaitStillness(ctx context.Context) error {
	return session.situation.awaitStillness(ctx)
}

func (session *_Session) withStillStage(ctx context.Context, run func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	wasPlaying := !session.clock.paused()
	if wasPlaying {
		session.clock.pause()
		defer session.clock.resume()
	}
	if err := session.awaitStillness(ctx); err != nil {
		return err
	}
	return run()
}

func (session *_Session) peekAudit(ctx context.Context) (stage.AuditReport, error) {
	var report stage.AuditReport
	err := session.withStillStage(ctx, func() error {
		var auditErr error
		report, auditErr = session.stage.PeekAudit()
		return auditErr
	})
	return report, err
}

func (session *_Session) shootLive(ctx context.Context, at string) (ShotResult, error) {
	var result ShotResult
	err := session.withStillStage(ctx, func() error {
		if problem := session.situation.state().Problem; problem != "" {
			return fault.Errorf("%s", problem)
		}
		shot, report, shotErr := session.stage.ShotWithAudit()
		if shotErr != nil {
			return shotErr
		}
		result = ShotResult{Jpeg: shot, At: at, Report: report}
		return nil
	})
	return result, err
}

func isLiveRangeChoice(chosen script.Range) bool {
	return chosen.From != nil && chosen.From.HasAnchor && chosen.From.Anchor == "here" && chosen.From.Offset == 0
}

func (session *_Session) settleLive(ctx context.Context, action string) (State, _Place, *_Show, bool, error) {
	wasPlaying := !session.clock.paused()
	if wasPlaying {
		session.clock.pause()
	}
	if err := session.awaitStillness(ctx); err != nil {
		if wasPlaying {
			session.clock.resume()
		}
		return State{}, _Place{}, nil, false, err
	}
	if err := ctx.Err(); err != nil {
		if wasPlaying {
			session.clock.resume()
		}
		return State{}, _Place{}, nil, false, err
	}
	state, place := session.situation.snapshot()
	show, err := readyShow(state, place, action)
	if err != nil {
		return State{}, _Place{}, nil, false, err
	}
	return state, place, show, wasPlaying, nil
}

func endPlaceOf(show *_Show, planned film.PlannedScene) _Place {
	endPosition := planned.ScenePlay.End()
	if planned.ScenePlay.To != nil {
		endPosition = *planned.ScenePlay.To
	}
	return _Place{show: show, at: show.clamp(Position{Scene: planned.SceneIndex, Beat: show.nearestBeat(planned.SceneIndex, endPosition)})}
}

func (session *_Session) shoot(ctx context.Context, request ShotRequest) (ShotResult, error) {
	if err := ctx.Err(); err != nil {
		return ShotResult{}, err
	}
	state, place := session.situation.snapshot()
	show, err := readyShow(state, place, "shoot")
	if err != nil {
		return ShotResult{}, err
	}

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
		wasPlaying := false
		if isLiveRangeChoice(chosen) {
			var settleErr error
			_, place, show, wasPlaying, settleErr = session.settleLive(ctx, "shoot")
			if settleErr != nil {
				return ShotResult{}, settleErr
			}
		}
		commandCtx, cancelCommand := session.commandContext(ctx, show.ctx)
		defer cancelCommand()
		plannedRange, err := session.planRangeForContext(commandCtx, show.loaded, show, place, chosen)
		if err != nil {
			if wasPlaying {
				session.clock.resume()
			}
			return ShotResult{}, err
		}
		first := plannedRange.Scenes[0]
		firstPlace := _Place{show: show, at: show.clamp(Position{Scene: first.SceneIndex, Beat: show.nearestBeat(first.SceneIndex, first.ScenePlay.From)})}
		session.situation.enter(_Showing{_Place: firstPlace})
		if err := session.stopWatchingStage(); err != nil {
			return ShotResult{}, err
		}
		isLiveRange := first.ScenePlay.FromLive
		if !isLiveRange {
			if err := session.stage.ResetApp(); err != nil {
				watchErr := session.watchStage()
				return ShotResult{}, fault.Coalesce(err, watchErr)
			}
		}
		frames, report, err := session.stage.CaptureVirtualRange(commandCtx, plannedRange, every)
		if err == nil {
			if !isLiveRange {
				session.stageNeedsRestore = false
			}
			session.situation.enter(_Showing{_Place: endPlaceOf(show, plannedRange.Scenes[len(plannedRange.Scenes)-1])})
		}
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
			if resolved.Offset != 0 {
				return ShotResult{}, fault.Errorf("cannot shoot %q: live point here does not support a time offset", request.At)
			}
			return session.shootLive(ctx, request.At)
		}
		session.situation.enter(_Showing{_Place: _Place{show: show, at: show.clamp(Position{Scene: resolved.SceneIndex, Beat: show.nearestBeat(resolved.SceneIndex, resolved.Position)})}})
		if err := session.stopWatchingStage(); err != nil {
			return ShotResult{}, err
		}
		if err := session.stage.ResetApp(); err != nil {
			watchErr := session.watchStage()
			return ShotResult{}, fault.Coalesce(err, watchErr)
		}
		hurry := film.BuildHurryScenes(show.loaded, resolved.SceneIndex)
		target := show.plannedScenes[resolved.SceneIndex].ScenePlay
		target.From = resolved.Position
		target.FromOffset = resolved.Offset
		overlays, kept := film.FoldStateBefore(show.loaded, resolved.SceneIndex)
		target.Overlays = overlays
		target.KeptLayers = kept
		commandCtx, cancelCommand := session.commandContext(ctx, show.ctx)
		defer cancelCommand()
		shot, report, err := session.stage.CaptureVirtualPoint(commandCtx, hurry, target)
		if err == nil {
			session.stageNeedsRestore = false
		}
		watchErr := session.watchStage()
		return ShotResult{Jpeg: shot, At: request.At, Report: report}, fault.Coalesce(err, watchErr)
	}

	return session.shootLive(ctx, "here")
}

func (session *_Session) filmRange(ctx context.Context, request FilmRequest) (filmed Filmed, err error) {
	if err := ctx.Err(); err != nil {
		return Filmed{}, err
	}
	state, place := session.situation.snapshot()
	show, readyErr := readyShow(state, place, "film")
	if readyErr != nil {
		return Filmed{}, readyErr
	}

	loaded := show.loaded
	var densityOverride *float64
	var fpsOverride *int
	if request.Fps != 0 {
		fps := request.Fps
		fpsOverride = &fps
	}
	if request.Density != 0 {
		density := request.Density
		densityOverride = &density
	}
	if densityOverride != nil || fpsOverride != nil {
		updated, overrideErr := loaded.Moviefilm.WithOverrides(densityOverride, fpsOverride)
		if overrideErr != nil {
			return Filmed{}, overrideErr
		}
		loaded.Moviefilm = updated
	}

	var chosen script.Range
	hasRange := request.Only != ""
	wasPlaying := false
	if hasRange {
		var parseErr error
		chosen, parseErr = script.ParseRange(request.Only)
		if parseErr != nil {
			return Filmed{}, parseErr
		}
		if isLiveRangeChoice(chosen) {
			if request.Density != 0 {
				return Filmed{}, fault.Errorf("cannot override density on a live take from here")
			}
			var settleErr error
			_, place, show, wasPlaying, settleErr = session.settleLive(ctx, "film")
			if settleErr != nil {
				return Filmed{}, settleErr
			}
		}
	}

	filmBase, cancelFilm := context.WithCancelCause(ctx)
	defer cancelFilm(nil)
	if parent := session.showParent(); parent != nil {
		if parent.Err() != nil {
			cancelFilm(context.Cause(parent))
		} else {
			stopWatchParent := context.AfterFunc(parent, func() {
				cancelFilm(context.Cause(parent))
			})
			defer stopWatchParent()
		}
	}
	filmCtx := ioc.WithProvided(session.opening.Provide(filmBase, loaded), ioc.As[film.ScenePlayer](session.stage))

	var plannedRange film.PlannedRange
	if !hasRange {
		plannedRange, err = film.PlanRange(filmCtx, nil)
	} else {
		plannedRange, err = session.planRangeForContext(filmCtx, loaded, show, place, chosen)
	}
	if err != nil {
		if wasPlaying {
			session.clock.resume()
		}
		return Filmed{}, err
	}

	isLiveTake := len(plannedRange.Scenes) > 0 && plannedRange.Scenes[0].ScenePlay.FromLive
	if isLiveTake && request.Density != 0 {
		if wasPlaying {
			session.clock.resume()
		}
		return Filmed{}, fault.Errorf("cannot override density on a live take from here")
	}

	if request.Html && request.Output != "" && !strings.EqualFold(filepath.Ext(request.Output), ".html") {
		if wasPlaying {
			session.clock.resume()
		}
		return Filmed{}, fault.Errorf("--html writes HTML only; use a .html output path or omit output (got %q)", request.Output)
	}
	htmlOnly := request.Html || strings.EqualFold(filepath.Ext(request.Output), ".html")

	output := request.Output
	if output == "" {
		if request.Only != "" {
			fromLabel := sanitizeLabel(plannedRange.FromLabel)
			toLabel := sanitizeLabel(plannedRange.ToLabel)
			ext := ".mp4"
			if htmlOnly {
				ext = ".html"
			}
			output = filepath.Join(loaded.Workshop(), "clips", fromLabel+"--"+toLabel+ext)
		} else if session.opening.OutputPath != "" {
			output = session.opening.OutputPath
			if htmlOnly {
				output = film.HtmlBeside(output)
			}
		} else if htmlOnly {
			output = film.HtmlBeside(loaded.DefaultOutput())
		} else {
			output = loaded.DefaultOutput()
		}
	}

	first := plannedRange.Scenes[0]
	firstScene := first.SceneIndex
	filmingPlace := _Place{show: show, at: show.clamp(Position{Scene: firstScene, Beat: show.nearestBeat(firstScene, first.ScenePlay.From)})}
	reachedPlace := filmingPlace
	reachedPosition := first.ScenePlay.From
	session.situation.enter(_Filming{_Place: filmingPlace})
	defer func() {
		session.situation.enter(_Showing{_Place: reachedPlace})
	}()
	if stopErr := session.stopWatchingStage(); stopErr != nil {
		return Filmed{}, stopErr
	}

	currentDensity := session.stageDensity
	if currentDensity == 0 {
		currentDensity = show.loaded.Moviefilm.PixelDensity()
	}
	densityOverridden := false
	defer func() {
		var restoreErr error
		if densityOverridden {
			session.stageNeedsRestore = true
			if _, loadErr := session.stage.Load(show.ctx); loadErr != nil {
				restoreErr = loadErr
			} else {
				session.stageDensity = show.loaded.Moviefilm.PixelDensity()
				if show.ctx.Err() == nil {
					restoreErr = session.restoreStageTo(show.ctx, show, reachedPlace.at.Scene, reachedPosition)
					if restoreErr == nil {
						session.stageNeedsRestore = false
					}
				}
			}
		} else if !isLiveTake && err == nil {
			session.stageNeedsRestore = false
		}
		watchErr := session.watchStage()
		err = fault.Coalesce(err, restoreErr, watchErr)
		if err != nil {
			filmed = Filmed{}
		}
	}()

	if !isLiveTake {
		if resetErr := session.stage.ResetApp(); resetErr != nil {
			return Filmed{}, resetErr
		}
	}

	if loaded.Moviefilm.PixelDensity() != currentDensity {
		densityOverridden = true
		if _, loadErr := session.stage.Load(filmCtx); loadErr != nil {
			return Filmed{}, loadErr
		}
		session.stageDensity = loaded.Moviefilm.PixelDensity()
	}

	var filmedScenes []film.FilmedScene
	var before film.FilmedScene
	if !isLiveTake {
		if prev, ok := session.filmedScenes[firstScene-1]; ok {
			before = prev
		}
	}
	htmlOutput := ""
	if htmlOnly {
		htmlOutput = output
	}
	for _, hurry := range plannedRange.HurryScenes {
		hurry.Taped = htmlOnly
		if hurryErr := session.stage.HurryScene(filmCtx, hurry); hurryErr != nil {
			return Filmed{}, fault.Wrapf(hurryErr, "moviefilm.scenes[%d]", hurry.SceneIndex)
		}
	}
	for index, plannedScene := range plannedRange.Scenes {
		prepared, canonical := prepareSceneForFilm(plannedScene, before, request, show.loaded.Moviefilm, loaded.Moviefilm, isLiveTake)
		var filmedScene film.FilmedScene
		var filmErr error
		if htmlOnly {
			prepared.ScenePlay.Taped = true
			if index+1 < len(plannedRange.Scenes) {
				prepared.ScenePlay.CaptureClosing = film.NeedsClosingBefore(plannedRange.Scenes[index+1].ScenePlay)
			}
			filmedScene, filmErr = film.TapeScene(filmCtx, plannedScene.SceneIndex, prepared)
		} else {
			if canonical {
				delete(session.filmedScenes, plannedScene.SceneIndex)
			}
			filmedScene, filmErr = film.FilmScene(filmCtx, plannedScene.SceneIndex, prepared)
		}
		if filmErr != nil {
			return Filmed{}, filmErr
		}
		reachedPlace = endPlaceOf(show, plannedScene)
		if plannedScene.ScenePlay.To != nil {
			reachedPosition = *plannedScene.ScenePlay.To
		} else {
			reachedPosition = plannedScene.ScenePlay.End()
		}
		filmedScenes = append(filmedScenes, filmedScene)
		if canonical && !htmlOnly {
			session.filmedScenes[plannedScene.SceneIndex] = filmedScene
		}
		before = filmedScene
	}

	outputs := film.Outputs{Film: output}
	if htmlOnly {
		outputs = film.Outputs{Html: htmlOutput}
	}
	if assembleErr := film.AssembleFilmAndPlaybackTo(filmCtx, outputs, filmedScenes); assembleErr != nil {
		return Filmed{}, assembleErr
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
		Html:        htmlOutput,
		Duration:    totalDuration.Seconds(),
		Scenes:      sceneIndices,
		Diagnostics: diagnostics,
	}, nil
}

func prepareSceneForFilm(plannedScene film.PlannedScene, before film.FilmedScene, request FilmRequest, canonicalMovie script.Moviefilm, actualMovie script.Moviefilm, isLiveTake bool) (film.PlannedScene, bool) {
	prepared := plannedScene.After(before)
	prepared.ScenePlay.Strict = request.Strict
	canonical := isCanonicalFilmedScene(plannedScene.ScenePlay, request, canonicalMovie, actualMovie, isLiveTake)
	if !canonical {
		prepared.ScenePlay.NonCanonical = true
	}
	if isLiveTake {
		prepared.ScenePlay.LiveTake = true
	}
	return prepared, canonical
}

func isCanonicalFilmedScene(scenePlay film.ScenePlay, request FilmRequest, canonical script.Moviefilm, actual script.Moviefilm, isLiveTake bool) bool {
	if isLiveTake || request.Fps != 0 || request.Density != 0 {
		return false
	}
	if actual.FramesPerSecond != canonical.FramesPerSecond || actual.PixelDensity() != canonical.PixelDensity() {
		return false
	}
	if scenePlay.FromLive || scenePlay.From != (film.Position{}) || scenePlay.FromOffset != 0 || scenePlay.To != nil || scenePlay.ToOffset != nil {
		return false
	}
	return true
}

func (session *_Session) assemble(ctx context.Context, output string) (Assembled, error) {
	if err := ctx.Err(); err != nil {
		return Assembled{}, err
	}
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
	commandCtx, cancelCommand := session.commandContext(ctx, show.ctx)
	defer cancelCommand()
	if err := film.AssembleFilmedScenesTo(commandCtx, output, filmedScenes); err != nil {
		return Assembled{}, err
	}
	return Assembled{Path: output, Scenes: scenes}, nil
}

func (session *_Session) planRangeForContext(ctx context.Context, loaded script.Script, show *_Show, place _Place, chosen script.Range) (film.PlannedRange, error) {
	if chosen.From != nil && chosen.From.HasAnchor && chosen.From.Anchor == "here" {
		liveFrom := film.ResolvedPoint{
			SceneIndex: place.at.Scene,
			Position:   show.positionAt(place.at),
			Offset:     chosen.From.Offset,
			FromLive:   true,
		}
		return film.PlanLiveRange(loaded, show.plannedScenes, liveFrom, chosen)
	}
	return film.PlanRange(ctx, &chosen)
}

func (session *_Session) performStep(ctx context.Context, written string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	state, place := session.situation.snapshot()
	show, err := readyShow(state, place, "perform step")
	if err != nil {
		return err
	}
	step, err := show.loaded.ReadStep(ctx, written)
	if err != nil {
		return err
	}
	act := step.Act()
	if act == nil {
		return fault.Errorf("step %q has no live action", written)
	}
	_, place, show, _, err = session.settleLive(ctx, "perform step")
	if err != nil {
		return err
	}
	session.clock.pause()
	session.situation.enter(_Showing{_Place: place})
	commandCtx, cancelCommand := session.commandContext(ctx, show.ctx)
	defer cancelCommand()
	return session.stage.Act(ioc.WithOverride(commandCtx, ioc.As[film.PlayClock](film.WallClock{})), act)
}

func (session *_Session) close() error {
	session.situation.close()
	watching := session.stopWatchingStage()
	session.clearSetup()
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
