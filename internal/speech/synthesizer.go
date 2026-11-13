package speech

import (
	"context"
	"fmt"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
)

type Spoken struct {
	sound.Clip
	CharacterStarts []time.Duration
	Length          time.Duration
}

func (spoken Spoken) TimeAt(joinedSay JoinedSay, offset int) time.Duration {
	if at := joinedSay.Offset + offset; at < len(spoken.CharacterStarts) {
		return spoken.CharacterStarts[at]
	}
	return spoken.Length
}

type VoiceSynthesizer interface {
	SynthesizeVoice(ctx context.Context, voice script.Voice, text string) (Spoken, error)
}

var UnknownProvider = fault.Sentinel("unknown voice provider")

type ByProvider map[string]VoiceSynthesizer

func (byProvider ByProvider) SynthesizeVoice(ctx context.Context, voice script.Voice, text string) (Spoken, error) {
	voiceSynthesizer, isKnown := byProvider[voice.Provider]
	if !isKnown {
		return Spoken{}, fault.From(UnknownProvider, fmt.Sprintf("%q", voice.Provider))
	}
	return voiceSynthesizer.SynthesizeVoice(ctx, voice, text)
}
