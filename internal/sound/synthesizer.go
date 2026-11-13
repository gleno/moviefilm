package sound

import (
	"context"

	"github.com/gleno/moviefilm/internal/script"
)

type Clip struct {
	Audio  []byte
	Format string
}

type Synthesizer interface {
	SynthesizeSound(ctx context.Context, sound script.Sound) (Clip, error)
}
