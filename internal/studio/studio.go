package studio

import (
	"context"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/stage"
)

const (
	playingStatus = "playing"
	pausedStatus  = "paused"
	endedStatus   = "ended"
	loadingStatus = "loading"
	brokenStatus  = "broken"
	showingStatus = "showing"
	filmingStatus = "filming"

	longestWaitForStillness = 10 * time.Second
)

type Opening struct {
	ScriptPath string
	Provide    func(ctx context.Context, loaded script.Script) context.Context
}

type Studio struct {
	session   *_Session
	situation *_Situation
	close     context.CancelFunc
}

func Open(ctx context.Context, opening Opening) (*Studio, error) {
	return openIn(ctx, opening, _Replaying{})
}

func OpenTake(ctx context.Context, opening Opening) (*Studio, error) {
	return openIn(ctx, opening, &_Taking{filmedScreens: map[int]film.FilmedScreen{}})
}

func openIn(ctx context.Context, opening Opening, manner _Manner) (*Studio, error) {
	ctx, close := context.WithCancel(ctx)
	opened, err := stage.OpenEmpty(ctx)
	if err != nil {
		close()
		return nil, err
	}
	situation := newSituation()
	studio := &Studio{
		session: &_Session{
			opening:   opening,
			root:      ctx,
			stage:     opened,
			clock:     newPausedClock(),
			situation: situation,
			sources:   _Sources{paths: []string{opening.ScriptPath}},
			manner:    manner,
		},
		situation: situation,
		close:     close,
	}
	studio.Settle(ctx)
	studio.reloadWhenSourcesChange(ctx)
	return studio, nil
}

func (studio *Studio) Close() error {
	studio.close()
	studio.session.turn.Lock()
	defer studio.session.turn.Unlock()
	return studio.session.close()
}

func take[Answer any](session *_Session, command func(*_Session) (Answer, error)) (Answer, error) {
	session.turn.Lock()
	defer session.turn.Unlock()
	if session.root.Err() != nil {
		var none Answer
		return none, fault.Errorf("the studio is closed")
	}
	session.settle()
	return command(session)
}

func act(session *_Session, command func(*_Session)) {
	take(session, func(session *_Session) (struct{}, error) {
		command(session)
		return struct{}{}, nil
	})
}

func (studio *Studio) Settle(ctx context.Context) {
	act(studio.session, func(session *_Session) { session.awaitStillness(ctx) })
}

func (studio *Studio) Reload() { act(studio.session, (*_Session).reload) }

func (studio *Studio) Play() error {
	_, err := take(studio.session, func(session *_Session) (struct{}, error) { return struct{}{}, session.play() })
	return err
}

func (studio *Studio) Pause() { act(studio.session, (*_Session).pause) }

func (studio *Studio) Goto(ctx context.Context, position Position) error {
	_, err := take(studio.session, func(session *_Session) (struct{}, error) {
		err := session.jump(position)
		session.awaitStillness(ctx)
		return struct{}{}, err
	})
	return err
}

func (studio *Studio) FilmScreen(ctx context.Context, screen int) (Filmed, error) {
	return take(studio.session, func(session *_Session) (Filmed, error) { return session.manner.filmScreen(session, screen) })
}

func (studio *Studio) Assemble(ctx context.Context) (Assembled, error) {
	return take(studio.session, func(session *_Session) (Assembled, error) { return session.manner.assemble(ctx, session) })
}

type Look struct {
	At    *Position
	After time.Duration
}

func (studio *Studio) Shot(ctx context.Context, look Look) ([]byte, error) {
	return take(studio.session, func(session *_Session) ([]byte, error) { return session.shoot(ctx, look) })
}

func (studio *Studio) ShowAlone(shown stage.Shown) error {
	_, err := take(studio.session, func(session *_Session) (struct{}, error) { return struct{}{}, session.showAlone(shown) })
	return err
}

func (studio *Studio) PerformAction(ctx context.Context, written string) error {
	_, err := take(studio.session, func(session *_Session) (struct{}, error) { return struct{}{}, session.performAction(ctx, written) })
	return err
}

type Question struct {
	Side       stage.Side
	Selector   string
	Expression string
}

func (studio *Studio) Inspect(ctx context.Context, question Question) (any, error) {
	return take(studio.session, func(session *_Session) (any, error) {
		session.awaitStillness(ctx)
		return session.stage.Inspect(question.Side, question.Selector)
	})
}

func (studio *Studio) Evaluate(ctx context.Context, question Question) (any, error) {
	return take(studio.session, func(session *_Session) (any, error) {
		session.awaitStillness(ctx)
		return session.stage.Evaluate(question.Side, question.Expression)
	})
}

func (studio *Studio) Console() []string {
	console, _ := take(studio.session, func(session *_Session) ([]string, error) { return session.stage.Console(), nil })
	return console
}

func (studio *Studio) State() State { return studio.situation.state() }

func (studio *Studio) Listen(ctx context.Context) <-chan Event { return studio.situation.listen(ctx) }

func (studio *Studio) Clip(key string) (sound.Clip, bool) {
	clip, isKept := studio.situation.place().show.clips[key]
	return clip, isKept
}
