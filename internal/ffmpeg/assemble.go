package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
)

func (_Ffmpeg) AssembleFilm(ctx context.Context, assembly film.Assembly) error {
	if len(assembly.Chunks) == 0 {
		return fault.Errorf("ffmpeg: assembling film: no chunks")
	}
	workshop, err := os.MkdirTemp("", "moviefilm-")
	if err != nil {
		return fault.Wrap(err, "ffmpeg: making a workshop")
	}
	defer os.RemoveAll(workshop)

	soundtrack := &_Soundtrack{workshop: workshop, length: lengthOf(assembly.Chunks)}
	layers, err := soundtrack.layersOf(ctx, assembly.Chunks)
	if err != nil {
		return err
	}
	if assembly.Output == "" && assembly.Soundtrack == "" {
		return fault.Errorf("ffmpeg: assembling film: no output or soundtrack path")
	}
	mixed := filepath.Join(workshop, "soundtrack.wav")
	if err := soundtrack.mix(ctx, layers, mixed); err != nil {
		return err
	}
	if assembly.Output == "" {
		return encodeSoundtrack(ctx, mixed, assembly.Soundtrack)
	}
	if err := joinPictures(ctx, assembly, _JoinPaths{workshop: workshop, soundtrack: mixed}); err != nil {
		return err
	}
	return copySoundtrack(ctx, assembly)
}

func encodeSoundtrack(ctx context.Context, mixed string, destination string) error {
	if err := makeDirectoryFor(destination); err != nil {
		return err
	}
	return run(ctx, "-i", mixed, "-vn", "-c:a", "aac", "-b:a", "160k", "-ar", "44100", "-ac", "2",
		"-map_metadata", "-1", "-fflags", "+bitexact", "-flags:a", "+bitexact", "-movflags", "+faststart", destination)
}

func copySoundtrack(ctx context.Context, assembly film.Assembly) error {
	if assembly.Soundtrack == "" {
		return nil
	}
	if err := makeDirectoryFor(assembly.Soundtrack); err != nil {
		return err
	}
	return run(ctx, "-i", assembly.Output, "-vn", "-c:a", "copy", "-map_metadata", "-1", "-fflags", "+bitexact", "-movflags", "+faststart", assembly.Soundtrack)
}

func lengthOf(chunks []film.Chunk) time.Duration {
	var length time.Duration
	for _, chunk := range chunks {
		length += chunk.Length
	}
	return length
}

type _JoinPaths struct {
	workshop   string
	soundtrack string
}

func joinPictures(ctx context.Context, assembly film.Assembly, joinPaths _JoinPaths) error {
	if err := makeDirectoryFor(assembly.Output); err != nil {
		return err
	}
	var list strings.Builder
	for _, chunk := range assembly.Chunks {
		if strings.ContainsAny(chunk.PictureFile.Path, "\n\r") {
			return fault.Errorf("ffmpeg: chunk picture path contains newline: %q", chunk.PictureFile.Path)
		}
		escaped := strings.ReplaceAll(chunk.PictureFile.Path, "'", `'\''`)
		fmt.Fprintf(&list, "file '%s'\n", escaped)
	}
	listed := filepath.Join(joinPaths.workshop, "pictures.txt")
	if err := os.WriteFile(listed, []byte(list.String()), 0o644); err != nil {
		return fault.Wrap(err, "ffmpeg: listing the pictures")
	}
	return run(ctx, "-f", "concat", "-safe", "0", "-i", listed, "-i", joinPaths.soundtrack,
		"-map", "0:v", "-map", "1:a", "-c:v", "copy", "-c:a", "aac", "-b:a", "160k", "-ar", "44100", "-ac", "2",
		"-map_metadata", "-1", "-fflags", "+bitexact", "-flags:a", "+bitexact", "-movflags", "+faststart", assembly.Output)
}
