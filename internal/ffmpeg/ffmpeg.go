package ffmpeg

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
)

type _Ffmpeg struct{}

func NewFilmAssembler() film.FilmAssembler { return _Ffmpeg{} }

type _LockedBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (locked *_LockedBuffer) Write(data []byte) (int, error) {
	locked.mutex.Lock()
	defer locked.mutex.Unlock()
	return locked.buffer.Write(data)
}

func (locked *_LockedBuffer) String() string {
	locked.mutex.Lock()
	defer locked.mutex.Unlock()
	return locked.buffer.String()
}

func makeCommand(ctx context.Context, arguments ...string) (*exec.Cmd, *_LockedBuffer) {
	command := exec.CommandContext(ctx, "ffmpeg", append([]string{"-y", "-loglevel", "error"}, arguments...)...)
	complaints := &_LockedBuffer{}
	command.Stderr = complaints
	return command, complaints
}

func run(ctx context.Context, arguments ...string) error {
	command, complaints := makeCommand(ctx, arguments...)
	if err := command.Run(); err != nil {
		return fault.Wrapf(err, "ffmpeg: %s", complaints)
	}
	return nil
}

func makeDirectoryFor(path string) error {
	return fault.Wrap(os.MkdirAll(filepath.Dir(path), 0o755), "ffmpeg: making the directory")
}
