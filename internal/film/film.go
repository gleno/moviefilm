package film

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	Html   string
	Strict bool
}

type Outputs struct {
	Film string
	Html string
}

func HtmlBeside(filmPath string) string {
	return strings.TrimSuffix(filmPath, filepath.Ext(filmPath)) + ".html"
}

func NeedsClosingBefore(next ScenePlay) bool {
	if next.From != (Position{}) || next.FromOffset != 0 {
		return false
	}
	return next.Scene.Transition != nil && next.Scene.Transition.Kind != script.TransitionCut
}

func Shoot(ctx context.Context, plannedRange PlannedRange, options ShootOptions) ([]FilmedScene, error) {
	player := ioc.GetProvided[ScenePlayer](ctx)
	htmlOnly := options.Html != ""
	for _, hurry := range plannedRange.HurryScenes {
		hurry.Taped = htmlOnly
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
		var filmedScene FilmedScene
		var err error
		if htmlOnly {
			prepared.ScenePlay.Taped = true
			if index+1 < len(plannedRange.Scenes) {
				prepared.ScenePlay.CaptureClosing = NeedsClosingBefore(plannedRange.Scenes[index+1].ScenePlay)
			}
			filmedScene, err = TapeScene(ctx, plannedScene.SceneIndex, prepared)
		} else {
			filmedScene, err = FilmScene(ctx, plannedScene.SceneIndex, prepared)
		}
		if err != nil {
			return filmedScenes, err
		}
		filmedScenes = append(filmedScenes, filmedScene)
		before = filmedScene
	}
	outputs := Outputs{Film: options.Output, Html: options.Html}
	if htmlOnly {
		outputs.Film = ""
	}
	if err := AssembleFilmAndPlaybackTo(ctx, outputs, filmedScenes); err != nil {
		return filmedScenes, err
	}
	return filmedScenes, nil
}

func TapeScene(ctx context.Context, number int, plannedScene PlannedScene) (FilmedScene, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	frameRate := FrameRate(loaded.Moviefilm.FramesPerSecond)
	plannedScene.ScenePlay.Taped = true
	played, err := ioc.GetProvided[ScenePlayer](ctx).PlayScene(ctx, plannedScene.ScenePlay, nil)
	filmedScene := FilmedScene{
		PlannedScene: plannedScene,
		Played:       played,
		PictureFile:  PictureFile{FrameRate: frameRate},
	}
	if err != nil {
		return filmedScene, fault.Wrapf(err, "moviefilm.scenes[%d]", number)
	}
	return filmedScene, nil
}

func (plannedScene PlannedScene) After(before FilmedScene) PlannedScene {
	if plannedScene.ScenePlay.From.Stretch == 0 && plannedScene.ScenePlay.From.Step == 0 && plannedScene.ScenePlay.FromOffset == 0 {
		plannedScene.ScenePlay.OpensOn = before.Played.Closing
	}
	return plannedScene
}

func FilmScene(ctx context.Context, number int, plannedScene PlannedScene) (FilmedScene, error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	size := loaded.Moviefilm.PictureSize()
	frameRate := FrameRate(loaded.Moviefilm.FramesPerSecond)
	chunksDirectory := filepath.Join(loaded.Workshop(), "chunks")
	if err := os.MkdirAll(chunksDirectory, 0o755); err != nil {
		return FilmedScene{}, fault.Wrapf(err, "moviefilm.scenes[%d]", number)
	}
	baseName := sceneChunkBaseName(number, plannedScene.ScenePlay, size, frameRate)
	destinationPath := filepath.Join(chunksDirectory, baseName+".mp4")
	temporaryFile, err := os.CreateTemp(chunksDirectory, baseName+"-*.tmp.mp4")
	if err != nil {
		return FilmedScene{}, fault.Wrapf(err, "moviefilm.scenes[%d]", number)
	}
	temporaryPath := temporaryFile.Name()
	if err := temporaryFile.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return FilmedScene{}, fault.Wrapf(err, "moviefilm.scenes[%d]", number)
	}
	destinationFile := PictureFile{
		Path:      destinationPath,
		Size:      size,
		FrameRate: frameRate,
	}
	temporaryPictureFile := destinationFile
	temporaryPictureFile.Path = temporaryPath
	played, err := shootScene(ctx, plannedScene, temporaryPictureFile)
	filmedScene := FilmedScene{PlannedScene: plannedScene, Played: played, PictureFile: destinationFile}
	if err != nil {
		_ = os.Remove(temporaryPath)
		return filmedScene, fault.Wrapf(err, "moviefilm.scenes[%d]", number)
	}
	if err := os.Rename(temporaryPath, destinationPath); err != nil {
		_ = os.Remove(temporaryPath)
		return filmedScene, fault.Wrapf(err, "moviefilm.scenes[%d]", number)
	}
	return filmedScene, nil
}

func sceneChunkBaseName(number int, scenePlay ScenePlay, size script.Size, frameRate FrameRate) string {
	name := fmt.Sprintf("scene-%03d", number)
	if scenePlay.Scene.Id != "" {
		name = fmt.Sprintf("%02d-%s", number, scenePlay.Scene.Id)
	}
	baseName := fmt.Sprintf("%s-%dx%d-%dfps", name, size.Width, size.Height, int(frameRate))
	if scenePlay.FromLive || scenePlay.LiveTake {
		return baseName + "-live"
	}
	if isSlicedScenePlay(scenePlay) {
		return baseName + "-slice"
	}
	if scenePlay.NonCanonical {
		return baseName + "-take"
	}
	return baseName
}

func isSlicedScenePlay(scenePlay ScenePlay) bool {
	return scenePlay.From != (Position{}) ||
		scenePlay.FromOffset != 0 ||
		scenePlay.To != nil ||
		scenePlay.ToOffset != nil
}

func chunkLength(filmedScene FilmedScene) time.Duration {
	frameRate := filmedScene.PictureFile.FrameRate
	if frameRate <= 0 {
		return filmedScene.Played.Length
	}
	length := frameRate.Rounded(filmedScene.Played.Length)
	if length == 0 && len(filmedScene.Played.Closing) > 0 {
		return frameRate.LengthOf(1)
	}
	return length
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
	return AssembleFilmAndPlaybackTo(ctx, Outputs{Film: output}, filmedScenes)
}

func AssembleFilmAndPlaybackTo(ctx context.Context, outputs Outputs, filmedScenes []FilmedScene) error {
	loaded := ioc.GetProvided[script.Script](ctx)
	htmlOnly := outputs.Html != ""
	plannedScenes := sharingTracks(filmedScenes)
	var assembly Assembly
	var captionBase string
	if htmlOnly {
		if err := os.MkdirAll(filepath.Dir(outputs.Html), 0o755); err != nil {
			return fault.Wrap(err, "creating output directory")
		}
		assembly = Assembly{Soundtrack: filepath.Join(loaded.Workshop(), "playback", "soundtrack.m4a")}
		captionBase = outputs.Html
	} else {
		output := outputs.Film
		if output == "" {
			output = loaded.DefaultOutput()
		}
		if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
			return fault.Wrap(err, "creating output directory")
		}
		assembly = Assembly{Output: output}
		captionBase = output
	}
	var playeds []Played
	for index, filmedScene := range filmedScenes {
		playeds = append(playeds, filmedScene.Played)
		assembly.Chunks = append(assembly.Chunks, Chunk{
			PictureFile: filmedScene.PictureFile,
			Length:      chunkLength(filmedScene),
			PlacedCues:  plannedScenes[index].placeCues(filmedScene.Played),
			Tracks:      plannedScenes[index].Tracks,
		})
	}
	if htmlOnly {
		log.Printf("mixing soundtrack for %s", outputs.Html)
	} else {
		log.Printf("assembling %s", assembly.Output)
	}
	if err := ioc.GetProvided[FilmAssembler](ctx).AssembleFilm(ctx, assembly); err != nil {
		return err
	}
	if loaded.Moviefilm.Captions.File {
		captions := strings.TrimSuffix(captionBase, filepath.Ext(captionBase)) + ".vtt"
		if err := os.WriteFile(captions, []byte(writeWebVtt(assembly.captionCues(plannedScenes, playeds))), 0o644); err != nil {
			return fault.Wrap(err, "writing the captions")
		}
	}
	if !htmlOnly {
		return nil
	}
	log.Printf("writing %s", outputs.Html)
	playback := PlaybackOf(loaded, filmedScenes)
	playback.Output = outputs.Html
	playback.Soundtrack = assembly.Soundtrack
	return ioc.GetProvided[PlaybackWriter](ctx).WritePlayback(ctx, playback)
}

func PlaybackOf(loaded script.Script, filmedScenes []FilmedScene) Playback {
	base := filepath.Base(loaded.Path())
	playback := Playback{
		Title:     strings.TrimSuffix(base, filepath.Ext(base)),
		Size:      loaded.Moviefilm.Size,
		FrameRate: FrameRate(loaded.Moviefilm.FramesPerSecond),
		Assets:    map[string]CassetteAsset{},
	}
	for _, filmedScene := range filmedScenes {
		length := chunkLength(filmedScene)
		var sceneCassette *DomCassette
		if filmedScene.Played.Cassette != nil {
			for key, asset := range filmedScene.Played.Cassette.Assets {
				if _, exists := playback.Assets[key]; !exists {
					playback.Assets[key] = asset
				}
			}
			sceneCassette = &DomCassette{Events: filmedScene.Played.Cassette.Events}
		}
		playback.Scenes = append(playback.Scenes, PlaybackScene{
			Id:       filmedScene.PlannedScene.ScenePlay.Scene.Id,
			Starts:   playback.Length,
			Length:   length,
			Tape:     filmedScene.Played.Tape,
			Cassette: sceneCassette,
		})
		playback.Length += length
	}
	if len(playback.Assets) == 0 {
		playback.Assets = nil
	}
	return playback
}

func shootScene(ctx context.Context, plannedScene PlannedScene, pictureFile PictureFile) (Played, error) {
	picture, err := ioc.GetProvided[FilmAssembler](ctx).OpenPicture(ctx, pictureFile)
	if err != nil {
		return Played{}, err
	}
	played, playErr := ioc.GetProvided[ScenePlayer](ctx).PlayScene(ctx, plannedScene.ScenePlay, picture)
	return played, fault.Coalesce(playErr, picture.Close())
}
