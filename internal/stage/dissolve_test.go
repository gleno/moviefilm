package stage

import (
	"bytes"
	"testing"
	"time"

	"github.com/gleno/moviefilm/internal/script"
)

const (
	closesBlueScene        = 0
	turnsFromYellowToGreen = 1
	swatchX, swatchY       = 320, 100
	framesOfTheOpening     = 6
)

func TestASceneWithDissolveOpensOnThePictureTheSceneBeforeItClosedOn(test *testing.T) {
	opened := openStage(test, false)
	before, err := opened.play(opened.plan(test, closesBlueScene))
	if err != nil {
		test.Fatal(err)
	}
	following := opened.plan(test, turnsFromYellowToGreen)
	following.OpensOn = before.played.Closing
	following.Scene.Transition = &script.Transition{Kind: script.TransitionDissolve, Duration: script.Duration(200 * time.Millisecond)}

	after, err := opened.play(following)
	if err != nil {
		test.Fatal(err)
	}

	if first := after.recorded.colorAt(test, 0, swatchX, swatchY); !isBlue(first) {
		test.Errorf("the first frame is %v, not the blue the scene before closed on", first)
	}
	if last := after.recorded.colorAt(test, -1, swatchX, swatchY); !isGreen(last) {
		test.Errorf("the last frame is %v, not the green the page turned", last)
	}
}

func TestTheOpeningPictureDissolvesIntoTheScene(test *testing.T) {
	opened := openStage(test, false)
	before, err := opened.play(opened.plan(test, closesBlueScene))
	if err != nil {
		test.Fatal(err)
	}
	following := opened.plan(test, turnsFromYellowToGreen)
	following.OpensOn = before.played.Closing
	following.Scene.Transition = &script.Transition{Kind: script.TransitionDissolve, Duration: script.Duration(200 * time.Millisecond)}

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

func TestAPlayedSceneKeepsThePictureItClosedOn(test *testing.T) {
	filmed := mustPlayScene(test, closesBlueScene)

	frames := filmed.recorded.frames
	if !bytes.Equal(filmed.played.Closing, frames[len(frames)-1].Jpeg) {
		test.Errorf("the closing picture is %d bytes and is not the last filmed frame", len(filmed.played.Closing))
	}
}

func TestASceneDefaultsToCutOpeningDirectlyOnItsOwnPicture(test *testing.T) {
	opened := openStage(test, false)
	before, err := opened.play(opened.plan(test, closesBlueScene))
	if err != nil {
		test.Fatal(err)
	}
	following := opened.plan(test, turnsFromYellowToGreen)
	following.OpensOn = before.played.Closing

	after, err := opened.play(following)
	if err != nil {
		test.Fatal(err)
	}

	if first := after.recorded.colorAt(test, 0, swatchX, swatchY); !isYellow(first) {
		test.Errorf("the first frame is %v, not the yellow page on a cut", first)
	}
}
