package ffmpeg

import (
	"time"

	"github.com/gleno/moviefilm/internal/film"
)

type _Pace struct {
	frameRate         film.FrameRate
	writtenFrameCount int
}

func (pace *_Pace) countCopiesOfPreviousFrame(at time.Duration) int {
	copyCount := max(pace.frameRate.FramesIn(at)-pace.writtenFrameCount, 0)
	pace.writtenFrameCount += copyCount
	return copyCount
}
