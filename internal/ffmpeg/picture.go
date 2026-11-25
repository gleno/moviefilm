package ffmpeg

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
)

type _Picture struct {
	encoder       *exec.Cmd
	complaints    *_LockedBuffer
	frames        io.WriteCloser
	pace          _Pace
	previousFrame []byte
}

func (_Ffmpeg) OpenPicture(ctx context.Context, pictureFile film.PictureFile) (film.Picture, error) {
	if err := makeDirectoryFor(pictureFile.Path); err != nil {
		return nil, err
	}
	encoder, complaints := makeCommand(ctx,
		"-f", "image2pipe", "-framerate", strconv.Itoa(int(pictureFile.FrameRate)), "-c:v", "mjpeg", "-i", "-",
		"-vf", fmt.Sprintf("scale=%d:%d", pictureFile.Size.Width, pictureFile.Size.Height),
		"-c:v", "libx264", "-crf", "16", "-preset", "medium", "-pix_fmt", "yuv420p",
		"-bsf:v", "filter_units=remove_types=6",
		"-map_metadata", "-1", "-fflags", "+bitexact", "-flags:v", "+bitexact",
		pictureFile.Path)
	frames, err := encoder.StdinPipe()
	if err != nil {
		return nil, fault.Wrap(err, "ffmpeg: opening the picture")
	}
	if err := encoder.Start(); err != nil {
		return nil, fault.Wrap(err, "ffmpeg: opening the picture")
	}
	return &_Picture{encoder: encoder, complaints: complaints, frames: frames, pace: _Pace{frameRate: pictureFile.FrameRate}}, nil
}

func (picture *_Picture) WriteFrame(frame film.Frame) error {
	if len(picture.previousFrame) > 0 {
		for range picture.pace.countCopiesOfPreviousFrame(frame.At) {
			if _, err := picture.frames.Write(picture.previousFrame); err != nil {
				return fault.Wrapf(err, "ffmpeg: writing a frame: %s", picture.complaints)
			}
		}
	}
	picture.previousFrame = frame.Jpeg
	return nil
}

func (picture *_Picture) Close() error {
	var writeErr error
	if picture.pace.writtenFrameCount == 0 && len(picture.previousFrame) > 0 {
		if _, err := picture.frames.Write(picture.previousFrame); err != nil {
			writeErr = fault.Wrapf(err, "ffmpeg: writing a frame: %s", picture.complaints)
		} else {
			picture.pace.writtenFrameCount++
		}
	}
	closeErr := fault.Wrap(picture.frames.Close(), "ffmpeg: closing the picture")
	waitErr := picture.encoder.Wait()
	if waitErr != nil {
		waitErr = fault.Wrapf(waitErr, "ffmpeg: encoding the picture: %s", picture.complaints)
	}
	return fault.Coalesce(writeErr, closeErr, waitErr)
}
