package film

import (
	"testing"
	"time"
)

func TestACueLastsFromItsStepToTheNextOrToTheEndOfTheSpeech(test *testing.T) {
	plannedScreens := []PlannedScreen{
		{ScreenPlay: ScreenPlay{Stretches: []Stretch{
			{Length: 3 * time.Second, Steps: []StepPlay{{At: 0, Caption: "One."}, {At: 1200 * time.Millisecond, Caption: "Two."}}},
			{Length: 0, Linger: time.Second, Steps: []StepPlay{{At: 0}}},
		}}},
		{ScreenPlay: ScreenPlay{Stretches: []Stretch{
			{Length: 2 * time.Second, Steps: []StepPlay{{At: 0, Caption: "Three."}}},
		}}},
	}
	playeds := []Played{
		{StretchStarts: []time.Duration{100 * time.Millisecond, 3500 * time.Millisecond}},
		{StretchStarts: []time.Duration{200 * time.Millisecond}},
	}
	assembly := Assembly{Chunks: []Chunk{{Length: 5 * time.Second}, {Length: 3 * time.Second}}}

	cues := assembly.captionCues(plannedScreens, playeds)

	expected := []_CaptionCue{
		{start: 100 * time.Millisecond, end: 1300 * time.Millisecond, text: "One."},
		{start: 1300 * time.Millisecond, end: 3100 * time.Millisecond, text: "Two."},
		{start: 5200 * time.Millisecond, end: 7200 * time.Millisecond, text: "Three."},
	}
	if len(cues) != len(expected) {
		test.Fatalf("got %+v", cues)
	}
	for index := range expected {
		if cues[index] != expected[index] {
			test.Errorf("cue %d is %+v, expected %+v", index, cues[index], expected[index])
		}
	}
}

func TestCuesAreWrittenAsWebVtt(test *testing.T) {
	written := writeWebVtt([]_CaptionCue{
		{start: 100 * time.Millisecond, end: 1300 * time.Millisecond, text: "Üks."},
		{start: 61*time.Minute + 2*time.Second + 30*time.Millisecond, end: 61*time.Minute + 4*time.Second, text: "Kaks."},
	})

	expected := "WEBVTT\n\n00:00:00.100 --> 00:00:01.300\nÜks.\n\n01:01:02.030 --> 01:01:04.000\nKaks.\n"
	if written != expected {
		test.Errorf("got\n%s", written)
	}
}

func TestAStepThatWaitedForASoundKeepsOneCue(test *testing.T) {
	plannedScreens := []PlannedScreen{{ScreenPlay: ScreenPlay{Stretches: []Stretch{
		{Length: time.Second, Linger: time.Second, Steps: []StepPlay{{Caption: "One two."}}},
		{Length: 2 * time.Second, Steps: []StepPlay{{Caption: "One two.", Continues: true}, {At: 1500 * time.Millisecond, Caption: "Three."}}},
	}}}}
	playeds := []Played{{StretchStarts: []time.Duration{0, 2 * time.Second}}}
	assembly := Assembly{Chunks: []Chunk{{Length: 4 * time.Second}}}

	cues := assembly.captionCues(plannedScreens, playeds)

	if len(cues) != 2 || cues[0] != (_CaptionCue{start: 0, end: 3500 * time.Millisecond, text: "One two."}) || cues[1].text != "Three." {
		test.Errorf("got %+v", cues)
	}
}

func TestAScreenLastsInTheFilmForTheWholeFramesItsPlayFills(test *testing.T) {
	frameRate := FrameRate(30)

	if frames := frameRate.FramesIn(1016 * time.Millisecond); frames != 30 {
		test.Errorf("1.016s at thirty a second fills %d frames", frames)
	}
	if length := frameRate.Rounded(1020 * time.Millisecond); length != 31*time.Second/30 {
		test.Errorf("1.020s at thirty a second lasts %s in the film", length)
	}
}
