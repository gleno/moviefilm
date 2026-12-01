package playback

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"html"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/stage"
)

//go:embed page/player.html
var playerPage string

//go:embed page/player.ts
var playerSource string

const (
	titleMark  = "<!--TITLE-->"
	filmMark   = "/*FILM*/"
	mediaMark  = "<!--MEDIA-->"
	playerMark = "/*PLAYER*/"
)

type _Writer struct{}

func NewWriter() film.PlaybackWriter { return _Writer{} }

type _Film struct {
	Width  int      `json:"width"`
	Height int      `json:"height"`
	Fps    int      `json:"fps"`
	Length float64  `json:"length"`
	Scenes []_Scene `json:"scenes"`
	Clock  string   `json:"clock"`
	Bundle string   `json:"bundle"`
}

type _Scene struct {
	Id       string  `json:"id"`
	Starts   float64 `json:"starts"`
	Length   float64 `json:"length"`
	Tape     [][]any `json:"tape"`
	Cassette *int    `json:"cassette"`
}

func (_Writer) WritePlayback(ctx context.Context, playback film.Playback) error {
	scripts, err := stage.PlaybackScriptsOf(ctx, ioc.GetProvided[script.Script](ctx))
	if err != nil {
		return err
	}
	transformed := api.Transform(playerSource, api.TransformOptions{Loader: api.LoaderTS, Target: api.ES2022})
	if len(transformed.Errors) > 0 {
		return fault.Errorf("playback: the player does not compile: %s", transformed.Errors[0].Text)
	}
	written, cassettes := describe(playback, scripts)
	described, err := json.Marshal(written, jsontext.EscapeForHTML(true))
	if err != nil {
		return fault.Wrap(err, "playback: describing the film")
	}
	if err := os.MkdirAll(filepath.Dir(playback.Output), 0o755); err != nil {
		return fault.Wrap(err, "playback: making the directory")
	}
	temporary, err := os.CreateTemp(filepath.Dir(playback.Output), filepath.Base(playback.Output)+"-*.tmp")
	if err != nil {
		return fault.Wrap(err, "playback: opening the page")
	}
	defer os.Remove(temporary.Name())
	page := bufio.NewWriter(temporary)
	writeErr := writePage(page, _Parts{
		title:      html.EscapeString(playback.Title),
		film:       string(described),
		soundtrack: playback.Soundtrack,
		cassettes:  cassettes,
		player:     strings.ReplaceAll(string(transformed.Code), "</script", `<\/script`),
	})
	if err := fault.Coalesce(writeErr, page.Flush(), temporary.Close()); err != nil {
		return fault.Wrap(err, "playback: writing the page")
	}
	if err := os.Chmod(temporary.Name(), 0o644); err != nil {
		return fault.Wrap(err, "playback: opening the page to readers")
	}
	return fault.Wrap(os.Rename(temporary.Name(), playback.Output), "playback: placing the page")
}

func describe(playback film.Playback, scripts stage.PlaybackScripts) (_Film, []string) {
	written := _Film{
		Width:  playback.Size.Width,
		Height: playback.Size.Height,
		Fps:    int(playback.FrameRate),
		Length: milliseconds(playback.Length),
		Clock:  scripts.Clock,
		Bundle: scripts.Bundle,
	}
	var cassettes []string
	for _, scene := range playback.Scenes {
		described := _Scene{Id: scene.Id, Starts: milliseconds(scene.Starts), Length: milliseconds(scene.Length), Tape: [][]any{}}
		for _, taped := range scene.Tape {
			arguments := taped.Arguments
			if arguments == nil {
				arguments = []any{}
			}
			described.Tape = append(described.Tape, []any{milliseconds(taped.At), taped.Call, arguments})
		}
		if scene.Cassette != nil {
			number := len(cassettes)
			described.Cassette = &number
			cassettes = append(cassettes, scene.Cassette.Path)
		}
		written.Scenes = append(written.Scenes, described)
	}
	return written, cassettes
}

func milliseconds(length time.Duration) float64 {
	return float64(length) / float64(time.Millisecond)
}

type _Parts struct {
	title      string
	film       string
	soundtrack string
	cassettes  []string
	player     string
}

func writePage(page io.Writer, parts _Parts) error {
	rest := playerPage
	for _, section := range []struct {
		mark  string
		write func() error
	}{
		{titleMark, func() error { return writeText(page, parts.title) }},
		{filmMark, func() error { return writeText(page, parts.film) }},
		{mediaMark, func() error { return writeMedia(page, parts) }},
		{playerMark, func() error { return writeText(page, parts.player) }},
	} {
		before, after, found := strings.Cut(rest, section.mark)
		if !found {
			return fault.Errorf("the player page has no %s", section.mark)
		}
		if err := fault.Coalesce(writeText(page, before), section.write()); err != nil {
			return err
		}
		rest = after
	}
	return writeText(page, rest)
}

func writeText(page io.Writer, text string) error {
	_, err := io.WriteString(page, text)
	return err
}

func writeMedia(page io.Writer, parts _Parts) error {
	if err := writeBaked(page, `<script id="soundtrack" type="text/plain">`, parts.soundtrack); err != nil {
		return err
	}
	for _, cassette := range parts.cassettes {
		if err := writeBaked(page, `<script class="cassette" type="text/plain">`, cassette); err != nil {
			return err
		}
	}
	return nil
}

func writeBaked(page io.Writer, opening string, path string) error {
	source, err := os.Open(path)
	if err != nil {
		return err
	}
	defer source.Close()
	if err := writeText(page, opening); err != nil {
		return err
	}
	encoder := base64.NewEncoder(base64.StdEncoding, page)
	if _, err := io.Copy(encoder, source); err != nil {
		return err
	}
	return fault.Coalesce(encoder.Close(), writeText(page, "</script>\n"))
}
