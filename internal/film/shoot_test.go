package film

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/speech"
)

type _StubAssembler struct {
	assembled Assembly
}

func (assembler *_StubAssembler) OpenPicture(context.Context, PictureFile) (Picture, error) {
	return _StubPicture{}, nil
}

func (assembler *_StubAssembler) AssembleFilm(_ context.Context, assembly Assembly) error {
	assembler.assembled = assembly
	return nil
}

type _StubPicture struct{}

func (_StubPicture) WriteFrame(Frame) error { return nil }
func (_StubPicture) Close() error           { return nil }

type _StubPlayer struct {
	hurried []int
	played  []int
}

func (player *_StubPlayer) HurryScene(_ context.Context, scenePlay ScenePlay) error {
	player.hurried = append(player.hurried, scenePlay.SceneIndex)
	return nil
}

func (player *_StubPlayer) PlayScene(_ context.Context, scenePlay ScenePlay, _ Picture) (Played, error) {
	player.played = append(player.played, scenePlay.SceneIndex)
	return Played{
		StretchStarts: map[int]time.Duration{0: 0},
		Length:        time.Second,
		Closing:       []byte("closing"),
	}, nil
}

func TestShootPassesExplicitOutputAndHandsClosingFrameForward(test *testing.T) {
	ctx, loaded := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers: [{name: main, template: slide, args: {title: One}}]
      steps: [{say: "One."}]
    - id: two
      transition: {kind: dissolve, duration: 500ms}
      layers: [{name: main, template: slide, args: {title: Two}}]
      steps: [{say: "Two."}]
`, speech.Silent{})

	assembler := &_StubAssembler{}
	player := &_StubPlayer{}
	ctx = ioc.WithProvided(ctx,
		ioc.As[FilmAssembler](assembler),
		ioc.As[ScenePlayer](player),
	)
	plannedRange, err := PlanRange(ctx, nil)
	if err != nil {
		test.Fatal(err)
	}
	output := filepath.Join(loaded.Directory(), "custom.mp4")
	if _, err := Shoot(ctx, plannedRange, ShootOptions{Output: output}); err != nil {
		test.Fatal(err)
	}
	if assembler.assembled.Output != output {
		test.Fatalf("output = %q, want %q", assembler.assembled.Output, output)
	}
	if len(player.played) != 2 {
		test.Fatalf("played = %v", player.played)
	}
}
