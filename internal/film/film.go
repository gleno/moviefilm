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

func Shoot(ctx context.Context, plannedRange PlannedRange, options ShootOptions) ([]FilmedScene, error) {
	player := ioc.GetProvided[ScenePlayer](ctx)
	taped := options.Html != ""
	for _, hurry := range plannedRange.HurryScenes {
		hurry.Taped = taped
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
		prepared.ScenePlay.Taped = taped
		filmedScene, err := FilmScene(ctx, plannedScene.SceneIndex, prepared)
		if err != nil {
			return filmedScenes, err
		}
		filmedScenes = append(filmedScenes, filmedScene)
		before = filmedScene
	}
	if err := AssembleFilmAndPlaybackTo(ctx, Outputs{Film: options.Output, Html: options.Html}, filmedScenes); err != nil {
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
	if plannedScene.ScenePlay.Taped {
		plannedScene.ScenePlay.CassettePath = filepath.Join(loaded.Workshop(), "cassettes", baseName+".mp4")
	}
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
	output := outputs.Film
	if output == "" {
		output = loaded.DefaultOutput()
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return fault.Wrap(err, "creating output directory")
	}
	plannedScenes := sharingTracks(filmedScenes)
	assembly := Assembly{Output: output}
	if outputs.Html != "" {
		assembly.Soundtrack = filepath.Join(loaded.Workshop(), "playback", "soundtrack.m4a")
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
	log.Printf("assembling %s", assembly.Output)
	if err := ioc.GetProvided[FilmAssembler](ctx).AssembleFilm(ctx, assembly); err != nil {
		return err
	}
	if loaded.Moviefilm.Captions.File {
		captions := strings.TrimSuffix(assembly.Output, filepath.Ext(assembly.Output)) + ".vtt"
		if err := os.WriteFile(captions, []byte(writeWebVtt(assembly.captionCues(plannedScenes, playeds))), 0o644); err != nil {
			return fault.Wrap(err, "writing the captions")
		}
	}
	if outputs.Html == "" {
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
	}
	for _, filmedScene := range filmedScenes {
		length := chunkLength(filmedScene)
		playback.Scenes = append(playback.Scenes, PlaybackScene{
			Id:       filmedScene.PlannedScene.ScenePlay.Scene.Id,
			Starts:   playback.Length,
			Length:   length,
			Tape:     filmedScene.Played.Tape,
			Cassette: filmedScene.Played.Cassette,
		})
		playback.Length += length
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
