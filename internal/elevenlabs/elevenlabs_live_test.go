//go:build live

package elevenlabs

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/keychain"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/secret"
)

var estonianVoice = script.Voice{Provider: "elevenlabs", Model: "eleven_v4", Id: "ymDCYd8puC7gYjxIamPt", Language: "et"}

type _FixedSecret string

func (fixedSecret _FixedSecret) ReadSecret(ctx context.Context, name string) (string, error) {
	return string(fixedSecret), nil
}

func TestElevenLabsSpeaksATextAndTimesEveryCharacter(test *testing.T) {
	ctx := ioc.WithProvided(test.Context(), ioc.As[secret.Source](keychain.New()))
	text := "[calm] Tere, mõõdame mõju."

	spoken, err := NewVoiceSynthesizer().SynthesizeVoice(ctx, estonianVoice, text)

	if err != nil {
		test.Fatal(err)
	}
	if spoken.Format != "mp3" || len(spoken.Audio) < 1000 {
		test.Errorf("the audio is %d bytes of %q", len(spoken.Audio), spoken.Format)
	}
	if len(spoken.CharacterStarts) != utf8.RuneCountInString(text) {
		test.Fatalf("%d characters were timed, the text has %d", len(spoken.CharacterStarts), utf8.RuneCountInString(text))
	}
	for index := 1; index < len(spoken.CharacterStarts); index++ {
		if spoken.CharacterStarts[index] < spoken.CharacterStarts[index-1] {
			test.Fatalf("character %d starts before the one ahead of it: %v", index, spoken.CharacterStarts)
		}
	}
	if last := spoken.CharacterStarts[len(spoken.CharacterStarts)-1]; spoken.Length <= last {
		test.Errorf("the speech lasts %s but its last character starts at %s", spoken.Length, last)
	}
}

func TestElevenLabsRefusesAWrongKeyWithoutEchoingIt(test *testing.T) {
	ctx := ioc.WithProvided(test.Context(), ioc.As[secret.Source](_FixedSecret("moviefilm-wrong-key")))

	_, err := NewVoiceSynthesizer().SynthesizeVoice(ctx, estonianVoice, "Tere.")

	if err == nil || !strings.Contains(err.Error(), "401") {
		test.Fatalf("expected a 401, got %v", err)
	}
	if strings.Contains(err.Error(), "moviefilm-wrong-key") {
		test.Errorf("the error echoes the key: %v", err)
	}
}
