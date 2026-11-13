package sound

import (
	"context"
	"time"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/wave"
)

type Silent struct{}

func (Silent) SynthesizeSound(ctx context.Context, sound script.Sound) (Clip, error) {
	return Clip{Audio: wave.Silence(time.Duration(sound.Duration)), Format: "wav"}, nil
}
