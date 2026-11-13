package elevenlabs

import (
	"context"
	"log"
	"time"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
)

type _SoundEffects struct{}

func NewSoundSynthesizer() sound.Synthesizer { return _SoundEffects{} }

type _SoundRequest struct {
	Text            string  `json:"text"`
	DurationSeconds float64 `json:"duration_seconds"`
	Loop            bool    `json:"loop"`
}

func (_SoundEffects) SynthesizeSound(ctx context.Context, declared script.Sound) (sound.Clip, error) {
	length := time.Duration(declared.Duration)
	posted, err := post(ctx, "/v1/sound-generation?output_format="+outputFormat, _SoundRequest{Text: declared.Description, DurationSeconds: length.Seconds(), Loop: declared.Loop})
	if err != nil {
		return sound.Clip{}, err
	}
	log.Printf("made %s of sound for %s characters: %s", length, posted.characterCost, declared.Description)
	return sound.Clip{Audio: posted.body, Format: "mp3"}, nil
}
