package script

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Duration time.Duration

var errNotText = errors.New("is not a text")

func (duration *Duration) UnmarshalJSON(written []byte) error {
	var text string
	if err := json.Unmarshal(written, &text); err != nil {
		return errNotText
	}
	parsed, err := time.ParseDuration(text)
	if err != nil || parsed < 0 {
		return fmt.Errorf("%q is not a duration such as 500ms or 2s", text)
	}
	*duration = Duration(parsed)
	return nil
}

type ArgumentType struct {
	Kind     ArgumentKind
	Optional bool
}

type ArgumentKind string

const (
	String  ArgumentKind = "string"
	Number  ArgumentKind = "number"
	Boolean ArgumentKind = "boolean"
)

func (argumentType *ArgumentType) UnmarshalJSON(written []byte) error {
	var text string
	if err := json.Unmarshal(written, &text); err != nil {
		return errNotText
	}
	kind, optional := strings.CutSuffix(text, "?")
	switch ArgumentKind(kind) {
	case String, Number, Boolean:
		*argumentType = ArgumentType{Kind: ArgumentKind(kind), Optional: optional}
		return nil
	}
	return fmt.Errorf("%q is not string, number or boolean", text)
}

func (argumentType ArgumentType) accepts(value any) bool {
	switch argumentType.Kind {
	case String:
		_, isString := value.(string)
		return isString
	case Number:
		_, isNumber := value.(float64)
		return isNumber
	case Boolean:
		_, isBoolean := value.(bool)
		return isBoolean
	}
	return false
}

func (setting *AudioSetting) UnmarshalJSON(written []byte) error {
	trimmed := bytes.TrimSpace(written)
	if bytes.Equal(trimmed, []byte("false")) {
		*setting = AudioSetting{Muted: true}
		return nil
	}
	if bytes.Equal(trimmed, []byte("true")) {
		return fmt.Errorf("audio track must be a track object or false")
	}
	var track AudioTrack
	if err := json.Unmarshal(trimmed, &track); err != nil {
		return err
	}
	*setting = AudioSetting{Track: &track}
	return nil
}

func (say *SayStep) UnmarshalJSON(written []byte) error {
	trimmed := bytes.TrimSpace(written)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		*say = SayStep{Text: text}
		return nil
	}
	type _SayObject SayStep
	var parsed _SayObject
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return err
	}
	*say = SayStep(parsed)
	return nil
}

func (play *PlayCue) UnmarshalJSON(written []byte) error {
	trimmed := bytes.TrimSpace(written)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		cue, err := ReadSoundCue(text)
		if err != nil {
			return err
		}
		volume := cue.Volume
		*play = PlayCue{Sound: cue.Sound, Volume: &volume, Wait: cue.Waits}
		return nil
	}
	type _PlayObject PlayCue
	var parsed _PlayObject
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return err
	}
	*play = PlayCue(parsed)
	return nil
}

func (typing *TypeStep) UnmarshalJSON(written []byte) error {
	trimmed := bytes.TrimSpace(written)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		*typing = TypeStep{Text: text}
		return nil
	}
	type _TypeObject TypeStep
	var parsed _TypeObject
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return err
	}
	*typing = TypeStep(parsed)
	return nil
}
