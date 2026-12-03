package film

import (
	"context"
	"time"

	"github.com/gleno/moviefilm/internal/script"
)

type ScenePlayer interface {
	PlayScene(ctx context.Context, scenePlay ScenePlay, picture Picture) (Played, error)
	HurryScene(ctx context.Context, scenePlay ScenePlay) error
}

type PlayClock interface {
	Now() time.Time
	SleepUntil(ctx context.Context, at time.Time) error
}

type WallClock struct{}

func (WallClock) Now() time.Time { return time.Now() }

func (WallClock) SleepUntil(ctx context.Context, at time.Time) error {
	timer := time.NewTimer(time.Until(at))
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type FilmAssembler interface {
	OpenPicture(ctx context.Context, pictureFile PictureFile) (Picture, error)
	AssembleFilm(ctx context.Context, assembly Assembly) error
}

type Picture interface {
	WriteFrame(frame Frame) error
	Close() error
}

type Frame struct {
	Jpeg []byte
	At   time.Duration
}

type PictureFile struct {
	Path      string
	Size      script.Size
	FrameRate FrameRate
}

type FrameRate int

func (frameRate FrameRate) FramesIn(length time.Duration) int {
	return int((length*time.Duration(frameRate) + time.Second/2) / time.Second)
}

func (frameRate FrameRate) LengthOf(frames int) time.Duration {
	return time.Duration(frames) * time.Second / time.Duration(frameRate)
}

func (frameRate FrameRate) Rounded(length time.Duration) time.Duration {
	return frameRate.LengthOf(frameRate.FramesIn(length))
}

type Assembly struct {
	Output     string
	Soundtrack string
	Chunks     []Chunk
}

type PlaybackWriter interface {
	WritePlayback(ctx context.Context, playback Playback) error
}

type Playback struct {
	Output     string
	Title      string
	Size       script.Size
	FrameRate  FrameRate
	Length     time.Duration
	Soundtrack string
	Assets     map[string]CassetteAsset
	Scenes     []PlaybackScene
}

type PlaybackScene struct {
	Id       string
	Starts   time.Duration
	Length   time.Duration
	Tape     []TapedCall
	Cassette *DomCassette
}

type Chunk struct {
	PictureFile PictureFile
	Length      time.Duration
	PlacedCues  []PlacedCue
	Tracks      []*Track
}
