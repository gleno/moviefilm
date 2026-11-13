package speech

import (
	"context"
	"time"
	"unicode/utf8"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/wave"
)

const silentCharacterLength = 60 * time.Millisecond

type Silent struct{}

func (Silent) SynthesizeVoice(ctx context.Context, voice script.Voice, text string) (Spoken, error) {
	characters := utf8.RuneCountInString(text)
	characterStarts := make([]time.Duration, characters)
	for index := range characterStarts {
		characterStarts[index] = time.Duration(index) * silentCharacterLength
	}
	length := time.Duration(characters) * silentCharacterLength
	return Spoken{Clip: sound.Clip{Audio: wave.Silence(length), Format: "wav"}, CharacterStarts: characterStarts, Length: length}, nil
}
