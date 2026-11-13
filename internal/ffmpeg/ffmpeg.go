package ffmpeg

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
)

type _Ffmpeg struct{}

func NewFilmAssembler() film.FilmAssembler { return _Ffmpeg{} }

func makeCommand(ctx context.Context, arguments ...string) (*exec.Cmd, *bytes.Buffer) {
	command := exec.CommandContext(ctx, "ffmpeg", append([]string{"-y", "-loglevel", "error"}, arguments...)...)
	complaints := &bytes.Buffer{}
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
