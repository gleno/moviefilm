package speech

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
)

type _CountingSynthesizer struct {
	calls []string
}

func (counting *_CountingSynthesizer) SynthesizeVoice(ctx context.Context, voice script.Voice, text string) (Spoken, error) {
	counting.calls = append(counting.calls, voice.Id+": "+text)
	return Spoken{Clip: sound.Clip{Audio: []byte("audio of " + text), Format: "mp3"}, CharacterStarts: []time.Duration{0, 10}, Length: 20}, nil
}

var mascot = script.Voice{Provider: "elevenlabs", Model: "eleven_v4", Id: "abc"}

func TestTheSilentVoiceTakesAsLongAsItsTextIsLong(test *testing.T) {
	short, err := Silent{}.SynthesizeVoice(test.Context(), mascot, "Tere.")
	if err != nil {
		test.Fatal(err)
	}
	long, _ := Silent{}.SynthesizeVoice(test.Context(), mascot, "Tere. Tere.")

	if len(short.CharacterStarts) != 5 || short.CharacterStarts[0] != 0 || short.CharacterStarts[4] >= short.Length {
		test.Errorf("the short text has starts %v and length %s", short.CharacterStarts, short.Length)
	}
	if long.Length <= short.Length {
		test.Errorf("the longer text lasts %s, the shorter %s", long.Length, short.Length)
	}
}

func TestTheSilentVoiceHandsBackAWaveOfItsLength(test *testing.T) {
	spoken, err := Silent{}.SynthesizeVoice(test.Context(), mascot, "Mõõdame.")
	if err != nil {
		test.Fatal(err)
	}

	if spoken.Format != "wav" || string(spoken.Audio[0:4]) != "RIFF" || string(spoken.Audio[8:12]) != "WAVE" {
		test.Fatalf("not a wave: format %q, header %q", spoken.Format, spoken.Audio[0:12])
	}
	sampleRate := binary.LittleEndian.Uint32(spoken.Audio[24:28])
	samples := (len(spoken.Audio) - 44) / 2
	if played := time.Duration(samples) * time.Second / time.Duration(sampleRate); played != spoken.Length {
		test.Errorf("the wave plays for %s, the voice says it lasts %s", played, spoken.Length)
	}
}

func TestACachedVoiceIsAskedOnceForTheSameTextAndVoice(test *testing.T) {
	counting := &_CountingSynthesizer{}
	cached := Cached{VoiceSynthesizer: counting, Directory: test.TempDir()}

	first, err := cached.SynthesizeVoice(test.Context(), mascot, "Tere.")
	if err != nil {
		test.Fatal(err)
	}
	second, err := cached.SynthesizeVoice(test.Context(), mascot, "Tere.")
	if err != nil {
		test.Fatal(err)
	}

	if len(counting.calls) != 1 {
		test.Errorf("the voice was asked %d times: %v", len(counting.calls), counting.calls)
	}
	if string(second.Audio) != string(first.Audio) || second.Format != "mp3" || second.Length != 20 || len(second.CharacterStarts) != 2 || second.CharacterStarts[1] != 10 {
		test.Errorf("the second answer differs from the first: %+v", second)
	}
}

func TestACachedVoiceIsAskedAgainForAnotherTextOrVoice(test *testing.T) {
	counting := &_CountingSynthesizer{}
	cached := Cached{VoiceSynthesizer: counting, Directory: test.TempDir()}
	otherVoice := mascot
	otherVoice.Id = "def"

	cached.SynthesizeVoice(test.Context(), mascot, "Tere.")
	cached.SynthesizeVoice(test.Context(), mascot, "Tere jälle.")
	cached.SynthesizeVoice(test.Context(), otherVoice, "Tere.")

	if len(counting.calls) != 3 {
		test.Errorf("the voice was asked %d times: %v", len(counting.calls), counting.calls)
	}
}

func TestABudgetedVoiceRefusesTheTextThatWouldOverspend(test *testing.T) {
	counting := &_CountingSynthesizer{}
	budgeted := NewBudgeted(counting, 12)

	if _, err := budgeted.SynthesizeVoice(test.Context(), mascot, "Mõõdame."); err != nil {
		test.Fatalf("eight characters did not fit a budget of twelve: %v", err)
	}
	_, err := budgeted.SynthesizeVoice(test.Context(), mascot, "Tere.")

	if !errors.Is(err, OverBudget) {
		test.Errorf("expected OverBudget, got %v", err)
	}
	if len(counting.calls) != 1 {
		test.Errorf("the voice was asked %d times: %v", len(counting.calls), counting.calls)
	}
}

func TestAVoiceGoesToItsProvider(test *testing.T) {
	elevenlabs, other := &_CountingSynthesizer{}, &_CountingSynthesizer{}
	byProvider := ByProvider{"elevenlabs": elevenlabs, "other": other}

	if _, err := byProvider.SynthesizeVoice(test.Context(), mascot, "Tere."); err != nil {
		test.Fatal(err)
	}
	unknown := mascot
	unknown.Provider = "nobody"
	_, err := byProvider.SynthesizeVoice(test.Context(), unknown, "Tere.")

	if len(elevenlabs.calls) != 1 || len(other.calls) != 0 {
		test.Errorf("elevenlabs was asked %d times, the other %d", len(elevenlabs.calls), len(other.calls))
	}
	if !errors.Is(err, UnknownProvider) {
		test.Errorf("expected UnknownProvider, got %v", err)
	}
}

type _ConcurrentVoiceSynthesizer struct{}

func (_ConcurrentVoiceSynthesizer) SynthesizeVoice(_ context.Context, _ script.Voice, text string) (Spoken, error) {
	payload := strings.Repeat(text, 256)
	return Spoken{
		Clip:            sound.Clip{Audio: []byte(payload), Format: "mp3"},
		CharacterStarts: []time.Duration{0, 10 * time.Millisecond},
		Length:          20 * time.Millisecond,
	}, nil
}

func TestVoiceCacheHandlesConcurrentReadsAndWritesAtomically(test *testing.T) {
	directory := test.TempDir()
	cached := Cached{VoiceSynthesizer: _ConcurrentVoiceSynthesizer{}, Directory: directory}
	expectedAudio := strings.Repeat("Tere.", 256)
	var group sync.WaitGroup
	errs := make(chan error, 64)
	for range 16 {
		group.Add(1)
		go func() {
			defer group.Done()
			for range 4 {
				spoken, err := cached.SynthesizeVoice(test.Context(), mascot, "Tere.")
				if err != nil {
					errs <- err
					return
				}
				if spoken.Format != "mp3" || string(spoken.Audio) != expectedAudio || spoken.Length != 20*time.Millisecond {
					errs <- fmt.Errorf("corrupt spoken: format=%q audioLen=%d length=%s", spoken.Format, len(spoken.Audio), spoken.Length)
					return
				}
			}
		}()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		test.Fatal(err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		test.Fatal(err)
	}
	if len(entries) != 2 {
		test.Fatalf("expected 2 cache files without leftover temp files, got %d", len(entries))
	}
}
