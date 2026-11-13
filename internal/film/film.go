package film

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
)

func Plan(ctx context.Context) ([]PlannedScreen, error) {
	screens := ioc.GetProvided[script.Script](ctx).Moviefilm.Screens
	var plannedScreens []PlannedScreen
	for index, screen := range screens {
		log.Printf("speaking screen %d of %d", index+1, len(screens))
		plannedScreen, err := PlanScreen(ctx, screen)
		if err != nil {
			return nil, fault.Wrapf(err, "moviefilm.screens[%d]", index)
		}
		plannedScreens = append(plannedScreens, plannedScreen)
	}
	shareBeds(plannedScreens)
	return plannedScreens, nil
}

type FilmedScreen struct {
	PlannedScreen PlannedScreen
	Played        Played
	PictureFile   PictureFile
}

func Shoot(ctx context.Context, plannedScreens []PlannedScreen) error {
	var filmedScreens []FilmedScreen
	var before FilmedScreen
	for index, plannedScreen := range plannedScreens {
		log.Printf("filming screen %d of %d", index+1, len(plannedScreens))
		filmedScreen, err := FilmScreen(ctx, index, plannedScreen.After(before))
		if err != nil {
			return err
		}
		filmedScreens = append(filmedScreens, filmedScreen)
		before = filmedScreen
	}
	return AssembleFilmedScreens(ctx, filmedScreens)
}

func (plannedScreen PlannedScreen) After(before FilmedScreen) PlannedScreen {
	plannedScreen.ScreenPlay.OpensOn = before.Played.Closing
	return plannedScreen
}

func FilmScreen(ctx context.Context, number int, plannedScreen PlannedScreen) (FilmedScreen, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	pictureFile := PictureFile{
		Path:      filepath.Join(loaded.Workshop(), "chunks", fmt.Sprintf("screen-%03d.mp4", number)),
		Size:      loaded.Moviefilm.PictureSize(),
		FrameRate: FrameRate(loaded.Moviefilm.FramesPerSecond),
	}
	played, err := shootScreen(ctx, plannedScreen, pictureFile)
	filmedScreen := FilmedScreen{PlannedScreen: plannedScreen, Played: played, PictureFile: pictureFile}
	return filmedScreen, fault.Wrapf(err, "moviefilm.screens[%d]", number)
}

func sharingBeds(filmedScreens []FilmedScreen) []PlannedScreen {
	plannedScreens := make([]PlannedScreen, len(filmedScreens))
	for index, filmedScreen := range filmedScreens {
		plannedScreens[index] = filmedScreen.PlannedScreen
	}
	shareBeds(plannedScreens)
	return plannedScreens
}

func AssembleFilmedScreens(ctx context.Context, filmedScreens []FilmedScreen) error {
	loaded := ioc.GetProvided[script.Script](ctx)
	plannedScreens := sharingBeds(filmedScreens)
	assembly := Assembly{Output: loaded.Moviefilm.Output}
	var playeds []Played
	for index, filmedScreen := range filmedScreens {
		playeds = append(playeds, filmedScreen.Played)
		assembly.Chunks = append(assembly.Chunks, Chunk{
			PictureFile: filmedScreen.PictureFile,
			Length:      filmedScreen.PictureFile.FrameRate.Rounded(filmedScreen.Played.Length),
			PlacedCues:  plannedScreens[index].placeCues(filmedScreen.Played),
			Bed:         plannedScreens[index].Bed,
		})
	}
	log.Printf("assembling %s", assembly.Output)
	if err := ioc.GetProvided[FilmAssembler](ctx).AssembleFilm(ctx, assembly); err != nil {
		return err
	}
	if !loaded.Moviefilm.Captions.File {
		return nil
	}
	captions := strings.TrimSuffix(assembly.Output, filepath.Ext(assembly.Output)) + ".vtt"
	return fault.Wrap(os.WriteFile(captions, []byte(writeWebVtt(assembly.captionCues(plannedScreens, playeds))), 0o644), "writing the captions")
}

func shootScreen(ctx context.Context, plannedScreen PlannedScreen, pictureFile PictureFile) (Played, error) {
	picture, err := ioc.GetProvided[FilmAssembler](ctx).OpenPicture(ctx, pictureFile)
	if err != nil {
		return Played{}, err
	}
	played, playErr := ioc.GetProvided[ScreenPlayer](ctx).PlayScreen(ctx, plannedScreen.ScreenPlay, picture)
	return played, fault.Coalesce(playErr, picture.Close())
}
