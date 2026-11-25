package studio

import (
	"bytes"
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

	"github.com/gleno/moviefilm/internal/film"
)

const (
	stripColumns   = 4
	thumbnailWidth = 480
	labelHeight    = 18
	mostStripShots = 48
	shortestEvery  = 100 * time.Millisecond
)

type StripShot struct {
	Jpeg  []byte
	Label string
}

func ComposeStripFrames(frames []film.Frame) ([]byte, error) {
	if len(frames) == 0 {
		return nil, fault.Errorf("studio: no frames captured for contact strip")
	}
	if len(frames) > mostStripShots {
		frames = frames[:mostStripShots]
	}
	shots := make([]StripShot, 0, len(frames))
	for _, frame := range frames {
		shots = append(shots, StripShot{
			Jpeg:  frame.Jpeg,
			Label: fmt.Sprintf("+%.2fs", frame.At.Seconds()),
		})
	}
	return ComposeStrip(shots)
}

func ComposeStrip(shots []StripShot) ([]byte, error) {
	if len(shots) == 0 {
		return nil, fault.Errorf("studio: no shots to compose")
	}
	var thumbnails []image.Image
	for _, shot := range shots {
		decoded, err := jpeg.Decode(bytes.NewReader(shot.Jpeg))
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
		writer.DrawString(shots[index].Label)
	}
	var encoded bytes.Buffer
	err := jpeg.Encode(&encoded, sheet, &jpeg.Options{Quality: 85})
	return encoded.Bytes(), fault.Wrap(err, "studio: writing the strip")
}
