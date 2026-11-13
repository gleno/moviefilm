package film

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
)

const threeScreens = `
    - template:
        name: slide
        args: {title: One}
        steps:
          - say: "One."
    - template:
        name: slide
        args: {title: Two}
        steps:
          - say: "Two."
    - template:
        name: slide
        args: {title: Three}
        steps:
          - say: "Three."
`

type _PlayerThatRemembersItsOpenings struct {
	openedOn []string
}

func (player *_PlayerThatRemembersItsOpenings) PlayScreen(_ context.Context, screenPlay ScreenPlay, _ Picture) (Played, error) {
	player.openedOn = append(player.openedOn, string(screenPlay.OpensOn))
	closing := []byte(fmt.Sprintf("the close of screen %d", len(player.openedOn)-1))
	return Played{StretchStarts: make([]time.Duration, len(screenPlay.Stretches)), Closing: closing}, nil
}

type _AssemblerOfNothing struct{}

func (_AssemblerOfNothing) OpenPicture(context.Context, PictureFile) (Picture, error) {
	return _NoPicture{}, nil
}

func (_AssemblerOfNothing) AssembleFilm(_ context.Context, assembly Assembly) error {
	return os.MkdirAll(filepath.Dir(assembly.Output), 0o755)
}

type _NoPicture struct{}

func (_NoPicture) WriteFrame(Frame) error { return nil }

func (_NoPicture) Close() error { return nil }

func TestEveryScreenAfterTheFirstOpensOnThePictureTheScreenBeforeItClosedOn(test *testing.T) {
	ctx := provideScript(test, threeScreens)
	plannedScreens, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	player := &_PlayerThatRemembersItsOpenings{}
	ctx = ioc.WithProvided(ctx, ioc.As[ScreenPlayer](player), ioc.As[FilmAssembler](_AssemblerOfNothing{}))

	if err := Shoot(ctx, plannedScreens); err != nil {
		test.Fatal(err)
	}

	wanted := []string{"", "the close of screen 0", "the close of screen 1"}
	if fmt.Sprint(player.openedOn) != fmt.Sprint(wanted) {
		test.Errorf("the screens opened on %q, not on %q", player.openedOn, wanted)
	}
}

type _AssemblerThatRemembersItsPictures struct {
	_AssemblerOfNothing
	sizes []script.Size
}

func (assembler *_AssemblerThatRemembersItsPictures) OpenPicture(_ context.Context, pictureFile PictureFile) (Picture, error) {
	assembler.sizes = append(assembler.sizes, pictureFile.Size)
	return _NoPicture{}, nil
}

func TestEveryScreenIsFilmedIntoAPictureOfTheFilmsSizeAtItsDensity(test *testing.T) {
	ctx := provideWrittenScript(test, strings.Replace(scriptHead, "fps: 30", "fps: 30\n  density: 1.5", 1)+threeScreens)
	plannedScreens, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	assembler := &_AssemblerThatRemembersItsPictures{}
	ctx = ioc.WithProvided(ctx, ioc.As[ScreenPlayer](&_PlayerThatRemembersItsOpenings{}), ioc.As[FilmAssembler](assembler))

	if err := Shoot(ctx, plannedScreens); err != nil {
		test.Fatal(err)
	}

	picture := script.Size{Width: 960, Height: 540}
	wanted := []script.Size{picture, picture, picture}
	if fmt.Sprint(assembler.sizes) != fmt.Sprint(wanted) {
		test.Errorf("the screens of a 640x360 film at density 1.5 were filmed into pictures of %v, not %v", assembler.sizes, wanted)
	}
}
