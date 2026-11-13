package ffmpeg

import (
	"testing"
	"time"
)

func TestAFrameIsCopiedUntilTheNextOneArrives(test *testing.T) {
	pace := _Pace{frameRate: 10}

	copies := []int{
		pace.countCopiesOfPreviousFrame(0),
		pace.countCopiesOfPreviousFrame(time.Second),
		pace.countCopiesOfPreviousFrame(1500 * time.Millisecond),
	}

	if copies[0] != 0 || copies[1] != 10 || copies[2] != 5 {
		test.Errorf("got %v copies", copies)
	}
}

func TestFramesFasterThanTheFilmReplaceEachOther(test *testing.T) {
	pace := _Pace{frameRate: 30}
	pace.countCopiesOfPreviousFrame(0)

	total := 0
	for index := 1; index <= 60; index++ {
		total += pace.countCopiesOfPreviousFrame(time.Duration(index) * time.Second / 60)
	}

	if total != 30 {
		test.Errorf("a second of sixty frames became %d frames at thirty a second", total)
	}
}

func TestRoundingNeverDriftsTheFilmFromTheClock(test *testing.T) {
	pace := _Pace{frameRate: 30}
	pace.countCopiesOfPreviousFrame(0)

	total := 0
	for index := 1; index <= 700; index++ {
		total += pace.countCopiesOfPreviousFrame(time.Duration(index) * 143 * time.Millisecond)
	}

	if total != 3003 {
		test.Errorf("100.1 seconds became %d frames at thirty a second", total)
	}
}
