package stage

import (
	"testing"

	"github.com/gleno/moviefilm/internal/script"
)

var (
	stageSize = script.Size{Width: 640, Height: 360}
	anchor    = _Box{X: 300, Y: 200, Width: 100, Height: 40}
	inlaySize = script.Size{Width: 200, Height: 80}
)

func TestAPopoverSitsBesideItsAnchorWithAGap(test *testing.T) {
	for side, expected := range map[script.Side]_Box{
		script.Above: {X: 250, Y: 200 - 80 - popoverGap, Width: 200, Height: 80},
		script.Below: {X: 250, Y: 240 + popoverGap, Width: 200, Height: 80},
		script.Left:  {X: 300 - 200 - popoverGap, Y: 180, Width: 200, Height: 80},
		script.Right: {X: 400 + popoverGap, Y: 180, Width: 200, Height: 80},
	} {
		place := script.Place{Size: inlaySize, Popover: &script.Popover{Side: side}}
		if placed := placeBox(place, _Surroundings{stage: stageSize, anchor: &anchor}); placed != expected {
			test.Errorf("%s: placed at %+v, expected %+v", side, placed, expected)
		}
	}
}

func TestAPopoverClampsToStageBoundsByDefault(test *testing.T) {
	nearTop := _Box{X: 10, Y: 10, Width: 40, Height: 20}
	clamped := placeBox(script.Place{Size: inlaySize, Popover: &script.Popover{Side: script.Above}}, _Surroundings{stage: stageSize, anchor: &nearTop})
	if clamped.X != 0 || clamped.Y != 0 {
		test.Errorf("clamped popover placed at %+v, expected (0, 0)", clamped)
	}
	noClamp := false
	unclamped := placeBox(script.Place{Size: inlaySize, Popover: &script.Popover{Side: script.Above, Clamp: &noClamp}}, _Surroundings{stage: stageSize, anchor: &nearTop})
	if unclamped.X >= 0 || unclamped.Y >= 0 {
		test.Errorf("unclamped popover placed at %+v, expected negative coordinates", unclamped)
	}
}

func TestACornerPlaceIsMeasuredFromItsCorner(test *testing.T) {
	x, y := 40, 30
	for corner, expected := range map[script.Corner]_Box{
		script.TopLeft:     {X: 40, Y: 30, Width: 200, Height: 80},
		script.TopRight:    {X: 640 - 200 - 40, Y: 30, Width: 200, Height: 80},
		script.BottomLeft:  {X: 40, Y: 360 - 80 - 30, Width: 200, Height: 80},
		script.BottomRight: {X: 640 - 200 - 40, Y: 360 - 80 - 30, Width: 200, Height: 80},
		script.Center:      {X: 220 + 40, Y: 140 + 30, Width: 200, Height: 80},
	} {
		place := script.Place{Size: inlaySize, Of: corner, X: &x, Y: &y}
		if placed := placeBox(place, _Surroundings{stage: stageSize}); placed != expected {
			test.Errorf("%s: placed at %+v, expected %+v", corner, placed, expected)
		}
	}
}
