package studio

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"time"

	"github.com/gleno/fault"
	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const (
	stripColumns   = 4
	thumbnailWidth = 480
	labelHeight    = 18
	mostStripShots = 48
	shortestEvery  = 100 * time.Millisecond
)

type Strip struct {
	At     *Position
	Every  time.Duration
	Length time.Duration
}

type _StripShot struct {
	jpeg  []byte
	label string
}

func (studio *Studio) Strip(ctx context.Context, strip Strip) ([]byte, error) {
	if strip.Every < shortestEvery || strip.Length <= 0 || strip.Length/strip.Every >= mostStripShots {
		return nil, fault.Errorf("a strip takes a shot every %s or slower, and at most %d of them", shortestEvery, mostStripShots)
	}
	return take(studio.session, func(session *_Session) ([]byte, error) { return session.strip(ctx, strip) })
}

func (session *_Session) strip(ctx context.Context, strip Strip) ([]byte, error) {
	session.clock.pause()
	if strip.At != nil {
		session.jump(*strip.At)
	}
	session.awaitStillness(ctx)

	var shots []_StripShot
	began := session.clock.Now()
	session.clock.resume()
	defer session.clock.pause()
	for due := time.Duration(0); due <= strip.Length; due += strip.Every {
		if err := session.clock.SleepUntil(ctx, began.Add(due)); err != nil {
			return nil, err
		}
		state := session.situation.state()
		if state.Problem != "" {
			return nil, fault.Errorf("%s", state.Problem)
		}
		shot, err := session.stage.Shot()
		if err != nil {
			return nil, err
		}
		taken := session.clock.Now().Sub(began)
		shots = append(shots, _StripShot{jpeg: shot, label: fmt.Sprintf("+%.2fs  screen %d beat %d", taken.Seconds(), state.Position.Screen, state.Position.Beat)})
		if state.Status == endedStatus {
			break
		}
	}
	return composeStrip(shots)
}

func composeStrip(shots []_StripShot) ([]byte, error) {
	var thumbnails []image.Image
	for _, shot := range shots {
		decoded, err := jpeg.Decode(bytes.NewReader(shot.jpeg))
		if err != nil {
			return nil, fault.Wrap(err, "studio: reading a shot")
		}
		thumbnails = append(thumbnails, decoded)
	}
	size := thumbnails[0].Bounds().Size()
	cell := image.Pt(thumbnailWidth, thumbnailWidth*size.Y/size.X+labelHeight)
	columns := min(stripColumns, len(shots))
	rows := (len(shots) + columns - 1) / columns
	sheet := image.NewRGBA(image.Rect(0, 0, columns*cell.X, rows*cell.Y))
	draw.Draw(sheet, sheet.Bounds(), image.NewUniform(color.RGBA{R: 24, G: 24, B: 24, A: 255}), image.Point{}, draw.Src)
	for index, thumbnail := range thumbnails {
		corner := image.Pt(index%columns*cell.X, index/columns*cell.Y)
		picture := image.Rectangle{Min: corner, Max: corner.Add(image.Pt(cell.X, cell.Y-labelHeight))}
		draw.ApproxBiLinear.Scale(sheet, picture.Inset(1), thumbnail, thumbnail.Bounds(), draw.Src, nil)
		writer := font.Drawer{Dst: sheet, Src: image.White, Face: basicfont.Face7x13, Dot: fixed.P(corner.X+6, corner.Y+cell.Y-5)}
		writer.DrawString(shots[index].label)
	}
	var encoded bytes.Buffer
	err := jpeg.Encode(&encoded, sheet, &jpeg.Options{Quality: 85})
	return encoded.Bytes(), fault.Wrap(err, "studio: writing the strip")
}
