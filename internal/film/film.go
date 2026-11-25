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

func Plan(ctx context.Context) ([]PlannedScene, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	scenes := loaded.Moviefilm.Scenes
	var plannedScenes []PlannedScene
	for index, scene := range scenes {
		log.Printf("speaking scene %d of %d", index+1, len(scenes))
		plannedScene, err := PlanScene(ctx, index, scene)
		if err != nil {
			return nil, fault.Wrapf(err, "moviefilm.scenes[%d]", index)
		}
		overlays, kept := FoldStateBefore(loaded, index)
		plannedScene.ScenePlay.Overlays = overlays
		if index > 0 {
			plannedScene.ScenePlay.KeptLayers = kept
		}
		plannedScenes = append(plannedScenes, plannedScene)
	}
	shareTracks(plannedScenes)
	return plannedScenes, nil
}

type FilmedScene struct {
	PlannedScene PlannedScene
	Played       Played
	PictureFile  PictureFile
}

type ShootOptions struct {
	Output string
	Strict bool
}

func Shoot(ctx context.Context, plannedRange PlannedRange, options ShootOptions) ([]FilmedScene, error) {
	player := ioc.GetProvided[ScenePlayer](ctx)
	for _, hurry := range plannedRange.HurryScenes {
		if err := player.HurryScene(ctx, hurry); err != nil {
			return nil, fault.Wrapf(err, "moviefilm.scenes[%d]", hurry.SceneIndex)
		}
	}
	var filmedScenes []FilmedScene
	var before FilmedScene
	for index, plannedScene := range plannedRange.Scenes {
		log.Printf("filming scene %d of %d", index+1, len(plannedRange.Scenes))
		prepared := plannedScene.After(before)
		prepared.ScenePlay.Strict = options.Strict
		filmedScene, err := FilmScene(ctx, plannedScene.SceneIndex, prepared)
		if err != nil {
			return filmedScenes, err
		}
		filmedScenes = append(filmedScenes, filmedScene)
		before = filmedScene
	}
	if err := AssembleFilmedScenesTo(ctx, options.Output, filmedScenes); err != nil {
		return filmedScenes, err
	}
	return filmedScenes, nil
}

func (plannedScene PlannedScene) After(before FilmedScene) PlannedScene {
	if plannedScene.ScenePlay.From.Stretch == 0 && plannedScene.ScenePlay.From.Step == 0 && plannedScene.ScenePlay.FromOffset == 0 {
		plannedScene.ScenePlay.OpensOn = before.Played.Closing
	}
	return plannedScene
}

func FilmScene(ctx context.Context, number int, plannedScene PlannedScene) (FilmedScene, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	name := fmt.Sprintf("scene-%03d", number)
	if plannedScene.ScenePlay.Scene.Id != "" {
		name = fmt.Sprintf("%02d-%s", number, plannedScene.ScenePlay.Scene.Id)
	}
	pictureFile := PictureFile{
		Path:      filepath.Join(loaded.Workshop(), "chunks", name+".mp4"),
		Size:      loaded.Moviefilm.PictureSize(),
		FrameRate: FrameRate(loaded.Moviefilm.FramesPerSecond),
	}
	played, err := shootScene(ctx, plannedScene, pictureFile)
	filmedScene := FilmedScene{PlannedScene: plannedScene, Played: played, PictureFile: pictureFile}
	return filmedScene, fault.Wrapf(err, "moviefilm.scenes[%d]", number)
}

func sharingTracks(filmedScenes []FilmedScene) []PlannedScene {
	plannedScenes := make([]PlannedScene, len(filmedScenes))
	for index, filmedScene := range filmedScenes {
		plannedScene := filmedScene.PlannedScene
		plannedScene.Tracks = cloneTracks(plannedScene.Tracks)
		plannedScenes[index] = plannedScene
	}
	shareTracks(plannedScenes)
	return plannedScenes
}

func AssembleFilmedScenesTo(ctx context.Context, output string, filmedScenes []FilmedScene) error {
	loaded := ioc.GetProvided[script.Script](ctx)
	if output == "" {
		output = loaded.DefaultOutput()
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return fault.Wrap(err, "creating output directory")
	}
	plannedScenes := sharingTracks(filmedScenes)
	assembly := Assembly{Output: output}
	var playeds []Played
	for index, filmedScene := range filmedScenes {
		playeds = append(playeds, filmedScene.Played)
		assembly.Chunks = append(assembly.Chunks, Chunk{
			PictureFile: filmedScene.PictureFile,
			Length:      filmedScene.PictureFile.FrameRate.Rounded(filmedScene.Played.Length),
			PlacedCues:  plannedScenes[index].placeCues(filmedScene.Played),
			Tracks:      plannedScenes[index].Tracks,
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
	return fault.Wrap(os.WriteFile(captions, []byte(writeWebVtt(assembly.captionCues(plannedScenes, playeds))), 0o644), "writing the captions")
}

func shootScene(ctx context.Context, plannedScene PlannedScene, pictureFile PictureFile) (Played, error) {
	picture, err := ioc.GetProvided[FilmAssembler](ctx).OpenPicture(ctx, pictureFile)
	if err != nil {
		return Played{}, err
	}
	played, playErr := ioc.GetProvided[ScenePlayer](ctx).PlayScene(ctx, plannedScene.ScenePlay, picture)
	return played, fault.Coalesce(playErr, picture.Close())
}
