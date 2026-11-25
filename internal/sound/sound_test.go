package sound

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gleno/moviefilm/internal/script"
)

type _CountingSynthesizer struct {
	calls []string
}

func (counting *_CountingSynthesizer) SynthesizeSound(ctx context.Context, sound script.Sound) (Clip, error) {
	counting.calls = append(counting.calls, fmt.Sprintf("%s for %s, loop %v", sound.Description, time.Duration(sound.Duration), sound.Loop))
	return Clip{Audio: []byte("audio of " + sound.Description), Format: "mp3"}, nil
}

var knock = script.Sound{Description: "a short wooden knock", Duration: script.Duration(time.Second)}

func TestTheSilentSoundIsAWaveAsLongAsDeclared(test *testing.T) {
	clip, err := Silent{}.SynthesizeSound(test.Context(), knock)
	if err != nil {
		test.Fatal(err)
	}

	if clip.Format != "wav" || string(clip.Audio[0:4]) != "RIFF" || string(clip.Audio[8:12]) != "WAVE" {
		test.Fatalf("not a wave: format %q, header %q", clip.Format, clip.Audio[0:12])
	}
	sampleRate := binary.LittleEndian.Uint32(clip.Audio[24:28])
	samples := (len(clip.Audio) - 44) / 2
	if played := time.Duration(samples) * time.Second / time.Duration(sampleRate); played != time.Second {
		test.Errorf("the wave plays for %s", played)
	}
}

func TestACachedSoundIsMadeOnceForTheSameDeclaration(test *testing.T) {
	counting := &_CountingSynthesizer{}
	cached := Cached{Synthesizer: counting, Directory: test.TempDir()}

	first, err := cached.SynthesizeSound(test.Context(), knock)
	if err != nil {
		test.Fatal(err)
	}
	second, err := cached.SynthesizeSound(test.Context(), knock)
	if err != nil {
		test.Fatal(err)
	}

	if len(counting.calls) != 1 {
		test.Errorf("the sound was made %d times: %v", len(counting.calls), counting.calls)
	}
	if string(second.Audio) != string(first.Audio) || second.Format != "mp3" {
		test.Errorf("the second answer differs from the first: %+v", second)
	}
}

func TestACachedSoundIsMadeAgainWhenItsDeclarationChanges(test *testing.T) {
	counting := &_CountingSynthesizer{}
	cached := Cached{Synthesizer: counting, Directory: test.TempDir()}
	described, longer, looped := knock, knock, knock
	described.Description = "a soft wooden knock"
	longer.Duration = script.Duration(2 * time.Second)
	looped.Loop = true

	for _, sound := range []script.Sound{knock, described, longer, looped} {
		if _, err := cached.SynthesizeSound(test.Context(), sound); err != nil {
			test.Fatal(err)
		}
	}

	if len(counting.calls) != 4 {
		test.Errorf("the sound was made %d times: %v", len(counting.calls), counting.calls)
	}
}

func TestABudgetedSoundRefusesTheSoundThatWouldOverspend(test *testing.T) {
	counting := &_CountingSynthesizer{}
	budgeted := NewBudgeted(counting, 1500*time.Millisecond)

	if _, err := budgeted.SynthesizeSound(test.Context(), knock); err != nil {
		test.Fatalf("one second did not fit a budget of a second and a half: %v", err)
	}
	_, err := budgeted.SynthesizeSound(test.Context(), knock)

	if !errors.Is(err, OverBudget) {
		test.Errorf("expected OverBudget, got %v", err)
	}
	if len(counting.calls) != 1 {
		test.Errorf("the sound was made %d times: %v", len(counting.calls), counting.calls)
	}
}

func TestReadOnlySoundCacheUsesCachedHitWithoutWritingMiss(test *testing.T) {
	directory := test.TempDir()
	writer := Cached{Synthesizer: Silent{}, Directory: directory}
	if _, err := writer.SynthesizeSound(test.Context(), knock); err != nil {
		test.Fatal(err)
	}
	counting := &_CountingSynthesizer{}
	reader := Cached{Synthesizer: counting, Directory: directory, ReadOnly: true}
	if _, err := reader.SynthesizeSound(test.Context(), knock); err != nil {
		test.Fatal(err)
	}
	if len(counting.calls) != 0 {
		test.Fatalf("expected cache hit, got %d calls", len(counting.calls))
	}
	missed := knock
	missed.Description = "uncached knock"
	if _, err := reader.SynthesizeSound(test.Context(), missed); err != nil {
		test.Fatal(err)
	}
	if len(counting.calls) != 1 {
		test.Fatalf("expected 1 miss call, got %d", len(counting.calls))
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		test.Fatal(err)
	}
	if len(entries) != 2 {
		test.Fatalf("expected only 2 files (1 cached entry), got %d", len(entries))
	}
}

func TestSoundCacheRejectsEmptyFormatFile(test *testing.T) {
	directory := test.TempDir()
	key := makeCacheKey(knock)
	if err := os.WriteFile(filepath.Join(directory, key+".audio"), []byte("audio"), 0o644); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, key+".format"), nil, 0o644); err != nil {
		test.Fatal(err)
	}
	cached := Cached{Synthesizer: Silent{}, Directory: directory}
	if _, err := cached.SynthesizeSound(test.Context(), knock); err == nil {
		test.Fatalf("expected error for empty format file, got nil")
	}
}

type _ConcurrentSoundSynthesizer struct{}

func (_ConcurrentSoundSynthesizer) SynthesizeSound(_ context.Context, declared script.Sound) (Clip, error) {
	payload := strings.Repeat(declared.Description, 256)
	return Clip{Audio: []byte(payload), Format: "wav"}, nil
}

func TestSoundCacheHandlesConcurrentReadsAndWritesAtomically(test *testing.T) {
	directory := test.TempDir()
	cached := Cached{Synthesizer: _ConcurrentSoundSynthesizer{}, Directory: directory}
	expectedAudio := strings.Repeat(knock.Description, 256)
	var group sync.WaitGroup
	errs := make(chan error, 64)
	for range 16 {
		group.Add(1)
		go func() {
			defer group.Done()
			for range 4 {
				clip, err := cached.SynthesizeSound(test.Context(), knock)
				if err != nil {
					errs <- err
					return
				}
				if clip.Format != "wav" || string(clip.Audio) != expectedAudio {
					errs <- fmt.Errorf("corrupt clip: format=%q audioLen=%d", clip.Format, len(clip.Audio))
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
