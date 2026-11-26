package script

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/gleno/fault"
	"github.com/gleno/jaml"
)

type _ReadyForms struct {
	lock      sync.RWMutex
	functions map[*jaml.Expression]bool
}

func newReadyForms() *_ReadyForms {
	return &_ReadyForms{functions: map[*jaml.Expression]bool{}}
}

func (forms *_ReadyForms) markFunction(expression *jaml.Expression) {
	if forms == nil || expression == nil {
		return
	}
	forms.lock.Lock()
	forms.functions[expression] = true
	forms.lock.Unlock()
}

func (forms *_ReadyForms) isFunction(expression *jaml.Expression) bool {
	if forms == nil || expression == nil {
		return false
	}
	forms.lock.RLock()
	marked := forms.functions[expression]
	forms.lock.RUnlock()
	return marked
}

func extractJamlCode(written string) (string, bool) {
	trimmed := strings.TrimSpace(written)
	if !strings.HasPrefix(trimmed, "${") || strings.HasPrefix(trimmed, "${{") || !strings.HasSuffix(trimmed, "}") {
		return "", false
	}
	return trimmed[2 : len(trimmed)-1], true
}

func isFunctionLiteral(ctx context.Context, sandbox *jaml.Sandbox, code string) bool {
	if sandbox == nil {
		created, err := jaml.MakeTrustedSandbox(ctx)
		if err != nil {
			return false
		}
		sandbox = created
	}
	_, err := sandbox.MakeExpression(ctx, code, jaml.AsFunction())
	return err == nil
}

func isThrownFromFunction(ctx context.Context, err error) bool {
	var thrown *jaml.Thrown
	if !errors.As(err, &thrown) {
		return false
	}
	var failure *jaml.Failure
	if !errors.As(err, &failure) {
		return false
	}
	printed := failure.Error()
	prefix := failure.Path + ": "
	suffix := ": " + failure.Reason + ": " + jaml.EvaluationFailed.Error()
	if !strings.HasPrefix(printed, prefix) || !strings.HasSuffix(printed, suffix) {
		return false
	}
	label := printed[len(prefix) : len(printed)-len(suffix)]
	if code, isWrapped := extractJamlCode(label); isWrapped {
		label = code
	}
	return isFunctionLiteral(ctx, nil, label)
}

func (script Script) ReadyText(ctx context.Context, ready *jaml.Expression) (string, bool, error) {
	if ready == nil {
		return "", false, fault.Errorf("ready is missing")
	}
	if script.readyForms.isFunction(ready) {
		return "", false, nil
	}
	answer, err := jaml.Resolve[any](withConfig(ctx, script.config), ready, "", "http://localhost/")
	if err != nil {
		if isThrownFromFunction(ctx, err) {
			return "", false, nil
		}
		return "", false, err
	}
	switch answer := answer.(type) {
	case string:
		if answer == "" {
			return "", false, fault.Errorf("ready text is empty")
		}
		return answer, true, nil
	case bool:
		return "", false, nil
	}
	return "", false, fault.Errorf("ready is neither a text nor a function that answers true or false")
}

func (script Script) IsReady(ctx context.Context, ready *jaml.Expression, observed ...any) (bool, error) {
	if ready == nil {
		return false, fault.Errorf("ready is missing")
	}
	answer, err := jaml.Resolve[any](withConfig(ctx, script.config), ready, observed...)
	if err != nil {
		return false, err
	}
	switch answer := answer.(type) {
	case bool:
		return answer, nil
	case string:
		if answer == "" {
			return false, fault.Errorf("ready text is empty")
		}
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
