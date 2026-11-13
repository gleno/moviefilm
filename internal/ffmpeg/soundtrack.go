package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gleno/fault"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/sound"
)

const (
	silenceSource = "anullsrc=r=44100:cl=stereo"
	layersPerMix  = 24
)

type _Soundtrack struct {
	workshop string
	length   time.Duration
}

type _Layer struct {
	path      string
	at        time.Duration
	volume    float64
	bedLength time.Duration
	loops     bool
	fadeIn    time.Duration
	fadeOut   time.Duration
}

type _BedSpan struct {
	bed         *film.Bed
	startOffset time.Duration
	endOffset   time.Duration
}

func spansUnder(chunks []film.Chunk) []_BedSpan {
	var spans []_BedSpan
	var started time.Duration
	for _, chunk := range chunks {
		ends := started + chunk.Length
		if chunk.Bed != nil {
			if last := len(spans) - 1; last >= 0 && spans[last].bed == chunk.Bed && spans[last].endOffset == started {
				spans[last].endOffset = ends
			} else {
				spans = append(spans, _BedSpan{bed: chunk.Bed, startOffset: started, endOffset: ends})
			}
		}
		started = ends
	}
	return spans
}

func (soundtrack _Soundtrack) layersOf(chunks []film.Chunk) ([]_Layer, error) {
	var layers []_Layer
	var started time.Duration
	for index, chunk := range chunks {
		for _, placed := range chunk.PlacedCues {
			if placed.At < 0 {
				return nil, fault.Errorf("ffmpeg: a sound of chunk %d is placed %s before the chunk starts", index, -placed.At)
			}
			path, err := soundtrack.write(placed.Clip, len(layers))
			if err != nil {
				return nil, err
			}
			layers = append(layers, _Layer{path: path, at: started + placed.At, volume: placed.Volume})
		}
		started += chunk.Length
	}
	for _, span := range spansUnder(chunks) {
		path, err := soundtrack.write(span.bed.Clip, len(layers))
		if err != nil {
			return nil, err
		}
		layers = append(layers, span.layerFrom(path))
	}
	return layers, nil
}

func (span _BedSpan) layerFrom(path string) _Layer {
	length := span.endOffset - span.startOffset
	return _Layer{
		path:      path,
		at:        span.startOffset,
		volume:    span.bed.Volume,
		bedLength: length,
		loops:     span.bed.Loop,
		fadeIn:    min(time.Duration(span.bed.Fade.In), length),
		fadeOut:   min(time.Duration(span.bed.Fade.Out), length),
	}
}

func (soundtrack _Soundtrack) write(clip sound.Clip, number int) (string, error) {
	path := filepath.Join(soundtrack.workshop, fmt.Sprintf("sound-%04d.%s", number, clip.Format))
	return path, fault.Wrap(os.WriteFile(path, clip.Audio, 0o644), "ffmpeg: writing a sound")
}

func (soundtrack _Soundtrack) mix(ctx context.Context, layers []_Layer, mixed string) error {
	if len(layers) > layersPerMix {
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

func (soundtrack _Soundtrack) mixInParts(ctx context.Context, layers []_Layer, mixed string) error {
	var parts []_Layer
	for part := range slices.Chunk(layers, layersPerMix) {
		path := fmt.Sprintf("%s-part-%03d.wav", strings.TrimSuffix(mixed, ".wav"), len(parts))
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
	if layer.bedLength > 0 {
		steps = append(steps, "atrim=duration="+secondsOf(layer.bedLength))
	}
	if layer.fadeIn > 0 {
		steps = append(steps, "afade=t=in:d="+secondsOf(layer.fadeIn))
	}
	if layer.fadeOut > 0 {
		steps = append(steps, fmt.Sprintf("afade=t=out:st=%s:d=%s", secondsOf(layer.bedLength-layer.fadeOut), secondsOf(layer.fadeOut)))
	}
	steps = append(steps, "volume="+strconv.FormatFloat(layer.volume, 'f', 4, 64), fmt.Sprintf("adelay=%d:all=1", layer.at.Milliseconds()))
	return strings.Join(steps, ",")
}

func secondsOf(length time.Duration) string {
	return strconv.FormatFloat(length.Seconds(), 'f', 6, 64)
}
