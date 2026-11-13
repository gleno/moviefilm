package stage

import "github.com/gleno/moviefilm/internal/script"

const popoverGap = 12

type _Box struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func (box _Box) centerX() float64 { return box.X + box.Width/2 }
func (box _Box) centerY() float64 { return box.Y + box.Height/2 }

type _Surroundings struct {
	stage  script.Size
	anchor *_Box
}

func placeInlay(inlay script.Inlay, surroundings _Surroundings) _Box {
	placed := _Box{Width: float64(inlay.Size.Width), Height: float64(inlay.Size.Height)}
	if inlay.Position.Popover != nil {
		placed.X, placed.Y = placePopover(inlay.Position.Popover.Side, placed, *surroundings.anchor)
		return placed
	}
	placed.X, placed.Y = placeAbsolute(*inlay.Position.Absolute, placed, surroundings.stage)
	return placed
}

func placePopover(side script.Side, placed _Box, anchor _Box) (float64, float64) {
	switch side {
	case script.Above:
		return anchor.centerX() - placed.Width/2, anchor.Y - placed.Height - popoverGap
	case script.Below:
		return anchor.centerX() - placed.Width/2, anchor.Y + anchor.Height + popoverGap
	case script.Left:
		return anchor.X - placed.Width - popoverGap, anchor.centerY() - placed.Height/2
	}
	return anchor.X + anchor.Width + popoverGap, anchor.centerY() - placed.Height/2
}

func placeAbsolute(absolute script.Absolute, placed _Box, stage script.Size) (float64, float64) {
	x, y := float64(absolute.X), float64(absolute.Y)
	spareWidth, spareHeight := float64(stage.Width)-placed.Width, float64(stage.Height)-placed.Height
	switch absolute.Of {
	case script.TopRight:
		return spareWidth - x, y
	case script.BottomLeft:
		return x, spareHeight - y
	case script.BottomRight:
		return spareWidth - x, spareHeight - y
	case script.Center:
		return spareWidth/2 + x, spareHeight/2 + y
	}
	return x, y
}
