package studio

import (
	"bytes"
	"image/jpeg"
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

func TestFilmDensityRestoreLiveGuardsCanonicalCacheAndHereGoto(test *testing.T) {
	opened := openStudio(test)

	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "intro", Density: 2}); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.studio.Assemble(test.Context(), ""); err == nil {
		test.Fatal("density-overridden film should not populate filmedScenes")
	}
	shotAfterDensity, err := opened.studio.Shot(test.Context(), ShotRequest{At: "intro_red"})
	if err != nil {
		test.Fatal(err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(shotAfterDensity.Jpeg))
	if err != nil {
		test.Fatal(err)
	}
	if decoded.Bounds().Dx() != 640 || decoded.Bounds().Dy() != 360 {
		test.Fatalf("stage density was not restored after density override: got %dx%d, expected 640x360", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}

	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "intro_red..intro_blue"}); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.studio.Assemble(test.Context(), ""); err == nil {
		test.Fatal("partial slice film should not populate filmedScenes")
	}

	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "intro"}); err != nil {
		test.Fatal(err)
	}

	if err := opened.studio.Goto(test.Context(), "click_scene", false); err != nil {
		test.Fatal(err)
	}
	if err := opened.studio.Goto(test.Context(), "here", false); err != nil {
		test.Fatal(err)
	}
	if state := opened.studio.State(); state.Position.Scene != 1 || state.Position.SceneId != "click_scene" {
		test.Fatalf("goto here moved away from click_scene to %+v", state.Position)
	}

	if _, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `window.keepAlive = "yes"`}); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "here..after_click", Density: 2}); err == nil {
		test.Fatal("expected density override on live take from here to be rejected")
	}
	marker, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `window.keepAlive`})
	if err != nil || marker.(map[string]any)["result"] != "yes" {
		test.Fatalf("rejected live take density override wiped app state: %+v (%v)", marker, err)
	}

	if err := opened.studio.Play(); err != nil {
		test.Fatal(err)
	}
	if err := opened.studio.PerformStep(test.Context(), `{click: "#go"}`); err != nil {
		test.Fatal(err)
	}
	if state := opened.studio.State(); state.Status != showingStatus {
		test.Fatalf("expected PerformStep while playing to leave active run into %q, got %q", showingStatus, state.Status)
	}

	liveOut := filepath.Join(opened.dir, "live_no_dissolve.mp4")
	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "here..after_click", Output: liveOut}); err != nil {
		test.Fatal(err)
	}
	if firstColor := colorAt(test, firstFrameOf(test, liveOut), 500, 100); isBlue(firstColor) {
		test.Errorf("live take drew blue dissolve curtain from intro over live app state: %v", firstColor)
	}

	assembledOut := filepath.Join(opened.dir, "only_intro.mp4")
	assembled, err := opened.studio.Assemble(test.Context(), assembledOut)
	if err != nil {
		test.Fatal(err)
	}
	if len(assembled.Scenes) != 1 || assembled.Scenes[0] != 0 {
		test.Fatalf("live take polluted filmedScenes: assembled scenes %v, expected [0]", assembled.Scenes)
	}
}
