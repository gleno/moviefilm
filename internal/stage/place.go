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

func (box _Box) intersects(other _Box) bool {
	return box.X < other.X+other.Width && box.X+box.Width > other.X && box.Y < other.Y+other.Height && box.Y+box.Height > other.Y
}

type _Surroundings struct {
	stage  script.Size
	anchor *_Box
}

func placeBox(place script.Place, surroundings _Surroundings) _Box {
	placed := _Box{Width: float64(place.Size.Width), Height: float64(place.Size.Height)}
	if place.Popover != nil {
		placed.X, placed.Y = placePopover(place.Popover.Side, placed, *surroundings.anchor)
		if place.Popover.Clamped() {
			placed.X = clampCoord(placed.X, 0, float64(surroundings.stage.Width)-placed.Width)
			placed.Y = clampCoord(placed.Y, 0, float64(surroundings.stage.Height)-placed.Height)
		}
		return placed
	}
	placed.X, placed.Y = placeCorner(place, placed, surroundings.stage)
	return placed
}

func clampCoord(value float64, low float64, high float64) float64 {
	if high < low {
		return low
	}
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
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

func placeCorner(place script.Place, placed _Box, stage script.Size) (float64, float64) {
	var x, y float64
	if place.X != nil {
		x = float64(*place.X)
	}
	if place.Y != nil {
		y = float64(*place.Y)
	}
	spareWidth, spareHeight := float64(stage.Width)-placed.Width, float64(stage.Height)-placed.Height
	switch place.Of {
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
