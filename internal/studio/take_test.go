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

func openTake(test *testing.T) _Opened {
	test.Helper()
	return openSitting(test, "", OpenTake)
}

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

func TestATakeFilmsOneScreenAndLeavesTheStageWhereTheScreenEnded(test *testing.T) {
	opened := openTake(test)
	if state := opened.studio.State(); state.Status != showingStatus {
		test.Fatalf("a take opened %s", state.Status)
	}

	filmed, err := opened.studio.FilmScreen(test.Context(), 1)
	if err != nil {
		test.Fatal(err)
	}

	if filmed.Screen != 1 || filmed.Length < 1.5 || lengthOf(test, filmed.Picture) < 1.5 {
		test.Errorf("the screen was filmed as %+v", filmed)
	}
	if clicked := opened.shotAt(test, Look{}); !isGreen(clicked) {
		test.Errorf("after the screen was filmed the page is %v, not as the click left it", clicked)
	}
	if state := opened.studio.State(); state.Status != showingStatus || state.Position != (Position{Screen: 1}) {
		test.Errorf("after filming the take is %s at %+v", state.Status, state.Position)
	}
}

func TestAScriptEditedDuringATakeIsReadAgainWithoutTouchingTheStage(test *testing.T) {
	opened := openTake(test)
	if _, err := opened.studio.FilmScreen(test.Context(), 1); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.studio.Evaluate(test.Context(), Question{Side: stage.InApp, Expression: `window.marker = "kept"`}); err != nil {
		test.Fatal(err)
	}
	written, err := os.ReadFile(opened.path)
	if err != nil {
		test.Fatal(err)
	}

	writeStudioFile(test, opened.path, strings.Replace(string(written), "Still the same page.", "Still the same page, with a line written after the click.", 1))
	opened.studio.Settle(test.Context())

	if state := opened.studio.State(); state.Problem != "" || state.Screens[3].Beats[0].Caption != "Still the same page, with a line written after the click." {
		test.Fatalf("the edited script was read as %+v, problem %q", state.Screens[3].Beats, state.Problem)
	}
	marker, err := opened.studio.Evaluate(test.Context(), Question{Side: stage.InApp, Expression: `window.marker`})
	if err != nil || marker != "kept" {
		test.Errorf("the filmed page was reloaded or replayed: its marker is %v, %v", marker, err)
	}
	clicks, err := opened.studio.Evaluate(test.Context(), Question{Side: stage.InApp, Expression: `document.querySelectorAll("#done").length`})
	if err != nil || clicks != 1 {
		test.Errorf("the page was clicked %v times, %v", clicks, err)
	}
	if _, err := opened.studio.FilmScreen(test.Context(), 3); err != nil {
		test.Errorf("the screen written after the click could not be filmed: %v", err)
	}
}

func TestFilmedScreensAreAssembledInOrderIntoOneFilm(test *testing.T) {
	opened := openTake(test)
	if _, err := opened.studio.Assemble(test.Context()); err == nil {
		test.Errorf("a take with no filmed screen was assembled")
	}
	second, err := opened.studio.FilmScreen(test.Context(), 1)
	if err != nil {
		test.Fatal(err)
	}
	first, err := opened.studio.FilmScreen(test.Context(), 0)
	if err != nil {
		test.Fatal(err)
	}

	assembled, err := opened.studio.Assemble(test.Context())
	if err != nil {
		test.Fatal(err)
	}

	if len(assembled.Screens) != 2 || assembled.Screens[0] != 0 || assembled.Screens[1] != 1 {
		test.Errorf("the film was assembled from screens %v", assembled.Screens)
	}
	if length := lengthOf(test, assembled.Film); length < first.Length+second.Length-0.2 || length > first.Length+second.Length+0.2 {
		test.Errorf("the film lasts %.2fs for screens of %.2fs and %.2fs", length, first.Length, second.Length)
	}
	streams, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", assembled.Film).Output()
	if err != nil || !strings.Contains(string(streams), "video") || !strings.Contains(string(streams), "audio") {
		test.Errorf("the film holds %q, %v", streams, err)
	}
	if filepath.Base(assembled.Film) != "film.mp4" {
		test.Errorf("the film was written to %s", assembled.Film)
	}
}

func TestATakeRefusesToReplayWhatItAlreadyDid(test *testing.T) {
	opened := openTake(test)

	if err := opened.studio.Goto(test.Context(), Position{Screen: 1}); err == nil || !strings.Contains(err.Error(), "take") {
		test.Errorf("going to a beat in a take answered %v", err)
	}
	if err := opened.studio.Play(); err == nil {
		test.Errorf("a take played")
	}
	if _, err := opened.studio.Shot(test.Context(), Look{At: &Position{Screen: 1}}); err == nil {
		test.Errorf("a take went to a beat for a shot")
	}
	clicks, err := opened.studio.Evaluate(test.Context(), Question{Side: stage.InApp, Expression: `document.querySelectorAll("#done").length`})
	if err != nil || clicks != 0 {
		test.Errorf("the refused commands still reached the page: %v clicks, %v", clicks, err)
	}
}

func TestOnlyATakeFilms(test *testing.T) {
	opened := openStudio(test)

	if _, err := opened.studio.FilmScreen(test.Context(), 0); err == nil || !strings.Contains(err.Error(), "take") {
		test.Errorf("a preview filmed a screen: %v", err)
	}
	if _, err := opened.studio.Assemble(test.Context()); err == nil {
		test.Errorf("a preview assembled a film")
	}
}

func firstFrameOf(test *testing.T, path string) []byte {
	test.Helper()
	shot, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-frames:v", "1", "-f", "image2pipe", "-c:v", "mjpeg", "-q:v", "1", "-").Output()
	if err != nil {
		test.Fatalf("reading the first frame of %s: %v", path, err)
	}
	return shot
}

func TestAScreenFilmedInATakeOpensOnThePictureTheScreenBeforeItClosedOn(test *testing.T) {
	opened := openTake(test)
	if _, err := opened.studio.FilmScreen(test.Context(), 0); err != nil {
		test.Fatal(err)
	}

	following, err := opened.studio.FilmScreen(test.Context(), 1)
	if err != nil {
		test.Fatal(err)
	}

	if first := colorAt(test, firstFrameOf(test, following.Picture), 500, 100); !isBlue(first) {
		test.Errorf("the first frame is %v, not the blue the screen before closed on", first)
	}
}
