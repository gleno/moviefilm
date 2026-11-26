package studio

import (
	"context"
	"sync"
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
	OutputPath string
	Voices     string
	Provide    func(ctx context.Context, loaded script.Script) context.Context
}

type Studio struct {
	session     *_Session
	situation   *_Situation
	close       context.CancelFunc
	watcherWait sync.WaitGroup
}

func Open(ctx context.Context, opening Opening) (*Studio, error) {
	ctx, close := context.WithCancel(ctx)
	opened, err := stage.OpenEmpty(ctx)
	if err != nil {
		close()
		return nil, err
	}
	showRoot, cancelShows := context.WithCancelCause(ctx)
	situation := newSituation()
	studio := &Studio{
		session: &_Session{
			opening:      opening,
			root:         ctx,
			showRoot:     showRoot,
			cancelShows:  cancelShows,
			stage:        opened,
			clock:        newPausedClock(),
			situation:    situation,
			sources:      _Sources{paths: []string{opening.ScriptPath}},
			filmedScenes: map[int]film.FilmedScene{},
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
	err := studio.session.close()
	studio.session.turn.Unlock()
	studio.watcherWait.Wait()
	return err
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
	act(studio.session, func(session *_Session) { _ = session.awaitStillness(ctx) })
}

func (studio *Studio) Reload() { act(studio.session, (*_Session).reload) }

func (studio *Studio) Play() error {
	_, err := take(studio.session, func(session *_Session) (struct{}, error) { return struct{}{}, session.play() })
	return err
}

func (studio *Studio) Pause() { act(studio.session, (*_Session).pause) }

func (studio *Studio) Goto(ctx context.Context, address string, play bool) error {
	_, err := take(studio.session, func(session *_Session) (struct{}, error) {
		return struct{}{}, session.gotoAddress(ctx, address, play)
	})
	return err
}

func (studio *Studio) Shot(ctx context.Context, request ShotRequest) (ShotResult, error) {
	return take(studio.session, func(session *_Session) (ShotResult, error) { return session.shoot(ctx, request) })
}

func (studio *Studio) Film(ctx context.Context, request FilmRequest) (Filmed, error) {
	return take(studio.session, func(session *_Session) (Filmed, error) { return session.filmRange(ctx, request) })
}

func (studio *Studio) Assemble(ctx context.Context, output string) (Assembled, error) {
	return take(studio.session, func(session *_Session) (Assembled, error) { return session.assemble(ctx, output) })
}

func (studio *Studio) PerformStep(ctx context.Context, written string) error {
	_, err := take(studio.session, func(session *_Session) (struct{}, error) { return struct{}{}, session.performStep(ctx, written) })
	return err
}

type Question struct {
	Side       stage.Side
	Selector   string
	Expression string
}

func (studio *Studio) Inspect(ctx context.Context, question Question) (any, error) {
	return take(studio.session, func(session *_Session) (any, error) {
		var answer any
		err := session.withStillStage(ctx, func() error {
			if question.Expression != "" {
				result, evalErr := session.stage.Evaluate(question.Side, question.Expression)
				if evalErr != nil {
					return evalErr
				}
				answer = map[string]any{"result": result}
				return nil
			}
			var inspectErr error
			answer, inspectErr = session.stage.Inspect(question.Side, question.Selector)
			return inspectErr
		})
		return answer, err
	})
}

func (studio *Studio) Audit(ctx context.Context) (stage.AuditReport, error) {
	return take(studio.session, func(session *_Session) (stage.AuditReport, error) {
		var report stage.AuditReport
		err := session.withStillStage(ctx, func() error {
			var auditErr error
			report, auditErr = session.stage.Audit()
			return auditErr
		})
		return report, err
	})
}

func (studio *Studio) PeekAudit(ctx context.Context) (stage.AuditReport, error) {
	return take(studio.session, func(session *_Session) (stage.AuditReport, error) {
		return session.peekAudit(ctx)
	})
}

func (studio *Studio) voices() string {
	if studio.session == nil {
		return ""
	}
	return studio.session.opening.Voices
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
