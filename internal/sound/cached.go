package sound

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/script"
)

type Cached struct {
	Synthesizer Synthesizer
	Directory   string
	ReadOnly    bool
}

func (cached Cached) SynthesizeSound(ctx context.Context, sound script.Sound) (Clip, error) {
	path := filepath.Join(cached.Directory, makeCacheKey(sound))
	clip, err := readClip(path)
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return clip, err
	}
	clip, err = cached.Synthesizer.SynthesizeSound(ctx, sound)
	if err != nil {
		return Clip{}, err
	}
	if cached.ReadOnly {
		return clip, nil
	}
	return clip, writeClip(path, clip)
}

func makeCacheKey(sound script.Sound) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%v", sound.Description, time.Duration(sound.Duration), sound.Loop))
	return hex.EncodeToString(sum[:])
}

func readClip(path string) (Clip, error) {
	format, err := os.ReadFile(path + ".format")
	if err != nil {
		return Clip{}, err
	}
	audio, err := os.ReadFile(path + ".audio")
	if err != nil {
		return Clip{}, fault.Wrap(err, "sound cache: reading "+path+".audio")
	}
	return Clip{Audio: audio, Format: string(format)}, nil
}

func writeClip(path string, clip Clip) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fault.Wrap(err, "sound cache: making the directory")
	}
	if err := os.WriteFile(path+".audio", clip.Audio, 0o644); err != nil {
		return fault.Wrap(err, "sound cache: writing")
	}
	return fault.Wrap(os.WriteFile(path+".format", []byte(clip.Format), 0o644), "sound cache: writing")
}
