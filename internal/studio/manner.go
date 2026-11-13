package studio

import (
	"context"
	"maps"
	"slices"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
)

type Filmed struct {
	Screen  int     `json:"screen"`
	Length  float64 `json:"length"`
	Picture string  `json:"picture"`
}

type Assembled struct {
	Film    string `json:"film"`
	Screens []int  `json:"screens"`
}

type _Manner interface {
	restage(session *_Session, show *_Show) ([]string, error)
	arrive(session *_Session, place _Place)
	replay(session *_Session, place _Place) error
	filmScreen(session *_Session, screen int) (Filmed, error)
	assemble(ctx context.Context, session *_Session) (Assembled, error)
}

var errOnlyATakeFilms = fault.Sentinel("only a take films: start it with `moviefilm take`")

type _Replaying struct{}

func (_Replaying) restage(session *_Session, show *_Show) ([]string, error) {
	sources, err := session.stage.Load(show.ctx)
	if err != nil {
		return nil, err
	}
	return sources, session.watchStage()
}

func (_Replaying) arrive(session *_Session, place _Place) { session.perform(place) }

func (_Replaying) replay(session *_Session, place _Place) error {
	session.perform(place)
	return nil
}

func (_Replaying) filmScreen(*_Session, int) (Filmed, error) { return Filmed{}, errOnlyATakeFilms }

func (_Replaying) assemble(context.Context, *_Session) (Assembled, error) {
	return Assembled{}, errOnlyATakeFilms
}

type _Taking struct {
	templateSources []string
	filmedScreens   map[int]film.FilmedScreen
}

func (taking *_Taking) restage(session *_Session, show *_Show) ([]string, error) {
	if taking.templateSources != nil {
		return taking.templateSources, nil
	}
	sources, err := session.stage.Load(show.ctx)
	if err != nil {
		return nil, err
	}
	taking.templateSources = sources
	return sources, session.watchStage()
}

func (taking *_Taking) arrive(session *_Session, place _Place) {
	session.situation.enter(_Showing{_Place: place})
}

func (taking *_Taking) replay(*_Session, _Place) error {
	return fault.Errorf("a take does not go back and replay: film the next screen with /film?screen=N")
}

func (taking *_Taking) filmScreen(session *_Session, screen int) (Filmed, error) {
	place := session.situation.place()
	if problem := session.situation.state().Problem; problem != "" {
		return Filmed{}, fault.Errorf("%s", problem)
	}
	if screen < 0 || screen >= len(place.show.plannedScreens) {
		return Filmed{}, fault.Errorf("the script has no screen %d; it has %d screens, counted from 0", screen, len(place.show.plannedScreens))
	}
	if err := session.stopWatchingStage(); err != nil {
		return Filmed{}, err
	}
	filming := _Place{show: place.show, at: Position{Screen: screen}}
	session.situation.enter(_Filming{_Place: filming})
	defer session.situation.enter(_Showing{_Place: filming})

	ctx := ioc.WithProvided(place.show.ctx, ioc.As[film.ScreenPlayer](session.stage))
	filmedScreen, err := film.FilmScreen(ctx, screen, place.show.plannedScreens[screen].After(taking.filmedScreens[screen-1]))
	if err := fault.Coalesce(err, session.watchStage()); err != nil {
		return Filmed{}, err
	}
	taking.filmedScreens[screen] = filmedScreen
	return Filmed{Screen: screen, Length: filmedScreen.PictureFile.FrameRate.Rounded(filmedScreen.Played.Length).Seconds(), Picture: filmedScreen.PictureFile.Path}, nil
}

func (taking *_Taking) assemble(ctx context.Context, session *_Session) (Assembled, error) {
	screens := slices.Sorted(maps.Keys(taking.filmedScreens))
	if len(screens) == 0 {
		return Assembled{}, fault.Errorf("no screen has been filmed yet")
	}
	var filmedScreens []film.FilmedScreen
	for _, screen := range screens {
		filmedScreens = append(filmedScreens, taking.filmedScreens[screen])
	}
	show := session.situation.place().show
	if err := film.AssembleFilmedScreens(show.ctx, filmedScreens); err != nil {
		return Assembled{}, err
	}
	return Assembled{Film: show.loaded.Moviefilm.Output, Screens: screens}, nil
}
