package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/wave"
)

const (
	silenceSource = "anullsrc=r=44100:cl=stereo"
	layersPerMix  = 24
)

type _Soundtrack struct {
	workshop        string
	length          time.Duration
	partNumber      int
	maxLayersPerMix int
}

type _Layer struct {
	path         string
	at           time.Duration
	volume       float64
	trimStart    time.Duration
	trimEnd      time.Duration
	bedLength    time.Duration
	startOffset  time.Duration
	loops        bool
	fadeIn       time.Duration
	fadeOut      time.Duration
	fadeOutStart time.Duration
}

type _TrackSpan struct {
	track       *film.Track
	startOffset time.Duration
	endOffset   time.Duration
}

func spansUnder(chunks []film.Chunk) []_TrackSpan {
	var spans []_TrackSpan
	active := map[*film.Track]int{}
	var started time.Duration
	for _, chunk := range chunks {
		ends := started + chunk.Length
		nextActive := map[*film.Track]int{}
		for _, track := range chunk.Tracks {
			if track == nil || track.End == script.EndExit {
				continue
			}
			if spanIndex, isOpen := active[track]; isOpen && spans[spanIndex].endOffset == started {
				spans[spanIndex].endOffset = ends
				nextActive[track] = spanIndex
			} else {
				nextActive[track] = len(spans)
				spans = append(spans, _TrackSpan{track: track, startOffset: started, endOffset: ends})
			}
		}
		active = nextActive
		started = ends
	}
	return spans
}

func (soundtrack *_Soundtrack) layersOf(ctx context.Context, chunks []film.Chunk) ([]_Layer, error) {
	var layers []_Layer
	var started time.Duration
	for _, chunk := range chunks {
		for _, placed := range chunk.PlacedCues {
			if len(placed.Clip.Audio) == 0 {
				continue
			}
			at := started + placed.At
			trimStart := placed.TrimStart
			if placed.At < 0 {
				trimStart += -placed.At
				at = started
			}
			path, err := soundtrack.write(placed.Clip, len(layers))
			if err != nil {
				return nil, err
			}
			layers = append(layers, _Layer{
				path:      path,
				at:        at,
				volume:    placed.Volume,
				trimStart: trimStart,
				trimEnd:   placed.TrimEnd,
			})
		}
		for _, track := range chunk.Tracks {
			if track == nil || track.End != script.EndExit || len(track.Clip.Audio) == 0 || chunk.Length <= 0 {
				continue
			}
			path, err := soundtrack.write(track.Clip, len(layers))
			if err != nil {
				return nil, err
			}
			clipDuration, err := probeAudioDuration(ctx, path)
			if err != nil {
				return nil, err
			}
			effectiveDuration := min(clipDuration, chunk.Length)
			if effectiveDuration <= 0 {
				continue
			}
			fadeIn := min(time.Duration(track.Fade.In), effectiveDuration)
			if track.OmitFadeIn {
				fadeIn = 0
			}
			fadeOut := min(time.Duration(track.Fade.Out), effectiveDuration)
			if track.OmitFadeOut {
				fadeOut = 0
			}
			layer := _Layer{
				path:         path,
				volume:       track.Volume,
				fadeIn:       fadeIn,
				fadeOut:      fadeOut,
				fadeOutStart: effectiveDuration - fadeOut,
			}
			if clipDuration > chunk.Length {
				layer.at = started
				layer.trimStart = clipDuration - chunk.Length
				layer.trimEnd = clipDuration
			} else {
				layer.at = started + (chunk.Length - clipDuration)
			}
			layers = append(layers, layer)
		}
		started += chunk.Length
	}
	for _, span := range spansUnder(chunks) {
		if len(span.track.Clip.Audio) == 0 || span.endOffset <= span.startOffset {
			continue
		}
		path, err := soundtrack.write(span.track.Clip, len(layers))
		if err != nil {
			return nil, err
		}
		layers = append(layers, span.layerFrom(path))
	}
	return layers, nil
}

func probeAudioDuration(ctx context.Context, path string) (time.Duration, error) {
	output, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", path).Output()
	if err != nil {
		return 0, fault.Wrap(err, "ffprobe: reading audio duration")
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(string(output)), 64)
	if err != nil {
		return 0, fault.Wrap(err, "ffprobe: parsing audio duration")
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

func (span _TrackSpan) layerFrom(path string) _Layer {
	length := span.endOffset - span.startOffset
	fadeIn := min(time.Duration(span.track.Fade.In), length)
	if span.track.OmitFadeIn {
		fadeIn = 0
	}
	fadeOut := min(time.Duration(span.track.Fade.Out), length)
	if span.track.OmitFadeOut {
		fadeOut = 0
	}
	return _Layer{
		path:         path,
		at:           span.startOffset,
		volume:       span.track.Volume,
		bedLength:    length,
		startOffset:  span.track.StartOffset,
		loops:        span.track.Loop,
		fadeIn:       fadeIn,
		fadeOut:      fadeOut,
		fadeOutStart: length - fadeOut,
	}
}

func (soundtrack *_Soundtrack) write(clip sound.Clip, number int) (string, error) {
	path := filepath.Join(soundtrack.workshop, fmt.Sprintf("sound-%04d.%s", number, clip.Format))
	return path, fault.Wrap(os.WriteFile(path, clip.Audio, 0o644), "ffmpeg: writing a sound")
}

func (soundtrack *_Soundtrack) batchLimit() int {
	if soundtrack.maxLayersPerMix > 0 {
		return soundtrack.maxLayersPerMix
	}
	return layersPerMix
}

func (soundtrack *_Soundtrack) mix(ctx context.Context, layers []_Layer, mixed string) error {
	if soundtrack.length <= 0 {
		return fault.Wrap(os.WriteFile(mixed, wave.Silence(10*time.Millisecond), 0o644), "ffmpeg: writing silent soundtrack")
	}
	if len(layers) > soundtrack.batchLimit() {
		return soundtrack.mixInParts(ctx, layers, mixed)
	}
	arguments := []string{"-f", "lavfi", "-t", secondsOf(soundtrack.length), "-i", silenceSource}
	inputs := "[0:a]"
	var filters []string
	for index, layer := range layers {
		arguments = append(arguments, "-i", layer.path)
		placed := fmt.Sprintf("[layer%d]", index)
		filters = append(filters, fmt.Sprintf("[%d:a]%s%s", index+1, layer.filter(), placed))
		inputs += placed
	}
	filters = append(filters, fmt.Sprintf("%samix=inputs=%d:normalize=0:dropout_transition=0:duration=first[soundtrack]", inputs, len(layers)+1))
	arguments = append(arguments, "-filter_complex", strings.Join(filters, ";"), "-map", "[soundtrack]", "-c:a", "pcm_f32le", "-ar", "44100", "-ac", "2", mixed)
	return run(ctx, arguments...)
}

func (soundtrack *_Soundtrack) mixInParts(ctx context.Context, layers []_Layer, mixed string) error {
	var parts []_Layer
	for part := range slices.Chunk(layers, soundtrack.batchLimit()) {
		soundtrack.partNumber++
		path := filepath.Join(soundtrack.workshop, fmt.Sprintf("part-%06d.wav", soundtrack.partNumber))
		if err := soundtrack.mix(ctx, part, path); err != nil {
			return err
		}
		parts = append(parts, _Layer{path: path, volume: 1})
	}
	return soundtrack.mix(ctx, parts, mixed)
}

func (layer _Layer) filter() string {
	steps := []string{"aresample=44100", "aformat=sample_fmts=fltp:channel_layouts=stereo"}
	if layer.loops {
		steps = append(steps, "aloop=loop=-1:size=2147483647")
	}
	if layer.trimStart > 0 || layer.trimEnd > 0 {
		var parts []string
		if layer.trimStart > 0 {
			parts = append(parts, "start="+secondsOf(layer.trimStart))
		}
		if layer.trimEnd > 0 {
			parts = append(parts, "end="+secondsOf(layer.trimEnd))
		}
		steps = append(steps, "atrim="+strings.Join(parts, ":"), "asetpts=PTS-STARTPTS")
	}
	if layer.bedLength > 0 {
		if layer.startOffset > 0 {
			steps = append(steps, fmt.Sprintf("atrim=start=%s:duration=%s", secondsOf(layer.startOffset), secondsOf(layer.bedLength)), "asetpts=PTS-STARTPTS")
		} else {
			steps = append(steps, "atrim=duration="+secondsOf(layer.bedLength))
		}
	}
	if layer.fadeIn > 0 {
		steps = append(steps, "afade=t=in:d="+secondsOf(layer.fadeIn))
	}
	if layer.fadeOut > 0 {
		steps = append(steps, fmt.Sprintf("afade=t=out:st=%s:d=%s", secondsOf(layer.fadeOutStart), secondsOf(layer.fadeOut)))
	}
	steps = append(steps, "volume="+strconv.FormatFloat(layer.volume, 'f', 4, 64), fmt.Sprintf("adelay=%d:all=1", layer.at.Milliseconds()))
	return strings.Join(steps, ",")
}

func secondsOf(length time.Duration) string {
	return strconv.FormatFloat(length.Seconds(), 'f', 6, 64)
}
