package studio

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gleno/moviefilm/internal/stage"
)

func lengthOf(test *testing.T, path string) float64 {
	test.Helper()
	probed, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path).Output()
	if err != nil {
		test.Fatalf("probing %s: %v", path, err)
	}
	length, err := strconv.ParseFloat(strings.TrimSpace(string(probed)), 64)
	if err != nil {
		test.Fatal(err)
	}
	return length
}

func firstFrameOf(test *testing.T, path string) []byte {
	test.Helper()
	shot, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-frames:v", "1", "-f", "image2pipe", "-c:v", "mjpeg", "-q:v", "1", "-").Output()
	if err != nil {
		test.Fatalf("reading the first frame of %s: %v", path, err)
	}
	return shot
}

func TestLiveContinuationTakeFilmsForwardWithoutResettingAppState(test *testing.T) {
	opened := openStudio(test)

	if err := opened.studio.Goto(test.Context(), "click_scene", false); err != nil {
		test.Fatal(err)
	}
	if err := opened.studio.PerformStep(test.Context(), `{click: "#go"}`); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `window.liveMarker = "preserved"`}); err != nil {
		test.Fatal(err)
	}

	out := filepath.Join(opened.dir, "live.mp4")
	filmed, err := opened.studio.Film(test.Context(), FilmRequest{Only: "here..after_click", Output: out})
	if err != nil {
		test.Fatal(err)
	}
	if filmed.Duration <= 0 || lengthOf(test, out) <= 0 {
		test.Errorf("live continuation filmed %+v", filmed)
	}
	marker, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `window.liveMarker`})
	if err != nil {
		test.Fatal(err)
	}
	if marker.(map[string]any)["result"] != "preserved" {
		test.Errorf("live continuation take reset the app iframe: %+v", marker)
	}
}

func TestEditingScriptDuringSessionReloadsWithoutResettingApp(test *testing.T) {
	opened := openStudio(test)

	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "click_scene"}); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `window.marker = "kept"`}); err != nil {
		test.Fatal(err)
	}
	written, err := os.ReadFile(opened.path)
	if err != nil {
		test.Fatal(err)
	}

	writeStudioFile(test, opened.path, strings.Replace(string(written), "Still the same page.", "Still the same page, edited live.", 1))
	opened.studio.Settle(test.Context())

	state := opened.studio.State()
	if state.Problem != "" || state.Scenes[3].Beats[0].Caption != "Still the same page, edited live." {
		test.Fatalf("edited script read as %+v, problem %q", state.Scenes[3].Beats, state.Problem)
	}
	marker, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `window.marker`})
	if err != nil || marker.(map[string]any)["result"] != "kept" {
		test.Errorf("editing script reset the browser page: %+v (%v)", marker, err)
	}
}

func TestFilmedScenesAssembleInOrderAndPreserveDissolveTransitions(test *testing.T) {
	opened := openStudio(test)

	if _, err := opened.studio.Assemble(test.Context(), ""); err == nil {
		test.Errorf("assembling with no filmed scenes should fail")
	}

	first, err := opened.studio.Film(test.Context(), FilmRequest{Only: "intro"})
	if err != nil {
		test.Fatal(err)
	}
	second, err := opened.studio.Film(test.Context(), FilmRequest{Only: "click_scene"})
	if err != nil {
		test.Fatal(err)
	}
	if firstColor := colorAt(test, firstFrameOf(test, second.Path), 500, 100); !isBlue(firstColor) {
		test.Errorf("dissolving click_scene opened on %v, expected blue closing frame of intro", firstColor)
	}

	out := filepath.Join(opened.dir, "assembled.mp4")
	assembled, err := opened.studio.Assemble(test.Context(), out)
	if err != nil {
		test.Fatal(err)
	}
	if len(assembled.Scenes) != 2 || assembled.Scenes[0] != 0 || assembled.Scenes[1] != 1 {
		test.Errorf("assembled scenes were %v", assembled.Scenes)
	}
	if length := lengthOf(test, assembled.Path); length < first.Duration+second.Duration-0.3 || length > first.Duration+second.Duration+0.3 {
		test.Errorf("assembled film lasted %.2fs for scenes of %.2fs + %.2fs", length, first.Duration, second.Duration)
	}
	streams, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", assembled.Path).Output()
	if err != nil || !strings.Contains(string(streams), "video") || !strings.Contains(string(streams), "audio") {
		test.Errorf("assembled film streams: %q, %v", streams, err)
	}
}
