package studio

import (
	"context"
	"log"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/setup"
	"github.com/gleno/moviefilm/internal/stage"
)

type _Session struct {
	turn         sync.Mutex
	opening      Opening
	root         context.Context
	stage        *stage.Stage
	clock        *_Clock
	situation    *_Situation
	sources      _Sources
	manner       _Manner
	stopSetup    func()
	stopWatching func() error
}

func (session *_Session) settle() {
	if session.sources.isStale() {
		session.reload()
	}
}

func (session *_Session) reload() {
	sources := _Sources{paths: session.sources.paths, fingerprint: fingerprintOf(session.sources.paths)}
	show, err := session.rehearse(&sources)
	session.sources = sources
	place := session.situation.place()
	if err != nil {
		session.situation.enter(_Broken{_Place: place, problem: err.Error()})
		return
	}
	session.manner.arrive(session, _Place{show: show, at: show.clamp(place.at)})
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
	show.ctx = ioc.WithProvided(session.opening.Provide(session.root, loaded), ioc.As[film.PlayClock](session.clock))

	session.announce("making the voices and the sounds")
	plannedScreens, err := film.Plan(show.ctx)
	if err != nil {
		return nil, err
	}
	show.rehearse(plannedScreens)

	if err := session.setUpOnce(show.ctx); err != nil {
		return nil, err
	}
	session.announce("building the templates")
	loadedSources, err := session.manner.restage(session, show)
	if err != nil {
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
		act(session, func(session *_Session) {
			session.situation.enter(_Broken{_Place: session.situation.place(), problem: context.Cause(served).Error()})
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

func (session *_Session) perform(place _Place) {
	ctx, cancel := context.WithCancel(place.show.ctx)
	run := &_Run{situation: session.situation, stage: session.stage, clock: session.clock, show: place.show, at: place.at, cancel: cancel, done: make(chan struct{})}
	session.situation.enter(run)
	go run.perform(ctx)
}

func (session *_Session) play() error {
	if status := session.situation.state().Status; status == endedStatus || status == brokenStatus || status == showingStatus {
		if err := session.manner.replay(session, _Place{show: session.situation.place().show}); err != nil {
			return err
		}
	}
	session.clock.resume()
	session.situation.publish()
	return nil
}

func (session *_Session) pause() {
	session.clock.pause()
	session.situation.publish()
}

func (session *_Session) jump(position Position) error {
	show := session.situation.place().show
	return session.manner.replay(session, _Place{show: show, at: show.clamp(position)})
}

func (session *_Session) awaitStillness(ctx context.Context) {
	session.situation.now().awaitStillness(ctx)
}

func (session *_Session) shoot(ctx context.Context, look Look) ([]byte, error) {
	if look.At != nil {
		session.clock.pause()
		if err := session.jump(*look.At); err != nil {
			return nil, err
		}
	}
	session.awaitStillness(ctx)
	if look.After > 0 {
		session.playFor(ctx, look.After)
		session.awaitStillness(ctx)
	}
	if problem := session.situation.state().Problem; problem != "" {
		return nil, fault.Errorf("%s", problem)
	}
	return session.stage.Shot()
}

func (session *_Session) performAction(ctx context.Context, written string) error {
	session.awaitStillness(ctx)
	place := session.situation.place()
	if problem := session.situation.state().Problem; problem != "" {
		return fault.Errorf("%s", problem)
	}
	act, err := place.show.loaded.ReadAct(ctx, written)
	if err != nil {
		return err
	}
	return session.stage.Act(ioc.WithOverride(place.show.ctx, ioc.As[film.PlayClock](film.WallClock{})), act)
}

func (session *_Session) playFor(ctx context.Context, length time.Duration) {
	session.clock.resume()
	timer := time.NewTimer(length)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	session.clock.pause()
}

func (session *_Session) showAlone(shown stage.Shown) error {
	if problem := session.situation.state().Problem; problem != "" {
		return fault.Errorf("%s", problem)
	}
	place := session.situation.place()
	template, isDeclared := place.show.loaded.Templates[shown.Template]
	if !isDeclared {
		return fault.Errorf("no template named %q; the script declares %v", shown.Template, slices.Sorted(maps.Keys(place.show.loaded.Templates)))
	}
	if shown.TemplateChange.State == "" && len(template.States) > 0 {
		shown.TemplateChange.State = template.States[0]
	}
	session.situation.enter(_Showing{_Place: place})
	return session.stage.ShowAlone(shown)
}

func (session *_Session) close() error {
	session.situation.now().leave()
	watching := session.stopWatchingStage()
	if session.stopSetup != nil {
		session.stopSetup()
	}
	return fault.Coalesce(watching, session.stage.Close())
}
