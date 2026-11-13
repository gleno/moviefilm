package script

import (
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
