package film

import (
	"strings"
	"testing"
	"time"
)

func TestCaptionsClipToPlayedRange(test *testing.T) {
	planned := []PlannedScene{{
		ScenePlay: ScenePlay{
			Stretches: []Stretch{{
				Length: 4 * time.Second,
				Steps: []StepPlay{
					{At: 0, Speaks: true, Caption: "First"},
					{At: 2 * time.Second, Speaks: true, Caption: "Second"},
				},
			}},
		},
	}}
	playeds := []Played{{
		StretchStarts: map[int]time.Duration{0: -2 * time.Second},
		StretchEnds:   map[int]time.Duration{0: 1500 * time.Millisecond},
		Length:        1500 * time.Millisecond,
	}}
	assembly := Assembly{Chunks: []Chunk{{Length: 1500 * time.Millisecond}}}
	vtt := writeWebVtt(assembly.captionCues(planned, playeds))
	if strings.Contains(vtt, "First") {
		test.Fatalf("expected First to be clipped out:\n%s", vtt)
	}
	if !strings.Contains(vtt, "00:00:00.000 --> 00:00:01.500\nSecond") {
		test.Fatalf("unexpected vtt:\n%s", vtt)
	}
}

func TestContinuingCaptionDoesNotMergeAcrossScenesOrMismatchedText(test *testing.T) {
	planned := []PlannedScene{
		{
			ScenePlay: ScenePlay{
				Stretches: []Stretch{
					{
						Length: time.Second,
						Steps:  []StepPlay{{At: 0, Speaks: true, Caption: "Scene one."}},
					},
				},
			},
		},
		{
			ScenePlay: ScenePlay{
				Stretches: []Stretch{
					{
						Length: time.Second,
						Steps:  []StepPlay{{At: 0, Speaks: true, Continues: true, Caption: "Scene two."}},
					},
					{
						Length: time.Second,
						Steps:  []StepPlay{{At: 0, Speaks: true, Continues: true, Caption: "Different text."}},
					},
					{
						Length: time.Second,
						Steps:  []StepPlay{{At: 0, Speaks: true, Continues: true, Caption: "Different text."}},
					},
				},
			},
		},
	}
	playeds := []Played{
		{
			StretchStarts: map[int]time.Duration{0: 0},
			Length:        time.Second,
		},
		{
			StretchStarts: map[int]time.Duration{0: 0, 1: time.Second, 2: 2 * time.Second},
			Length:        3 * time.Second,
		},
	}
	assembly := Assembly{Chunks: []Chunk{{Length: time.Second}, {Length: 3 * time.Second}}}
	cues := assembly.captionCues(planned, playeds)
	if len(cues) != 3 {
		test.Fatalf("cues = %+v, want 3 separate cues", cues)
	}
	if cues[0].text != "Scene one." || cues[0].start != 0 || cues[0].end != time.Second {
		test.Errorf("cue[0] = %+v", cues[0])
	}
	if cues[1].text != "Scene two." || cues[1].start != time.Second || cues[1].end != 2*time.Second {
		test.Errorf("cue[1] = %+v", cues[1])
	}
	if cues[2].text != "Different text." || cues[2].start != 2*time.Second || cues[2].end != 4*time.Second {
		test.Errorf("cue[2] = %+v", cues[2])
	}
}
