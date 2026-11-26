package script

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gleno/fault"
)

type Point struct {
	Anchor    string
	Offset    time.Duration
	HasAnchor bool
}

type Range struct {
	From       *Point
	To         *Point
	RelativeTo *time.Duration
	Scene      string
}

func ParseSize(written string) (Size, error) {
	trimmed := strings.TrimSpace(strings.ToLower(written))
	widthStr, heightStr, ok := strings.Cut(trimmed, "x")
	if !ok {
		return Size{}, fault.Errorf("invalid size %q: expected WxH", written)
	}
	width, err1 := strconv.Atoi(strings.TrimSpace(widthStr))
	height, err2 := strconv.Atoi(strings.TrimSpace(heightStr))
	if err1 != nil || err2 != nil || width <= 0 || height <= 0 {
		return Size{}, fault.Errorf("invalid size %q: width and height must be positive integers", written)
	}
	return Size{Width: width, Height: height}, nil
}

func ParsePoint(written string) (Point, error) {
	trimmed := strings.TrimSpace(written)
	if trimmed == "" {
		return Point{}, fault.Errorf("point is empty")
	}
	if trimmed == "0" {
		return Point{Anchor: "start", HasAnchor: true}, nil
	}
	if clock, ok, err := parseClock(trimmed); ok {
		if err != nil {
			return Point{}, err
		}
		return Point{Offset: clock}, nil
	}
	if duration, err := parseUnsignedDuration(trimmed); err == nil {
		return Point{Offset: duration}, nil
	}
	if anchor, offset, ok := splitAnchorOffset(trimmed); ok {
		if !identifierPattern.MatchString(anchor) {
			return Point{}, fault.Errorf("%q is not a valid point", written)
		}
		return Point{Anchor: anchor, Offset: offset, HasAnchor: true}, nil
	}
	if identifierPattern.MatchString(trimmed) {
		return Point{Anchor: trimmed, HasAnchor: true}, nil
	}
	return Point{}, fault.Errorf("%q is not a point such as callout, callout+300ms, 10s or 5:12", written)
}

func ParseRange(written string) (Range, error) {
	trimmed := strings.TrimSpace(written)
	if trimmed == "" {
		return Range{}, fault.Errorf("range is empty")
	}
	left, right, hasRange := strings.Cut(trimmed, "..")
	if !hasRange {
		if !identifierPattern.MatchString(trimmed) || IsReservedIdentifier(trimmed) {
			return Range{}, fault.Errorf("%q is not a range such as a..b, ..10s or a scene id", written)
		}
		return Range{Scene: trimmed}, nil
	}
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	var parsed Range
	if left != "" {
		from, err := ParsePoint(left)
		if err != nil {
			return Range{}, err
		}
		parsed.From = &from
	}
	if right != "" {
		if after, isRelative := strings.CutPrefix(right, "+"); isRelative {
			duration, err := parseUnsignedDuration(after)
			if err != nil || duration <= 0 {
				return Range{}, fault.Errorf("%q is not a positive relative range offset such as +4s", right)
			}
			parsed.RelativeTo = &duration
		} else {
			to, err := ParsePoint(right)
			if err != nil {
				return Range{}, err
			}
			if to.HasAnchor && to.Anchor == "here" {
				return Range{}, fault.Errorf("%q cannot end at \"here\"", written)
			}
			parsed.To = &to
		}
	}
	return parsed, nil
}

func parseUnsignedDuration(text string) (time.Duration, error) {
	if text == "" || text == "0" || strings.HasPrefix(text, "+") || strings.HasPrefix(text, "-") {
		return 0, fault.Errorf("%q is not a positive duration", text)
	}
	duration, err := time.ParseDuration(text)
	if err != nil || duration < 0 {
		return 0, fault.Errorf("%q is not a duration", text)
	}
	return duration, nil
}

const (
	maxClockHours   = int64(math.MaxInt64 / time.Hour)
	maxClockMinutes = int64(math.MaxInt64 / time.Minute)
)

func parseClock(text string) (time.Duration, bool, error) {
	if !strings.Contains(text, ":") {
		return 0, false, nil
	}
	parts := strings.Split(text, ":")
	if len(parts) != 2 && len(parts) != 3 {
		return 0, true, fault.Errorf("%q is not a clock time such as 5:12 or 1:02:03", text)
	}
	var hours int64
	index := 0
	if len(parts) == 3 {
		parsedHours, ok := parseClockDigits(parts[0])
		if !ok || parsedHours > maxClockHours {
			return 0, true, fault.Errorf("%q is not a clock time", text)
		}
		hours = parsedHours
		index = 1
	}
	minutes, ok := parseClockDigits(parts[index])
	if !ok || (len(parts) == 3 && minutes >= 60) || (len(parts) == 2 && minutes > maxClockMinutes) {
		return 0, true, fault.Errorf("%q is not a clock time", text)
	}
	secondsDuration, ok := parseClockSeconds(parts[index+1])
	if !ok {
		return 0, true, fault.Errorf("%q is not a clock time", text)
	}
	total := time.Duration(hours) * time.Hour
	minutesDuration := time.Duration(minutes) * time.Minute
	if total > time.Duration(math.MaxInt64)-minutesDuration {
		return 0, true, fault.Errorf("%q is not a clock time", text)
	}
	total += minutesDuration
	if total > time.Duration(math.MaxInt64)-secondsDuration {
		return 0, true, fault.Errorf("%q is not a clock time", text)
	}
	total += secondsDuration
	return total, true, nil
}

func parseClockDigits(part string) (int64, bool) {
	if part == "" {
		return 0, false
	}
	for index := range len(part) {
		if part[index] < '0' || part[index] > '9' {
			return 0, false
		}
	}
	value, err := strconv.ParseInt(part, 10, 64)
	if err != nil || value < 0 {
		return 0, false
	}
	return value, true
}

func parseClockSeconds(part string) (time.Duration, bool) {
	if part == "" {
		return 0, false
	}
	hasDot := false
	hasDigit := false
	for index := range len(part) {
		ch := part[index]
		switch {
		case ch >= '0' && ch <= '9':
			hasDigit = true
		case ch == '.' && !hasDot:
			hasDot = true
		default:
			return 0, false
		}
	}
	if !hasDigit {
		return 0, false
	}
	seconds, err := strconv.ParseFloat(part, 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || seconds >= 60 {
		return 0, false
	}
	duration := time.Duration(seconds * float64(time.Second))
	if duration < 0 || duration >= time.Minute {
		return 0, false
	}
	return duration, true
}

func splitAnchorOffset(text string) (string, time.Duration, bool) {
	for index := len(text) - 1; index > 0; index-- {
		sign := text[index]
		if sign != '+' && sign != '-' {
			continue
		}
		suffix := text[index+1:]
		if suffix == "" || suffix[0] < '0' || suffix[0] > '9' {
			continue
		}
		duration, err := parseUnsignedDuration(suffix)
		if err != nil {
			continue
		}
		if sign == '-' {
			duration = -duration
		}
		return text[:index], duration, true
	}
	return "", 0, false
}
