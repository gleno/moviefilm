package stage

import (
	"bytes"
	"testing"
)

const (
	closesBlueScreen       = 0
	turnsFromYellowToGreen = 1
	swatchX, swatchY       = 320, 100
	framesOfTheOpening     = 6
)

func TestAScreenOpensOnThePictureTheScreenBeforeItClosedOn(test *testing.T) {
	opened := openStage(test, false)
	before, err := opened.play(opened.plan(test, closesBlueScreen))
	if err != nil {
		test.Fatal(err)
	}
	following := opened.plan(test, turnsFromYellowToGreen)
	following.OpensOn = before.played.Closing

	after, err := opened.play(following)
	if err != nil {
		test.Fatal(err)
	}

	if first := after.recorded.colorAt(test, 0, swatchX, swatchY); !isBlue(first) {
		test.Errorf("the first frame is %v, not the blue the screen before closed on", first)
	}
	if last := after.recorded.colorAt(test, -1, swatchX, swatchY); !isGreen(last) {
		test.Errorf("the last frame is %v, not the green the page turned", last)
	}
}

func TestTheOpeningPictureDissolvesIntoTheScreen(test *testing.T) {
	opened := openStage(test, false)
	before, err := opened.play(opened.plan(test, closesBlueScreen))
	if err != nil {
		test.Fatal(err)
	}
	following := opened.plan(test, turnsFromYellowToGreen)
	following.OpensOn = before.played.Closing

	after, err := opened.play(following)
	if err != nil {
		test.Fatal(err)
	}

	var blues []uint8
	for frame := range framesOfTheOpening {
		blues = append(blues, after.recorded.colorAt(test, frame, swatchX, swatchY).B)
	}
	for frame := 1; frame < len(blues); frame++ {
		if blues[frame] >= blues[frame-1] {
			test.Fatalf("the blue of the opening frames is %v: it does not fade a little with every frame", blues)
		}
	}
}

func TestAPlayedScreenKeepsThePictureItClosedOn(test *testing.T) {
	filmed := mustPlayScreen(test, closesBlueScreen)

	frames := filmed.recorded.frames
	if !bytes.Equal(filmed.played.Closing, frames[len(frames)-1].Jpeg) {
		test.Errorf("the closing picture is %d bytes and is not the last filmed frame", len(filmed.played.Closing))
	}
}

func TestAScreenWithNothingBeforeItOpensOnItsOwnPicture(test *testing.T) {
	filmed := mustPlayScreen(test, turnsFromYellowToGreen)

	if first := filmed.recorded.colorAt(test, 0, swatchX, swatchY); !isYellow(first) {
		test.Errorf("the first frame is %v, not the yellow page", first)
	}
}
