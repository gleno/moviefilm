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
	"strings"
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
	if strings.TrimSpace(string(format)) == "" {
		return Clip{}, fault.Errorf("sound cache: empty format in %s.format", path)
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
	if err := writeFileAtomically(path+".audio", clip.Audio); err != nil {
		return fault.Wrap(err, "sound cache: writing")
	}
	return fault.Wrap(writeFileAtomically(path+".format", []byte(clip.Format)), "sound cache: writing")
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
