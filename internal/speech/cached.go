package speech

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
)

type Cached struct {
	VoiceSynthesizer VoiceSynthesizer
	Directory        string
	ReadOnly         bool
}

type _CachedSpoken struct {
	Format                     string  `json:"format"`
	CharacterStartsNanoseconds []int64 `json:"character_starts_nanoseconds"`
	LengthNanoseconds          int64   `json:"length_nanoseconds"`
}

func makeCachedSpoken(spoken Spoken) _CachedSpoken {
	cachedSpoken := _CachedSpoken{Format: spoken.Format, LengthNanoseconds: spoken.Length.Nanoseconds()}
	for _, characterStart := range spoken.CharacterStarts {
		cachedSpoken.CharacterStartsNanoseconds = append(cachedSpoken.CharacterStartsNanoseconds, characterStart.Nanoseconds())
	}
	return cachedSpoken
}

func (cachedSpoken _CachedSpoken) withAudio(audio []byte) Spoken {
	spoken := Spoken{Clip: sound.Clip{Audio: audio, Format: cachedSpoken.Format}, Length: time.Duration(cachedSpoken.LengthNanoseconds)}
	for _, characterStartNanoseconds := range cachedSpoken.CharacterStartsNanoseconds {
		spoken.CharacterStarts = append(spoken.CharacterStarts, time.Duration(characterStartNanoseconds))
	}
	return spoken
}

func (cached Cached) SynthesizeVoice(ctx context.Context, voice script.Voice, text string) (Spoken, error) {
	path := filepath.Join(cached.Directory, makeCacheKey(voice, text))
	spoken, err := readSpoken(path)
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return spoken, err
	}
	spoken, err = cached.VoiceSynthesizer.SynthesizeVoice(ctx, voice, text)
	if err != nil {
		return Spoken{}, err
	}
	if cached.ReadOnly {
		return spoken, nil
	}
	return spoken, writeSpoken(path, spoken)
}

func makeCacheKey(voice script.Voice, text string) string {
	sum := sha256.Sum256([]byte(voice.Provider + "\x00" + voice.Model + "\x00" + voice.Id + "\x00" + voice.Language + "\x00" + text))
	return hex.EncodeToString(sum[:])
}

func readSpoken(path string) (Spoken, error) {
	written, err := os.ReadFile(path + ".json")
	if err != nil {
		return Spoken{}, err
	}
	var cachedSpoken _CachedSpoken
	if err := json.Unmarshal(written, &cachedSpoken); err != nil {
		return Spoken{}, fault.Wrap(err, "voice cache: reading "+path+".json")
	}
	audio, err := os.ReadFile(path + ".audio")
	if err != nil {
		return Spoken{}, fault.Wrap(err, "voice cache: reading "+path+".audio")
	}
	return cachedSpoken.withAudio(audio), nil
}

func writeSpoken(path string, spoken Spoken) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fault.Wrap(err, "voice cache: making the directory")
	}
	if err := writeFileAtomically(path+".audio", spoken.Audio); err != nil {
		return fault.Wrap(err, "voice cache: writing")
	}
	written, err := json.Marshal(makeCachedSpoken(spoken))
	if err != nil {
		return fault.Wrap(err, "voice cache: writing")
	}
	return fault.Wrap(writeFileAtomically(path+".json", written), "voice cache: writing")
}

func writeFileAtomically(target string, data []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(target), ".tmp-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	success := false
	defer func() {
		if !success {
			os.Remove(temporaryPath)
		}
	}()
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Chmod(0o644); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, target); err != nil {
		return err
	}
	success = true
	return nil
}
