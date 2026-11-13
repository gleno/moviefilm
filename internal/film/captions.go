package film

import (
	"fmt"
	"strings"
	"time"
)

type _CaptionCue struct {
	start time.Duration
	end   time.Duration
	text  string
}

func (assembly Assembly) captionCues(plannedScreens []PlannedScreen, playeds []Played) []_CaptionCue {
	var cues []_CaptionCue
	var screenStarted time.Duration
	for screen, plannedScreen := range plannedScreens {
		for index, stretch := range plannedScreen.ScreenPlay.Stretches {
			stretchCues := stretch.makeCues(screenStarted + playeds[screen].StretchStarts[index])
			if stretch.Steps[0].Continues && len(cues) > 0 && len(stretchCues) > 0 {
				cues[len(cues)-1].end = stretchCues[0].end
				stretchCues = stretchCues[1:]
			}
			cues = append(cues, stretchCues...)
		}
		screenStarted += assembly.Chunks[screen].Length
	}
	return cues
}

func (stretch Stretch) makeCues(stretchStart time.Duration) []_CaptionCue {
	var cues []_CaptionCue
	for index, stepPlay := range stretch.Steps {
		if stepPlay.Caption == "" {
			continue
		}
		ends := stretch.Length
		if index+1 < len(stretch.Steps) {
			ends = stretch.Steps[index+1].At
		}
		cues = append(cues, _CaptionCue{start: stretchStart + stepPlay.At, end: stretchStart + ends, text: stepPlay.Caption})
	}
	return cues
}

func writeWebVtt(cues []_CaptionCue) string {
	var written strings.Builder
	written.WriteString("WEBVTT\n")
	for _, cue := range cues {
		fmt.Fprintf(&written, "\n%s --> %s\n%s\n", formatClock(cue.start), formatClock(cue.end), cue.text)
	}
	return written.String()
}

func formatClock(at time.Duration) string {
	milliseconds := at.Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d.%03d", milliseconds/3_600_000, milliseconds/60_000%60, milliseconds/1000%60, milliseconds%1000)
}
