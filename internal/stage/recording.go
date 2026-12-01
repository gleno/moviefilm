package stage

import (
	"context"
	"encoding/base64"
	"math"
	"sync"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

var tapedCalls = map[string]bool{
	"mountLayer":   true,
	"updateLayer":  true,
	"hideLayer":    true,
	"unmountLayer": true,
	"clearLayers":  true,
	"placeApp":     true,
	"hideApp":      true,
	"resetApp":     true,
	"setCaption":   true,
	"drawCurtain":  true,
	"mountCurtain": true,
	"liftCurtain":  true,
	"dropCurtain":  true,
}

const struckKeyCall = "key"

type _Recording struct {
	lock     sync.Mutex
	now      func() time.Duration
	calls    []film.TapedCall
	cassette *_Cassette
}

func (stage *Stage) recordingNow() *_Recording {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	return stage.recording
}

func (stage *Stage) startRecording() *_Recording {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	if stage.recording == nil {
		stage.recording = &_Recording{}
	}
	return stage.recording
}

func (stage *Stage) stopRecording() *_Recording {
	stage.lock.Lock()
	defer stage.lock.Unlock()
	recording := stage.recording
	stage.recording = nil
	return recording
}

func (stage *Stage) tape(call string, arguments any) {
	recording := stage.recordingNow()
	if recording == nil {
		return
	}
	given, _ := arguments.([]any)
	recording.lock.Lock()
	defer recording.lock.Unlock()
	var at time.Duration
	if recording.now != nil {
		at = recording.now()
	}
	recording.calls = append(recording.calls, film.TapedCall{At: at, Call: call, Arguments: given})
}

func (recording *_Recording) timeBy(now func() time.Duration) {
	recording.lock.Lock()
	defer recording.lock.Unlock()
	recording.now = now
}

func (recording *_Recording) takeCalls() []film.TapedCall {
	recording.lock.Lock()
	defer recording.lock.Unlock()
	calls := recording.calls
	recording.calls = nil
	return calls
}

type _Cassette struct {
	ctx         context.Context
	stage       *Stage
	pictureFile film.PictureFile
	density     float64
	picture     film.Picture
}

func (stage *Stage) loadCassette(ctx context.Context, scenePlay film.ScenePlay) *_Cassette {
	if scenePlay.CassettePath == "" {
		return nil
	}
	moviefilm := ioc.GetProvided[script.Script](ctx).Moviefilm
	return &_Cassette{
		ctx:         ctx,
		stage:       stage,
		pictureFile: film.PictureFile{Path: scenePlay.CassettePath, FrameRate: film.FrameRate(moviefilm.FramesPerSecond)},
		density:     moviefilm.PixelDensity(),
	}
}

func (cassette *_Cassette) shoot(at time.Duration) error {
	if cassette == nil {
		return nil
	}
	raised, err := cassette.stage.call("raiseApp")
	if err != nil {
		return err
	}
	if raised == nil {
		return nil
	}
	box, err := decodeBox(raised)
	if err != nil || box.Width <= 0 || box.Height <= 0 {
		_, lowerErr := cassette.stage.call("lowerApp")
		return fault.Coalesce(fault.Wrap(err, "stage: measuring the app for its cassette"), lowerErr)
	}
	shot, shootErr := cassette.stage.shootBox(box)
	_, lowerErr := cassette.stage.call("lowerApp")
	if err := fault.Coalesce(shootErr, lowerErr); err != nil {
		return err
	}
	if cassette.picture == nil {
		cassette.pictureFile.Size = script.Size{Width: evenPixels(box.Width * cassette.density), Height: evenPixels(box.Height * cassette.density)}
		assembler, isProvided := ioc.GetOptionalProvided[film.FilmAssembler](cassette.ctx)
		if !isProvided {
			return fault.Errorf("stage: a cassette needs a film assembler")
		}
		if cassette.picture, err = assembler.OpenPicture(cassette.ctx, cassette.pictureFile); err != nil {
			return err
		}
	}
	return cassette.picture.WriteFrame(film.Frame{Jpeg: shot, At: at})
}

func (cassette *_Cassette) close() (*film.PictureFile, error) {
	if cassette == nil || cassette.picture == nil {
		return nil, nil
	}
	pictureFile := cassette.pictureFile
	return &pictureFile, cassette.picture.Close()
}

func evenPixels(length float64) int {
	pixels := int(math.Ceil(length))
	return pixels + pixels%2
}

func (stage *Stage) shootBox(box _Box) ([]byte, error) {
	answer, err := stage.devtools.Send("Page.captureScreenshot", map[string]any{
		"format":  "jpeg",
		"quality": filmedQuality,
		"clip":    map[string]any{"x": box.X, "y": box.Y, "width": box.Width, "height": box.Height, "scale": 1},
	})
	if err != nil {
		return nil, fault.Wrap(err, "stage: taking a cassette frame")
	}
	fields, _ := answer.(map[string]any)
	written, _ := fields["data"].(string)
	shot, err := base64.StdEncoding.DecodeString(written)
	if err != nil || len(shot) == 0 {
		return nil, fault.Wrapf(err, "stage: taking a cassette frame: the browser answered %d bytes", len(shot))
	}
	return shot, nil
}

type PlaybackScripts struct {
	Clock  string
	Bundle string
}

func PlaybackScriptsOf(ctx context.Context, loaded script.Script) (PlaybackScripts, error) {
	clock, err := buildPageClock()
	if err != nil {
		return PlaybackScripts{}, err
	}
	bundle, err := bundleTemplates(ctx, loaded)
	if err != nil {
		return PlaybackScripts{}, err
	}
	return PlaybackScripts{Clock: clock, Bundle: bundle.code}, nil
}
