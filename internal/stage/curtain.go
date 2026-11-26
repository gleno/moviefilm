package stage

import (
	"encoding/base64"
	"time"

	"github.com/gleno/moviefilm/internal/script"
)

func (stage *Stage) drawCurtain(picture []byte, transition *script.Transition) error {
	if len(picture) == 0 || transition == nil || transition.Kind == script.TransitionCut {
		return nil
	}
	_, err := stage.call("drawCurtain", "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(picture), transitionPayload(*transition))
	return err
}

func (stage *Stage) mountCurtain(transition *script.Transition) error {
	if transition == nil || transition.Kind == script.TransitionCut || transition.Template == "" {
		return nil
	}
	_, err := stage.call("mountCurtain")
	return err
}

func (stage *Stage) liftCurtain(transition *script.Transition) error {
	if transition == nil || transition.Kind == script.TransitionCut {
		return nil
	}
	_, err := stage.call("liftCurtain", transitionPayload(*transition))
	return err
}

func (stage *Stage) dropCurtain() error {
	_, err := stage.call("dropCurtain")
	return err
}

func transitionPayload(transition script.Transition) map[string]any {
	payload := map[string]any{
		"kind":      string(transition.Kind),
		"template":  transition.Template,
		"duration":  time.Duration(transition.Duration).Milliseconds(),
		"direction": string(transition.EffectiveDirection()),
		"easing":    transition.Easing,
	}
	if len(transition.Arguments) > 0 {
		payload["args"] = transition.Arguments
	}
	return payload
}
