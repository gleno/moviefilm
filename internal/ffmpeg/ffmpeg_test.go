package ffmpeg

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
)

var (
	red  = color.RGBA{R: 200, A: 255}
	blue = color.RGBA{B: 200, A: 255}
)

func makeSolidJpeg(test *testing.T, solid color.RGBA) []byte {
	test.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 320, 180))
	for offset := 0; offset < len(picture.Pix); offset += 4 {
		picture.Pix[offset], picture.Pix[offset+1], picture.Pix[offset+2], picture.Pix[offset+3] = solid.R, solid.G, solid.B, solid.A
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, picture, &jpeg.Options{Quality: 95}); err != nil {
		test.Fatal(err)
	}
	return encoded.Bytes()
}

func makeTone(length time.Duration) sound.Clip {
	const sampleRate = 24000
	samples := int(length * sampleRate / time.Second)
	var wave bytes.Buffer
	wave.WriteString("RIFF")
	binary.Write(&wave, binary.LittleEndian, uint32(36+2*samples))
	wave.WriteString("WAVEfmt ")
	for _, field := range []any{uint32(16), uint16(1), uint16(1), uint32(sampleRate), uint32(2 * sampleRate), uint16(2), uint16(16)} {
		binary.Write(&wave, binary.LittleEndian, field)
	}
	wave.WriteString("data")
	binary.Write(&wave, binary.LittleEndian, uint32(2*samples))
	for index := range samples {
		binary.Write(&wave, binary.LittleEndian, int16(12000*math.Sin(2*math.Pi*440*float64(index)/sampleRate)))
	}
	return sound.Clip{Audio: wave.Bytes(), Format: "wav"}
}

func recordPicture(test *testing.T, pictureFile film.PictureFile, frames ...film.Frame) {
	test.Helper()
	picture, err := NewFilmAssembler().OpenPicture(test.Context(), pictureFile)
	if err != nil {
		test.Fatal(err)
	}
	for _, frame := range frames {
		if err := picture.WriteFrame(frame); err != nil {
			test.Fatal(err)
		}
	}
	if err := picture.Close(); err != nil {
		test.Fatal(err)
	}
}

func runTool(test *testing.T, name string, arguments ...string) string {
	test.Helper()
	output, err := exec.Command(name, arguments...).CombinedOutput()
	if err != nil {
		test.Fatalf("%s %v: %v\n%s", name, arguments, err, output)
	}
	return string(output)
}

func readPixel(test *testing.T, path string, at string) color.RGBA {
	test.Helper()
	pixels, err := exec.Command("ffmpeg", "-loglevel", "error", "-ss", at, "-i", path, "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "rgb24", "-").Output()
	if err != nil || len(pixels) < 3 {
		test.Fatalf("no frame at %s of %s: %v", at, path, err)
	}
	return color.RGBA{R: pixels[0], G: pixels[1], B: pixels[2], A: 255}
}

func TestAPictureShowsEachFrameUntilTheNext(test *testing.T) {
	pictureFile := film.PictureFile{Path: filepath.Join(test.TempDir(), "made", "picture.mp4"), Size: script.Size{Width: 320, Height: 180}, FrameRate: 10}

	recordPicture(test, pictureFile,
		film.Frame{Jpeg: makeSolidJpeg(test, red), At: 0},
		film.Frame{Jpeg: makeSolidJpeg(test, blue), At: time.Second},
		film.Frame{Jpeg: makeSolidJpeg(test, blue), At: 1500 * time.Millisecond},
	)

	probed := runTool(test, "ffprobe", "-v", "error", "-select_streams", "v:0", "-count_frames", "-show_entries", "stream=width,height,r_frame_rate,nb_read_frames", "-of", "default=nw=1", pictureFile.Path)
	for _, expected := range []string{"width=320", "height=180", "r_frame_rate=10/1", "nb_read_frames=15"} {
		if !strings.Contains(probed, expected) {
			test.Errorf("expected %s in\n%s", expected, probed)
		}
	}
	if early := readPixel(test, pictureFile.Path, "0.5"); early.R < 150 || early.B > 60 {
		test.Errorf("half a second in, the picture is %v, not red", early)
	}
	if late := readPixel(test, pictureFile.Path, "1.2"); late.B < 150 || late.R > 60 {
		test.Errorf("at 1.2 seconds the picture is %v, not blue", late)
	}
}

func TestAPictureHoldsTheFramesItsFrameRateCountsInItsLength(test *testing.T) {
	pictureFile := film.PictureFile{Path: filepath.Join(test.TempDir(), "odd.mp4"), Size: script.Size{Width: 320, Height: 180}, FrameRate: 30}
	length := 1016 * time.Millisecond

	recordPicture(test, pictureFile, film.Frame{Jpeg: makeSolidJpeg(test, red), At: 0}, film.Frame{Jpeg: makeSolidJpeg(test, red), At: length})

	probed := runTool(test, "ffprobe", "-v", "error", "-select_streams", "v:0", "-count_frames", "-show_entries", "stream=nb_read_frames", "-of", "default=nw=1", pictureFile.Path)
	if expected := fmt.Sprintf("nb_read_frames=%d", pictureFile.FrameRate.FramesIn(length)); !strings.Contains(probed, expected) {
		test.Errorf("expected %s in\n%s", expected, probed)
	}
}

func assembleTwoChunks(test *testing.T) string {
	test.Helper()
	directory := test.TempDir()
	size := script.Size{Width: 320, Height: 180}
	spoken := film.PictureFile{Path: filepath.Join(directory, "spoken.mp4"), Size: size, FrameRate: 10}
	quiet := film.PictureFile{Path: filepath.Join(directory, "quiet.mp4"), Size: size, FrameRate: 10}
	recordPicture(test, spoken, film.Frame{Jpeg: makeSolidJpeg(test, red), At: 0}, film.Frame{Jpeg: makeSolidJpeg(test, red), At: 2 * time.Second})
	recordPicture(test, quiet, film.Frame{Jpeg: makeSolidJpeg(test, blue), At: 0}, film.Frame{Jpeg: makeSolidJpeg(test, blue), At: time.Second})
	output := filepath.Join(directory, "out", "film.mp4")

	err := NewFilmAssembler().AssembleFilm(test.Context(), film.Assembly{Output: output, Chunks: []film.Chunk{
		{PictureFile: spoken, Length: 2 * time.Second, PlacedCues: []film.PlacedCue{{Cue: film.Cue{Clip: makeTone(500 * time.Millisecond), Volume: 1}, At: time.Second}}},
		{PictureFile: quiet, Length: time.Second},
	}})

	if err != nil {
		test.Fatal(err)
	}
	return output
}

func TestAnAssembledFilmPlaysItsChunksOneAfterAnother(test *testing.T) {
	output := assembleTwoChunks(test)

	probed := runTool(test, "ffprobe", "-v", "error", "-show_entries", "format=duration:stream=codec_type", "-of", "default=nw=1", output)
	if !strings.Contains(probed, "codec_type=video") || !strings.Contains(probed, "codec_type=audio") {
		test.Errorf("expected a picture and a sound in\n%s", probed)
	}
	length, _ := strconv.ParseFloat(regexp.MustCompile(`duration=([0-9.]+)`).FindStringSubmatch(probed)[1], 64)
	if length < 2.9 || length > 3.15 {
		test.Errorf("two chunks of two and one seconds play for %.2f seconds", length)
	}
	if early := readPixel(test, output, "1.0"); early.R < 150 {
		test.Errorf("a second in, the picture is %v, not the first chunk", early)
	}
	if late := readPixel(test, output, "2.5"); late.B < 150 {
		test.Errorf("at 2.5 seconds the picture is %v, not the second chunk", late)
	}
}

func TestAnAssembledFilmSpeaksWhereTheVoiceWasPlaced(test *testing.T) {
	output := assembleTwoChunks(test)

	heard := runTool(test, "ffmpeg", "-hide_banner", "-i", output, "-af", "silencedetect=noise=-40dB:d=0.3", "-f", "null", "-")
	silences := regexp.MustCompile(`silence_(start|end): ([0-9.]+)`).FindAllStringSubmatch(heard, -1)
	if len(silences) < 3 {
		test.Fatalf("expected silence, a tone, then silence; heard\n%s", heard)
	}
	firstSilenceEnds, _ := strconv.ParseFloat(silences[1][2], 64)
	secondSilenceStarts, _ := strconv.ParseFloat(silences[2][2], 64)
	if math.Abs(firstSilenceEnds-1.0) > 0.08 || math.Abs(secondSilenceStarts-1.5) > 0.08 {
		test.Errorf("the voice placed at 1.0s for 0.5s is heard from %.2fs to %.2fs", firstSilenceEnds, secondSilenceStarts)
	}
}

func TestAnAssembledFilmCarriesNoWordAboutItsMaker(test *testing.T) {
	output := assembleTwoChunks(test)

	described := strings.ToLower(runTool(test, "ffprobe", "-v", "error", "-show_format", "-show_streams", output) + runTool(test, "exiftool", "-a", "-G1", output))
	maker, _ := user.Current()
	host, _ := os.Hostname()
	described = strings.ReplaceAll(described, strings.ToLower(filepath.Dir(output)), "")
	written, err := os.ReadFile(output)
	if err != nil {
		test.Fatal(err)
	}
	described += strings.ToLower(string(written))
	for _, word := range []string{maker.Username, strings.ToLower(maker.Name), strings.ToLower(host), "creation_time", "lavf", "lavc", "x264"} {
		if word != "" && strings.Contains(described, strings.ToLower(word)) {
			test.Errorf("the film mentions %q", word)
		}
	}
}

type _Heard struct {
	silences [][2]float64
}

func hear(test *testing.T, path string, shortestSilence string) _Heard {
	test.Helper()
	listened := runTool(test, "ffmpeg", "-hide_banner", "-i", path, "-af", "silencedetect=noise=-40dB:d="+shortestSilence, "-f", "null", "-")
	var heard _Heard
	for _, found := range regexp.MustCompile(`silence_(start|end): ([0-9.]+)`).FindAllStringSubmatch(listened, -1) {
		at, _ := strconv.ParseFloat(found[2], 64)
		if found[1] == "start" {
			heard.silences = append(heard.silences, [2]float64{at, math.Inf(1)})
		} else if len(heard.silences) > 0 {
			heard.silences[len(heard.silences)-1][1] = at
		}
	}
	return heard
}

func recordStill(test *testing.T, name string, length time.Duration) film.PictureFile {
	test.Helper()
	pictureFile := film.PictureFile{Path: filepath.Join(test.TempDir(), name+".mp4"), Size: script.Size{Width: 320, Height: 180}, FrameRate: 10}
	recordPicture(test, pictureFile, film.Frame{Jpeg: makeSolidJpeg(test, red), At: 0}, film.Frame{Jpeg: makeSolidJpeg(test, red), At: length})
	return pictureFile
}

func assemble(test *testing.T, chunks ...film.Chunk) string {
	test.Helper()
	output := filepath.Join(test.TempDir(), "film.mp4")
	if err := NewFilmAssembler().AssembleFilm(test.Context(), film.Assembly{Output: output, Chunks: chunks}); err != nil {
		test.Fatal(err)
	}
	return output
}

func near(heard float64, expected float64) bool {
	return math.Abs(heard-expected) <= 0.1
}

func TestASoundPlacedNearTheEndOfAChunkRingsIntoTheNext(test *testing.T) {
	output := assemble(test,
		film.Chunk{PictureFile: recordStill(test, "first", 2*time.Second), Length: 2 * time.Second, PlacedCues: []film.PlacedCue{{Cue: film.Cue{Clip: makeTone(600 * time.Millisecond), Volume: 1}, At: 1700 * time.Millisecond}}},
		film.Chunk{PictureFile: recordStill(test, "second", time.Second), Length: time.Second},
	)

	silences := hear(test, output, "0.3").silences
	if len(silences) != 2 || !near(silences[0][1], 1.7) || !near(silences[1][0], 2.3) {
		test.Errorf("a sound placed at 1.7s for 0.6s left these silences: %v", silences)
	}
}

func TestABackgroundSharedByNeighbouringChunksPlaysThroughAndEndsWithThem(test *testing.T) {
	music := &film.Track{Name: "bed", Cue: film.Cue{Clip: makeTone(400 * time.Millisecond), Volume: 1}, Loop: true}
	output := assemble(test,
		film.Chunk{PictureFile: recordStill(test, "first", 2*time.Second), Length: 2 * time.Second, Tracks: []*film.Track{music}},
		film.Chunk{PictureFile: recordStill(test, "second", time.Second), Length: time.Second, Tracks: []*film.Track{music}},
		film.Chunk{PictureFile: recordStill(test, "third", time.Second), Length: time.Second},
	)

	silences := hear(test, output, "0.15").silences
	if len(silences) != 1 || silences[0][0] < 2.6 || silences[0][0] > 3.05 {
		test.Errorf("a looping background over the first three seconds of four left these silences: %v", silences)
	}
	before, across := meanVolumeBetween(test, output, "0.5", "1.5"), meanVolumeBetween(test, output, "1.5", "2.4")
	if math.Abs(before-across) > 1 {
		test.Errorf("the background is at %.1f dB before the join of the chunks and at %.1f dB across it", before, across)
	}
}

func meanVolumeBetween(test *testing.T, path string, from string, to string) float64 {
	test.Helper()
	measured := runTool(test, "ffmpeg", "-hide_banner", "-i", path, "-af", "atrim=start="+from+":end="+to+",volumedetect", "-f", "null", "-")
	volume, err := strconv.ParseFloat(regexp.MustCompile(`mean_volume: (-?[0-9.]+) dB`).FindStringSubmatch(measured)[1], 64)
	if err != nil {
		test.Fatal(err)
	}
	return volume
}

func TestABackgroundThatDoesNotLoopPlaysOnce(test *testing.T) {
	jingle := &film.Track{Name: "bed", Cue: film.Cue{Clip: makeTone(900 * time.Millisecond), Volume: 1}}
	output := assemble(test, film.Chunk{PictureFile: recordStill(test, "only", 3*time.Second), Length: 3 * time.Second, Tracks: []*film.Track{jingle}})

	silences := hear(test, output, "0.3").silences
	if len(silences) != 1 || !near(silences[0][0], 0.9) {
		test.Errorf("a background of 0.9s that does not loop left these silences: %v", silences)
	}
}

func TestABackgroundIsAsLoudAsItsVolumeSays(test *testing.T) {
	full := &film.Track{Name: "bed", Cue: film.Cue{Clip: makeTone(400 * time.Millisecond), Volume: 1}, Loop: true}
	half := &film.Track{Name: "bed", Cue: film.Cue{Clip: makeTone(400 * time.Millisecond), Volume: 0.5}, Loop: true}

	loud := meanVolumeBetween(test, assemble(test, film.Chunk{PictureFile: recordStill(test, "loud", 3*time.Second), Length: 3 * time.Second, Tracks: []*film.Track{full}}), "0.5", "2")
	soft := meanVolumeBetween(test, assemble(test, film.Chunk{PictureFile: recordStill(test, "soft", 3*time.Second), Length: 3 * time.Second, Tracks: []*film.Track{half}}), "0.5", "2")

	if quieter := loud - soft; quieter < 5 || quieter > 7 {
		test.Errorf("at half volume the background is %.1f dB quieter, not about 6", quieter)
	}
}

func TestEverySoundOfAFilmWithManyIsHeard(test *testing.T) {
	var placedCues []film.PlacedCue
	for index := range 60 {
		placedCues = append(placedCues, film.PlacedCue{Cue: film.Cue{Clip: makeTone(100 * time.Millisecond), Volume: 1}, At: 100*time.Millisecond + time.Duration(index)*300*time.Millisecond})
	}
	output := assemble(test, film.Chunk{PictureFile: recordStill(test, "busy", 18500*time.Millisecond), Length: 18500 * time.Millisecond, PlacedCues: placedCues})

	if silences := hear(test, output, "0.1").silences; len(silences) != 61 {
		test.Errorf("sixty sounds apart leave sixty-one silences, heard %d", len(silences))
	}
}

func TestNeighbouringChunksOnNamedTracksShareSpansIndependently(test *testing.T) {
	music := &film.Track{Name: "bed", Cue: film.Cue{Volume: 0.5}}
	ambience := &film.Track{Name: "room", Cue: film.Cue{Volume: 0.3}}
	louder := &film.Track{Name: "bed", Cue: film.Cue{Volume: 1}}
	chunks := []film.Chunk{
		{Length: 2 * time.Second, Tracks: []*film.Track{music, ambience}},
		{Length: time.Second, Tracks: []*film.Track{music}},
		{Length: time.Second, Tracks: []*film.Track{louder}},
	}

	spans := spansUnder(chunks)

	expected := []_TrackSpan{
		{track: music, startOffset: 0, endOffset: 3 * time.Second},
		{track: ambience, startOffset: 0, endOffset: 2 * time.Second},
		{track: louder, startOffset: 3 * time.Second, endOffset: 4 * time.Second},
	}
	if len(spans) != len(expected) {
		test.Fatalf("expected %d spans, got %+v", len(expected), spans)
	}
	for index, span := range spans {
		if span != expected[index] {
			test.Errorf("span %d is %+v, not %+v", index, span, expected[index])
		}
	}
}

func TestAPlacedSoundIsAsLoudAsItsVolumeSays(test *testing.T) {
	assembleAt := func(volume float64) string {
		placed := film.PlacedCue{Cue: film.Cue{Clip: makeTone(2 * time.Second), Volume: volume}, At: 500 * time.Millisecond}
		return assemble(test, film.Chunk{PictureFile: recordStill(test, "placed", 3*time.Second), Length: 3 * time.Second, PlacedCues: []film.PlacedCue{placed}})
	}

	loud, soft := meanVolumeBetween(test, assembleAt(1), "1", "2"), meanVolumeBetween(test, assembleAt(0.5), "1", "2")

	if quieter := loud - soft; quieter < 5 || quieter > 7 {
		test.Errorf("at half volume the sound is %.1f dB quieter, not about 6", quieter)
	}
}

func TestABackgroundFadesOnlyAsItsFadeSays(test *testing.T) {
	second := script.Duration(time.Second)
	plain := &film.Track{Name: "bed", Cue: film.Cue{Clip: makeTone(400 * time.Millisecond), Volume: 1}, Loop: true}
	faded := &film.Track{Name: "bed", Cue: film.Cue{Clip: makeTone(400 * time.Millisecond), Volume: 1}, Loop: true, Fade: script.Fade{In: second, Out: second}}

	abrupt := assemble(test, film.Chunk{PictureFile: recordStill(test, "abrupt", 4*time.Second), Length: 4 * time.Second, Tracks: []*film.Track{plain}})
	gentle := assemble(test, film.Chunk{PictureFile: recordStill(test, "gentle", 4*time.Second), Length: 4 * time.Second, Tracks: []*film.Track{faded}})

	if opening, middle, closing := meanVolumeBetween(test, abrupt, "0.02", "0.25"), meanVolumeBetween(test, abrupt, "1.5", "2.5"), meanVolumeBetween(test, abrupt, "3.7", "3.95"); math.Abs(opening-middle) > 1 || math.Abs(closing-middle) > 1 {
		test.Errorf("a background without a fade opens at %.1f dB, plays at %.1f dB and closes at %.1f dB", opening, middle, closing)
	}
	if opening, middle, closing := meanVolumeBetween(test, gentle, "0.02", "0.25"), meanVolumeBetween(test, gentle, "1.5", "2.5"), meanVolumeBetween(test, gentle, "3.7", "3.95"); middle-opening < 6 || middle-closing < 6 {
		test.Errorf("a background that fades over a second opens at %.1f dB, plays at %.1f dB and closes at %.1f dB", opening, middle, closing)
	}
}

func TestABedSharedByTwoChunksFadesOutOnlyAtTheEndOfTheLast(test *testing.T) {
	shared := &film.Track{Name: "bed", Cue: film.Cue{Clip: makeTone(400 * time.Millisecond), Volume: 1}, Loop: true, Fade: script.Fade{Out: script.Duration(time.Second)}}
	output := assemble(test,
		film.Chunk{PictureFile: recordStill(test, "first", 2*time.Second), Length: 2 * time.Second, Tracks: []*film.Track{shared}},
		film.Chunk{PictureFile: recordStill(test, "second", 2*time.Second), Length: 2 * time.Second, Tracks: []*film.Track{shared}},
	)

	before, across, closing := meanVolumeBetween(test, output, "1", "1.5"), meanVolumeBetween(test, output, "1.8", "2.2"), meanVolumeBetween(test, output, "3.7", "3.95")
	if math.Abs(before-across) > 1 || before-closing < 6 {
		test.Errorf("the shared bed is at %.1f dB before the join, %.1f dB across it and %.1f dB at its end", before, across, closing)
	}
}

func TestExitAnchoredCueLandsOnCutAndTrimsWhenLongerThanScene(test *testing.T) {
	riser := &film.Track{Name: "riser", Cue: film.Cue{Clip: makeTone(1500 * time.Millisecond), Volume: 1}, End: script.EndExit}
	normal := assemble(test, film.Chunk{PictureFile: recordStill(test, "normal", 4*time.Second), Length: 4 * time.Second, Tracks: []*film.Track{riser}})
	silences := hear(test, normal, "0.3").silences
	if len(silences) != 1 || !near(silences[0][1], 2.5) {
		test.Errorf("1.5s exit riser in 4s scene left silences: %v", silences)
	}

	longRiser := &film.Track{Name: "riser", Cue: film.Cue{Clip: makeTone(2500 * time.Millisecond), Volume: 1}, End: script.EndExit}
	short := assemble(test, film.Chunk{PictureFile: recordStill(test, "short", time.Second), Length: time.Second, Tracks: []*film.Track{longRiser}})
	if silences := hear(test, short, "0.2").silences; len(silences) != 0 {
		test.Errorf("2.5s exit riser trimmed into 1s scene should leave no silence, got %v", silences)
	}
}

func TestTrimmedMidStretchCuePlaysOnlyItsSlicedWindow(test *testing.T) {
	sliced := film.PlacedCue{
		Cue:       film.Cue{Clip: makeTone(3 * time.Second), Volume: 1},
		At:        0,
		TrimStart: time.Second,
		TrimEnd:   2 * time.Second,
	}
	output := assemble(test, film.Chunk{PictureFile: recordStill(test, "slice", 3*time.Second), Length: 3 * time.Second, PlacedCues: []film.PlacedCue{sliced}})
	silences := hear(test, output, "0.3").silences
	if len(silences) != 1 || !near(silences[0][0], 1.0) {
		test.Errorf("trimmed 1s slice in 3s scene left silences: %v", silences)
	}
}

func TestAssembleFilmRejectsEmptyChunks(test *testing.T) {
	ctx, cancel := context.WithTimeout(test.Context(), 3*time.Second)
	defer cancel()
	output := filepath.Join(test.TempDir(), "empty.mp4")
	err := NewFilmAssembler().AssembleFilm(ctx, film.Assembly{Output: output})
	if err == nil {
		test.Fatalf("expected error for empty chunks, got nil")
	}
	if ctx.Err() != nil {
		test.Fatalf("AssembleFilm hung on empty chunks instead of rejecting immediately: %v", err)
	}
}

func TestAssembleFilmWithZeroLengthChunkCompletesWithoutHanging(test *testing.T) {
	ctx, cancel := context.WithTimeout(test.Context(), 5*time.Second)
	defer cancel()
	still := recordStill(test, "zero", time.Second)
	output := filepath.Join(test.TempDir(), "zero.mp4")
	err := NewFilmAssembler().AssembleFilm(ctx, film.Assembly{
		Output: output,
		Chunks: []film.Chunk{{PictureFile: still, Length: 0}},
	})
	if err != nil {
		test.Fatalf("AssembleFilm with zero-length chunk failed: %v", err)
	}
}

func TestZeroLengthChunkSkipsBackgroundSpansAndExitTracks(test *testing.T) {
	workshop := test.TempDir()
	bed := &film.Track{Name: "bed", Cue: film.Cue{Clip: makeTone(400 * time.Millisecond), Volume: 1}, Loop: true}
	riser := &film.Track{Name: "riser", Cue: film.Cue{Clip: makeTone(500 * time.Millisecond), Volume: 1}, End: script.EndExit}
	soundtrack := &_Soundtrack{workshop: workshop, length: time.Second}
	layers, err := soundtrack.layersOf(test.Context(), []film.Chunk{
		{Length: 0, Tracks: []*film.Track{bed, riser}},
		{Length: time.Second},
	})
	if err != nil {
		test.Fatal(err)
	}
	if len(layers) != 0 {
		test.Fatalf("expected 0 layers for zero-length chunk tracks, got %+v", layers)
	}
}

func TestPictureHandlesSingleInstantFrameAndLateFirstFrame(test *testing.T) {
	instantFile := film.PictureFile{Path: filepath.Join(test.TempDir(), "instant.mp4"), Size: script.Size{Width: 320, Height: 180}, FrameRate: 10}
	recordPicture(test, instantFile, film.Frame{Jpeg: makeSolidJpeg(test, red), At: 0})
	probed := runTool(test, "ffprobe", "-v", "error", "-select_streams", "v:0", "-count_frames", "-show_entries", "stream=nb_read_frames", "-of", "default=nw=1", instantFile.Path)
	if !strings.Contains(probed, "nb_read_frames=1") {
		test.Errorf("expected 1 frame for instant picture, got:\n%s", probed)
	}

	lateFile := film.PictureFile{Path: filepath.Join(test.TempDir(), "late.mp4"), Size: script.Size{Width: 320, Height: 180}, FrameRate: 10}
	recordPicture(test, lateFile,
		film.Frame{Jpeg: makeSolidJpeg(test, red), At: 200 * time.Millisecond},
		film.Frame{Jpeg: makeSolidJpeg(test, blue), At: time.Second},
	)
	probedLate := runTool(test, "ffprobe", "-v", "error", "-select_streams", "v:0", "-count_frames", "-show_entries", "stream=nb_read_frames", "-of", "default=nw=1", lateFile.Path)
	if !strings.Contains(probedLate, "nb_read_frames=10") {
		test.Errorf("expected 10 frames for late-first-frame picture, got:\n%s", probedLate)
	}
}

func TestPictureCloseReapsEncoderAndDoesNotRaceOnComplaints(test *testing.T) {
	pictureFile := film.PictureFile{Path: filepath.Join(test.TempDir(), "bad.mp4"), Size: script.Size{Width: 320, Height: 180}, FrameRate: 10}
	opened, err := NewFilmAssembler().OpenPicture(test.Context(), pictureFile)
	if err != nil {
		test.Fatal(err)
	}
	picture := opened.(*_Picture)
	garbage := bytes.Repeat([]byte("not-a-jpeg"), 1024)
	_ = picture.WriteFrame(film.Frame{Jpeg: garbage, At: 0})
	for index := 1; index <= 20; index++ {
		if err := picture.WriteFrame(film.Frame{Jpeg: garbage, At: time.Duration(index) * 100 * time.Millisecond}); err != nil {
			break
		}
	}
	_ = picture.frames.Close()
	_ = picture.Close()
	if picture.encoder.ProcessState == nil {
		test.Fatalf("expected encoder process to be reaped after Close even when frames.Close errored")
	}
}

func TestAssembleFilmEscapesSingleQuotesAndRejectsNewlinesInChunkPaths(test *testing.T) {
	quotedDir := filepath.Join(test.TempDir(), "bob's clip")
	quotedFile := film.PictureFile{Path: filepath.Join(quotedDir, "scene's.mp4"), Size: script.Size{Width: 320, Height: 180}, FrameRate: 10}
	recordPicture(test, quotedFile,
		film.Frame{Jpeg: makeSolidJpeg(test, red), At: 0},
		film.Frame{Jpeg: makeSolidJpeg(test, red), At: time.Second},
	)
	output := filepath.Join(test.TempDir(), "quoted.mp4")
	if err := NewFilmAssembler().AssembleFilm(test.Context(), film.Assembly{
		Output: output,
		Chunks: []film.Chunk{{PictureFile: quotedFile, Length: time.Second}},
	}); err != nil {
		test.Fatalf("AssembleFilm failed on single-quoted chunk path: %v", err)
	}

	for _, bad := range []string{"bad\npath.mp4", "bad\rpath.mp4"} {
		err := NewFilmAssembler().AssembleFilm(test.Context(), film.Assembly{
			Output: filepath.Join(test.TempDir(), "rejected.mp4"),
			Chunks: []film.Chunk{{PictureFile: film.PictureFile{Path: bad}, Length: time.Second}},
		})
		if err == nil {
			test.Errorf("expected error for chunk path containing newline %q, got nil", bad)
		}
	}
}

func TestExitAnchoredTrackAppliesFadeInAndFadeOut(test *testing.T) {
	faded := &film.Track{
		Name: "riser",
		Cue:  film.Cue{Clip: makeTone(3 * time.Second), Volume: 1},
		End:  script.EndExit,
		Fade: script.Fade{In: script.Duration(time.Second), Out: script.Duration(time.Second)},
	}
	output := assemble(test, film.Chunk{PictureFile: recordStill(test, "faded-exit", 4*time.Second), Length: 4 * time.Second, Tracks: []*film.Track{faded}})
	opening := meanVolumeBetween(test, output, "1.02", "1.25")
	middle := meanVolumeBetween(test, output, "2.2", "2.8")
	closing := meanVolumeBetween(test, output, "3.75", "3.98")
	if middle-opening < 6 || middle-closing < 6 {
		test.Errorf("exit track with 1s fades opens at %.1f dB, plays at %.1f dB and closes at %.1f dB", opening, middle, closing)
	}

	omitted := &film.Track{
		Name:        "riser",
		Cue:         film.Cue{Clip: makeTone(3 * time.Second), Volume: 1},
		End:         script.EndExit,
		Fade:        script.Fade{In: script.Duration(time.Second), Out: script.Duration(time.Second)},
		OmitFadeIn:  true,
		OmitFadeOut: true,
	}
	abrupt := assemble(test, film.Chunk{PictureFile: recordStill(test, "omitted-exit", 4*time.Second), Length: 4 * time.Second, Tracks: []*film.Track{omitted}})
	abruptOpen := meanVolumeBetween(test, abrupt, "1.02", "1.25")
	abruptMid := meanVolumeBetween(test, abrupt, "2.2", "2.8")
	abruptClose := meanVolumeBetween(test, abrupt, "3.75", "3.98")
	if math.Abs(abruptOpen-abruptMid) > 1 || math.Abs(abruptClose-abruptMid) > 1 {
		test.Errorf("exit track with omitted fades should stay flat: open=%.1f dB mid=%.1f dB close=%.1f dB", abruptOpen, abruptMid, abruptClose)
	}
}

func TestMixInPartsUsesUniqueFilenamesAcrossRecursiveTiers(test *testing.T) {
	workshop := test.TempDir()
	soundtrack := &_Soundtrack{
		workshop:        workshop,
		length:          1800 * time.Millisecond,
		maxLayersPerMix: 2,
	}
	var placedCues []film.PlacedCue
	for index := range 5 {
		placedCues = append(placedCues, film.PlacedCue{
			Cue: film.Cue{Clip: makeTone(100 * time.Millisecond), Volume: 1},
			At:  100*time.Millisecond + time.Duration(index)*300*time.Millisecond,
		})
	}
	layers, err := soundtrack.layersOf(test.Context(), []film.Chunk{{Length: soundtrack.length, PlacedCues: placedCues}})
	if err != nil {
		test.Fatal(err)
	}
	mixed := filepath.Join(workshop, "soundtrack.wav")
	if err := soundtrack.mix(test.Context(), layers, mixed); err != nil {
		test.Fatalf("recursive mixInParts failed: %v", err)
	}
	if silences := hear(test, mixed, "0.1").silences; len(silences) != 6 {
		test.Errorf("five tones across recursive mixInParts tiers should leave 6 silences, got %d: %v", len(silences), silences)
	}
}

func TestAnAssembledFilmAlsoLeavesItsSoundtrackAloneWhenAsked(test *testing.T) {
	directory := test.TempDir()
	pictureFile := film.PictureFile{Path: filepath.Join(directory, "spoken.mp4"), Size: script.Size{Width: 320, Height: 180}, FrameRate: 10}
	recordPicture(test, pictureFile, film.Frame{Jpeg: makeSolidJpeg(test, red), At: 0}, film.Frame{Jpeg: makeSolidJpeg(test, red), At: 2 * time.Second})
	soundtrack := filepath.Join(directory, "playback", "soundtrack.m4a")

	err := NewFilmAssembler().AssembleFilm(test.Context(), film.Assembly{Output: filepath.Join(directory, "film.mp4"), Soundtrack: soundtrack, Chunks: []film.Chunk{
		{PictureFile: pictureFile, Length: 2 * time.Second, PlacedCues: []film.PlacedCue{{Cue: film.Cue{Clip: makeTone(500 * time.Millisecond), Volume: 1}, At: time.Second}}},
	}})

	if err != nil {
		test.Fatal(err)
	}
	probed := runTool(test, "ffprobe", "-v", "error", "-show_entries", "format=duration:stream=codec_type,codec_name", "-of", "default=nw=1", soundtrack)
	if strings.Contains(probed, "codec_type=video") || !strings.Contains(probed, "codec_name=aac") {
		test.Errorf("expected only an aac sound in\n%s", probed)
	}
	length, _ := strconv.ParseFloat(regexp.MustCompile(`duration=([0-9.]+)`).FindStringSubmatch(probed)[1], 64)
	if length < 1.9 || length > 2.15 {
		test.Errorf("the soundtrack of a two second film plays for %.2f seconds", length)
	}
}

func TestAudioOnlyAssemblyWritesSoundtrackWithoutVideoChunks(test *testing.T) {
	directory := test.TempDir()
	soundtrack := filepath.Join(directory, "playback", "soundtrack.m4a")

	err := NewFilmAssembler().AssembleFilm(test.Context(), film.Assembly{
		Soundtrack: soundtrack,
		Chunks: []film.Chunk{
			{Length: 2 * time.Second, PlacedCues: []film.PlacedCue{{Cue: film.Cue{Clip: makeTone(500 * time.Millisecond), Volume: 1}, At: time.Second}}},
			{Length: time.Second},
		},
	})
	if err != nil {
		test.Fatal(err)
	}
	probed := runTool(test, "ffprobe", "-v", "error", "-show_entries", "format=duration:stream=codec_type,codec_name", "-of", "default=nw=1", soundtrack)
	if strings.Contains(probed, "codec_type=video") || !strings.Contains(probed, "codec_name=aac") {
		test.Errorf("expected only an aac stream in\n%s", probed)
	}
	length, _ := strconv.ParseFloat(regexp.MustCompile(`duration=([0-9.]+)`).FindStringSubmatch(probed)[1], 64)
	if length < 2.9 || length > 3.15 {
		test.Errorf("the audio-only soundtrack of a three second film plays for %.2f seconds", length)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		test.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".mp4") {
			test.Errorf("unexpected mp4 written: %s", entry.Name())
		}
	}
}
