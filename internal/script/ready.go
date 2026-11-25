package script

import (
	"context"
	"errors"
	"strings"

	"github.com/gleno/fault"
	"github.com/gleno/jaml"
)

func (script Script) ReadyText(ctx context.Context, ready *jaml.Expression) (string, bool, error) {
	answer, err := jaml.Resolve[any](withConfig(ctx, script.config), ready, "", "")
	if err != nil {
		return "", false, err
	}
	switch answer := answer.(type) {
	case string:
		return answer, true, nil
	case bool:
		return "", false, nil
	}
	return "", false, fault.Errorf("ready is neither a text nor a function that answers true or false")
}

func (script Script) IsReady(ctx context.Context, ready *jaml.Expression, observed ...any) (bool, error) {
	answer, err := jaml.Resolve[any](withConfig(ctx, script.config), ready, observed...)
	if err != nil {
		return false, err
	}
	switch answer := answer.(type) {
	case bool:
		return answer, nil
	case string:
		return isFoundIn(answer, observed), nil
	}
	return false, fault.Errorf("ready is neither a text nor a function that answers true or false")
}

func isFoundIn(text string, observed []any) bool {
	for _, observedText := range observed {
		if observedText, isText := observedText.(string); isText && strings.Contains(observedText, text) {
			return true
		}
	}
	return false
}

func (script Script) resolveWait(ctx context.Context, written *jaml.Expression) (Wait, error) {
	ctx = withConfig(ctx, script.config)
	wait, errAsWait := jaml.Resolve[Wait](ctx, written)
	if errAsWait == nil {
		return wait, nil
	}
	duration, errAsDuration := jaml.Resolve[Duration](ctx, written)
	if errors.Is(errAsDuration, errNotText) {
		return Wait{}, errAsWait
	}
	return Wait{Duration: duration}, errAsDuration
}

func (script Script) resolveOpen(ctx context.Context, written *jaml.Expression) (OpenStep, error) {
	ctx = withConfig(ctx, script.config)
	openStep, errAsObject := jaml.Resolve[OpenStep](ctx, written)
	if errAsObject == nil {
		return openStep, nil
	}
	address, errAsText := jaml.Resolve[string](ctx, written)
	if errAsText == nil {
		return OpenStep{Url: address}, nil
	}
	return OpenStep{}, errAsObject
}
