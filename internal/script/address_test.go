package script

import (
	"testing"
	"time"
)

func TestParsePointAcceptsAnchorsOffsetsDurationsAndClockTimes(test *testing.T) {
	for _, tc := range []struct {
		written string
		want    Point
	}{
		{"0", Point{Anchor: "start", HasAnchor: true}},
		{"start", Point{Anchor: "start", HasAnchor: true}},
		{"here", Point{Anchor: "here", HasAnchor: true}},
		{"callout", Point{Anchor: "callout", HasAnchor: true}},
		{"callout-end", Point{Anchor: "callout-end", HasAnchor: true}},
		{"scene-0", Point{Anchor: "scene-0", HasAnchor: true}},
		{"step-0", Point{Anchor: "step-0", HasAnchor: true}},
		{"callout+0s", Point{Anchor: "callout", Offset: 0, HasAnchor: true}},
		{"callout+300ms", Point{Anchor: "callout", Offset: 300 * time.Millisecond, HasAnchor: true}},
		{"callout-end-200ms", Point{Anchor: "callout-end", Offset: -200 * time.Millisecond, HasAnchor: true}},
		{"scene-0-500ms", Point{Anchor: "scene-0", Offset: -500 * time.Millisecond, HasAnchor: true}},
		{"10s", Point{Offset: 10 * time.Second}},
		{"5:12", Point{Offset: 5*time.Minute + 12*time.Second}},
		{"0:05.5", Point{Offset: 5500 * time.Millisecond}},
		{"1:02:03", Point{Offset: time.Hour + 2*time.Minute + 3*time.Second}},
	} {
		got, err := ParsePoint(tc.written)
		if err != nil {
			test.Fatalf("ParsePoint(%q): %v", tc.written, err)
		}
		if got != tc.want {
			test.Errorf("ParsePoint(%q) = %+v, want %+v", tc.written, got, tc.want)
		}
	}
}

func TestParseRangeAcceptsIntervalsRelativeEndsAndSceneIds(test *testing.T) {
	got, err := ParseRange("callout..callout-end")
	if err != nil || got.From.Anchor != "callout" || got.To.Anchor != "callout-end" {
		test.Fatalf("callout..callout-end = %+v, %v", got, err)
	}

	got, err = ParseRange("..10s")
	if err != nil || got.From != nil || got.To.Offset != 10*time.Second {
		test.Fatalf("..10s = %+v, %v", got, err)
	}

	got, err = ParseRange("callout..+4s")
	if err != nil || got.From.Anchor != "callout" || got.RelativeTo == nil || *got.RelativeTo != 4*time.Second {
		test.Fatalf("callout..+4s = %+v, %v", got, err)
	}

	got, err = ParseRange("demo")
	if err != nil || got.Scene != "demo" {
		test.Fatalf("demo = %+v, %v", got, err)
	}

	got, err = ParseRange("here..demo-end")
	if err != nil || got.From.Anchor != "here" || got.To.Anchor != "demo-end" {
		test.Fatalf("here..demo-end = %+v, %v", got, err)
	}

	if _, err := ParseRange("here"); err == nil {
		test.Fatalf("bare reserved name should be rejected as scene range")
	}
}

func TestParsePointRejectsMalformedAndOverflowingClockTimes(test *testing.T) {
	for _, written := range []string{
		"0:NaN",
		"0:Inf",
		"0:-Inf",
		"+1:02",
		"-1:02",
		"1:+02",
		"1:02:+03",
		"1:02:-0",
		"0:1e1",
		"0:1E1",
		"2562048:00:00",
		"2562047:47:17",
		"153722868:00",
		"99999999999999999999:00",
		"callout+0",
	} {
		if point, err := ParsePoint(written); err == nil {
			test.Errorf("ParsePoint(%q) = %+v, want error", written, point)
		}
	}
}

func TestParseRangeTrimsSpacesAndRejectsZeroRelativeOrHereEnd(test *testing.T) {
	got, err := ParseRange(" callout .. +4s ")
	if err != nil || got.From == nil || got.From.Anchor != "callout" || got.RelativeTo == nil || *got.RelativeTo != 4*time.Second {
		test.Fatalf("trimmed relative range = %+v, %v", got, err)
	}

	got, err = ParseRange(" .. 10s ")
	if err != nil || got.From != nil || got.To == nil || got.To.Offset != 10*time.Second {
		test.Fatalf("trimmed open start range = %+v, %v", got, err)
	}

	for _, bad := range []string{
		"callout..+0s",
		"callout..+0ms",
		"callout..here",
		"callout..here+1s",
		"..here",
	} {
		if parsed, err := ParseRange(bad); err == nil {
			test.Errorf("ParseRange(%q) = %+v, want error", bad, parsed)
		}
	}
}
