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
