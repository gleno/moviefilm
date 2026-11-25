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

func (assembly Assembly) captionCues(plannedScenes []PlannedScene, playeds []Played) []_CaptionCue {
	var cues []_CaptionCue
	var sceneStarted time.Duration
	for sceneIndex, plannedScene := range plannedScenes {
		chunkLength := assembly.Chunks[sceneIndex].Length
		played := playeds[sceneIndex]
		sceneStartCueCount := len(cues)
		for stretchIndex, stretch := range plannedScene.ScenePlay.Stretches {
			stretchStart, wasPlayed := played.StretchStarts[stretchIndex]
			if !wasPlayed {
				continue
			}
			stretchEnd := stretchStart + stretch.Length
			if filmedEnd, hasEnd := played.StretchEnds[stretchIndex]; hasEnd && filmedEnd < stretchEnd {
				stretchEnd = filmedEnd
			}
			stretchCues := stretch.makeCues(sceneStarted, stretchStart, stretchEnd, chunkLength)
			if len(stretch.Steps) > 0 && stretch.Steps[0].Continues && len(cues) > sceneStartCueCount && len(stretchCues) > 0 && cues[len(cues)-1].text == stretchCues[0].text {
				cues[len(cues)-1].end = stretchCues[0].end
				stretchCues = stretchCues[1:]
			}
			cues = append(cues, stretchCues...)
		}
		sceneStarted += chunkLength
	}
	return cues
}

func (stretch Stretch) makeCues(sceneStarted time.Duration, stretchStart time.Duration, stretchEnd time.Duration, chunkLength time.Duration) []_CaptionCue {
	var cues []_CaptionCue
	for index, stepPlay := range stretch.Steps {
		if stepPlay.Caption == "" {
			continue
		}
		ends := stretchEnd - stretchStart
		for next := index + 1; next < len(stretch.Steps); next++ {
			if stretch.Steps[next].Speaks {
				ends = min(ends, stretch.Steps[next].At)
				break
			}
		}
		start := stretchStart + stepPlay.At
		end := stretchStart + ends
		if end <= 0 || start >= chunkLength {
			continue
		}
		start = max(start, 0)
		end = min(end, chunkLength)
		if end <= start {
			continue
		}
		cues = append(cues, _CaptionCue{start: sceneStarted + start, end: sceneStarted + end, text: stepPlay.Caption})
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
