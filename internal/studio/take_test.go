package studio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/ffmpeg"
	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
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

func TestTheStudioFilmsHtmlOnlyWithDomCassettesWithoutDisturbingMp4Cache(test *testing.T) {
	opened := openStudio(test)
	badOut := filepath.Join(opened.dir, "shared", "click.mp4")
	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "click_scene", Output: badOut, Html: true}); err == nil {
		test.Fatalf("expected error for Html: true with .mp4 output")
	}

	htmlOut := filepath.Join(opened.dir, "shared", "click.html")
	filmed, err := opened.studio.Film(test.Context(), FilmRequest{Only: "click_scene", Output: htmlOut})
	if err != nil {
		test.Fatal(err)
	}
	if filmed.Html != htmlOut || filmed.Path != htmlOut {
		test.Fatalf("HTML-only film reported Path=%q Html=%q, want %q", filmed.Path, filmed.Html, htmlOut)
	}
	if _, err := os.Stat(badOut); err == nil {
		test.Errorf("HTML-only studio film unexpectedly wrote %q", badOut)
	}
	if _, err := opened.studio.Assemble(test.Context(), ""); err == nil {
		test.Errorf("HTML-only studio film polluted canonical MP4 scene cache used by /assemble")
	}
	written, err := os.ReadFile(filmed.Html)
	if err != nil {
		test.Fatal(err)
	}
	if strings.Contains(string(written), `class="cassette"`) {
		test.Errorf("obsolete video cassette tag present in studio HTML output")
	}
	for _, expected := range []string{`<script id="soundtrack" type="text/plain">`, `"snapshot"`, `"placeApp"`} {
		if !strings.Contains(string(written), expected) {
			test.Errorf("the player misses %s", expected)
		}
	}

	plain, err := opened.studio.Film(test.Context(), FilmRequest{Only: "intro"})
	if err != nil {
		test.Fatal(err)
	}
	if plain.Html != "" {
		test.Errorf("a film without html reported a player at %q", plain.Html)
	}
	if _, err := os.Stat(film.HtmlBeside(plain.Path)); err == nil {
		test.Errorf("a film without html wrote a player")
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

type _ControllableFilmAssembler struct {
	lock      sync.Mutex
	inner     film.FilmAssembler
	failError error
}

func (assembler *_ControllableFilmAssembler) setFailure(err error) {
	assembler.lock.Lock()
	defer assembler.lock.Unlock()
	assembler.failError = err
}

func (assembler *_ControllableFilmAssembler) OpenPicture(ctx context.Context, pictureFile film.PictureFile) (film.Picture, error) {
	assembler.lock.Lock()
	failError := assembler.failError
	assembler.lock.Unlock()
	if failError != nil {
		return nil, failError
	}
	return assembler.inner.OpenPicture(ctx, pictureFile)
}

func (assembler *_ControllableFilmAssembler) AssembleFilm(ctx context.Context, assembly film.Assembly) error {
	return assembler.inner.AssembleFilm(ctx, assembly)
}

func TestFailedCanonicalFilmEvictsCachedSceneAndNonCanonicalDoesNotOverwrite(test *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		io.WriteString(response, clickPage)
	}))
	test.Cleanup(app.Close)
	work := test.TempDir()
	path := filepath.Join(work, "script.jaml")
	writeStudioFile(test, filepath.Join(work, "mfs", "swatch.tsx"), fmt.Sprintf(swatchTemplate, "#ff0000"))
	writeStudioFile(test, path, fmt.Sprintf(studioScript, app.URL))

	assembler := &_ControllableFilmAssembler{inner: ffmpeg.NewFilmAssembler()}
	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	opened, err := Open(ctx, Opening{ScriptPath: path, Provide: func(ctx context.Context, loaded script.Script) context.Context {
		return ioc.WithProvided(ctx, loaded,
			ioc.As[speech.VoiceSynthesizer](speech.Silent{}),
			ioc.As[sound.Synthesizer](sound.Silent{}),
			ioc.As[film.FilmAssembler](assembler),
		)
	}})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { opened.Close() })
	if problem := opened.State().Problem; problem != "" {
		test.Fatal(problem)
	}

	if _, err := opened.Film(test.Context(), FilmRequest{Only: "intro"}); err != nil {
		test.Fatal(err)
	}
	cached, exists := opened.session.filmedScenes[0]
	if !exists || cached.PictureFile.FrameRate != 30 {
		test.Fatalf("expected canonical scene 0 cached at 30fps, got exists=%v entry=%+v", exists, cached)
	}

	if _, err := opened.Film(test.Context(), FilmRequest{Only: "intro", Fps: 15}); err != nil {
		test.Fatal(err)
	}
	afterDraft, exists := opened.session.filmedScenes[0]
	if !exists || afterDraft.PictureFile.FrameRate != 30 || afterDraft.Played.Length != cached.Played.Length {
		test.Fatalf("draft fps take overwrote canonical filmedScenes[0]: got exists=%v fps=%v len=%v", exists, afterDraft.PictureFile.FrameRate, afterDraft.Played.Length)
	}

	if _, err := opened.Film(test.Context(), FilmRequest{Only: "intro", Fps: 30}); err != nil {
		test.Fatal(err)
	}
	afterMatchingFps, exists := opened.session.filmedScenes[0]
	if !exists || afterMatchingFps.PictureFile.FrameRate != 30 || afterMatchingFps.Played.Length != cached.Played.Length {
		test.Fatalf("matching-fps non-canonical take overwrote canonical filmedScenes[0]: got exists=%v fps=%v len=%v", exists, afterMatchingFps.PictureFile.FrameRate, afterMatchingFps.Played.Length)
	}

	if err := opened.Goto(test.Context(), "click_scene", false); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.Film(test.Context(), FilmRequest{Only: "here..after_click"}); err != nil {
		test.Fatal(err)
	}
	afterLive, exists := opened.session.filmedScenes[0]
	if !exists || afterLive.PictureFile.FrameRate != 30 || afterLive.Played.Length != cached.Played.Length {
		test.Fatalf("live take clobbered canonical filmedScenes[0]: got exists=%v fps=%v len=%v", exists, afterLive.PictureFile.FrameRate, afterLive.Played.Length)
	}
	if _, liveCached := opened.session.filmedScenes[1]; liveCached {
		test.Fatal("live take polluted filmedScenes[1]")
	}

	if _, err := opened.Film(test.Context(), FilmRequest{Only: "intro_red..intro_blue"}); err != nil {
		test.Fatal(err)
	}
	afterSlice, exists := opened.session.filmedScenes[0]
	if !exists || afterSlice.Played.Length != cached.Played.Length || afterSlice.PlannedScene.ScenePlay.To != nil {
		test.Fatalf("sliced take overwrote canonical filmedScenes[0]: got exists=%v len=%v to=%v", exists, afterSlice.Played.Length, afterSlice.PlannedScene.ScenePlay.To)
	}

	assembler.setFailure(errors.New("encoder failed"))
	if _, err := opened.Film(test.Context(), FilmRequest{Only: "intro", Fps: 15}); err == nil {
		test.Fatal("expected failed draft take to return error")
	}
	if _, exists := opened.session.filmedScenes[0]; !exists {
		test.Fatal("failed non-canonical take evicted canonical filmedScenes[0]")
	}

	if _, err := opened.Film(test.Context(), FilmRequest{Only: "intro"}); err == nil || !strings.Contains(err.Error(), "encoder failed") {
		test.Fatalf("expected failed canonical take to return encoder error, got %v", err)
	}
	if _, exists := opened.session.filmedScenes[0]; exists {
		test.Fatal("failed canonical take left stale entry in filmedScenes[0]")
	}
	if _, err := opened.Assemble(test.Context(), ""); err == nil {
		test.Fatal("expected assemble to fail after failed canonical take evicted filmedScenes[0]")
	}
}

func TestNonLiveShotAndFilmResetAppStorageAndCookiesWhileLiveTakePreservesThem(test *testing.T) {
	opened := openStudio(test)

	inspectString := func(expression string) string {
		test.Helper()
		answer, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: expression})
		if err != nil {
			test.Fatal(err)
		}
		return fmt.Sprint(answer.(map[string]any)["result"])
	}
	dirtyApp := func(marker string) {
		test.Helper()
		_, err := opened.studio.Inspect(test.Context(), Question{
			Side:       stage.InApp,
			Expression: fmt.Sprintf(`(() => { localStorage.setItem("leak", %q); document.cookie = "leak=%s; path=/"; return "ok"; })()`, marker, marker),
		})
		if err != nil {
			test.Fatal(err)
		}
	}

	if err := opened.studio.Goto(test.Context(), "click_scene", false); err != nil {
		test.Fatal(err)
	}
	dirtyApp("before-shot-at")
	if _, err := opened.studio.Shot(test.Context(), ShotRequest{At: "after_click"}); err != nil {
		test.Fatal(err)
	}
	if stored := inspectString(`localStorage.getItem("leak") ?? ""`); stored != "" {
		test.Fatalf("non-live Shot(At) leaked localStorage: %q", stored)
	}
	if cookie := inspectString(`document.cookie`); strings.Contains(cookie, "before-shot-at") {
		test.Fatalf("non-live Shot(At) leaked cookie: %q", cookie)
	}

	dirtyApp("before-shot-only")
	if _, err := opened.studio.Shot(test.Context(), ShotRequest{Only: "click_scene", Every: "500ms"}); err != nil {
		test.Fatal(err)
	}
	if stored := inspectString(`localStorage.getItem("leak") ?? ""`); stored != "" {
		test.Fatalf("non-live Shot(Only) leaked localStorage: %q", stored)
	}
	if cookie := inspectString(`document.cookie`); strings.Contains(cookie, "before-shot-only") {
		test.Fatalf("non-live Shot(Only) leaked cookie: %q", cookie)
	}

	dirtyApp("before-film")
	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "click_scene"}); err != nil {
		test.Fatal(err)
	}
	if stored := inspectString(`localStorage.getItem("leak") ?? ""`); stored != "" {
		test.Fatalf("canonical Film(Only) leaked localStorage: %q", stored)
	}
	if cookie := inspectString(`document.cookie`); strings.Contains(cookie, "before-film") {
		test.Fatalf("canonical Film(Only) leaked cookie: %q", cookie)
	}

	if err := opened.studio.Goto(test.Context(), "click_scene", false); err != nil {
		test.Fatal(err)
	}
	dirtyApp("live-kept")
	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "here..after_click"}); err != nil {
		test.Fatal(err)
	}
	if stored := inspectString(`localStorage.getItem("leak") ?? ""`); stored != "live-kept" {
		test.Fatalf("live Film(here..after_click) wiped localStorage: got %q, want %q", stored, "live-kept")
	}
	if cookie := inspectString(`document.cookie`); !strings.Contains(cookie, "live-kept") {
		test.Fatalf("live Film(here..after_click) wiped cookie: got %q", cookie)
	}
}

func TestSeparateFilmingOfDissolvingKeptBrowserScenePreservesPreviousClosingCurtain(test *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		io.WriteString(response, clickPage)
	}))
	test.Cleanup(app.Close)
	work := test.TempDir()
	path := filepath.Join(work, "script.jaml")
	writeStudioFile(test, filepath.Join(work, "mfs", "swatch.tsx"), fmt.Sprintf(swatchTemplate, "#ff0000"))
	dissolvingKept := strings.Replace(
		fmt.Sprintf(studioScript, app.URL),
		"    - id: mid_card\n      layers:\n        - name: card\n          template: swatch\n        - keep: app\n",
		"    - id: mid_card\n      layers:\n        - keep: app\n        - name: card\n          template: swatch\n",
		1,
	)
	dissolvingKept = strings.Replace(
		dissolvingKept,
		"    - id: kept_page\n",
		"    - id: kept_page\n      transition: {kind: dissolve, duration: 200ms}\n",
		1,
	)
	writeStudioFile(test, path, dissolvingKept)

	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	opened, err := Open(ctx, Opening{ScriptPath: path, Provide: func(ctx context.Context, loaded script.Script) context.Context {
		return ioc.WithProvided(ctx, loaded,
			ioc.As[speech.VoiceSynthesizer](speech.Silent{}),
			ioc.As[sound.Synthesizer](sound.Silent{}),
			ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()),
		)
	}})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { opened.Close() })
	if problem := opened.State().Problem; problem != "" {
		test.Fatal(problem)
	}

	if _, err := opened.Film(test.Context(), FilmRequest{Only: "mid_card"}); err != nil {
		test.Fatal(err)
	}
	keptFilmed, err := opened.Film(test.Context(), FilmRequest{Only: "kept_page"})
	if err != nil {
		test.Fatal(err)
	}
	if firstColor := colorAt(test, firstFrameOf(test, keptFilmed.Path), 500, 100); !isRed(firstColor) {
		test.Fatalf("dissolving kept_page opened on %v, expected red closing frame of mid_card", firstColor)
	}
}

func TestPerformStepSettlesPlayingGotoBeforeActingOnAppFrame(test *testing.T) {
	opened := openStudio(test)

	if err := opened.studio.Goto(test.Context(), "click_scene", true); err != nil {
		test.Fatal(err)
	}
	if err := opened.studio.PerformStep(test.Context(), `{click: "#go"}`); err != nil {
		test.Fatal(err)
	}
	if state := opened.studio.State(); state.Status != showingStatus {
		test.Fatalf("expected status %q after PerformStep, got %q", showingStatus, state.Status)
	}
	answer, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `document.querySelectorAll('#done').length`})
	if err != nil {
		test.Fatal(err)
	}
	count, parseErr := strconv.Atoi(fmt.Sprint(answer.(map[string]any)["result"]))
	if parseErr != nil || count < 1 {
		test.Fatalf("expected #done to appear after PerformStep click, got %+v (%v)", answer, parseErr)
	}
}

func TestLiveFilmAndShotSettlePlayingGotoBeforeCapturingHereRange(test *testing.T) {
	opened := openStudio(test)

	if err := opened.studio.Goto(test.Context(), "click_scene", true); err != nil {
		test.Fatal(err)
	}
	filmed, err := opened.studio.Film(test.Context(), FilmRequest{Only: "here..after_click"})
	if err != nil {
		test.Fatal(err)
	}
	if filmed.Duration <= 0 {
		test.Fatalf("expected positive duration for live film after playing goto, got %+v", filmed)
	}

	if err := opened.studio.Goto(test.Context(), "click_scene", true); err != nil {
		test.Fatal(err)
	}
	shot, err := opened.studio.Shot(test.Context(), ShotRequest{Only: "here..after_click", Every: "250ms"})
	if err != nil {
		test.Fatal(err)
	}
	if len(shot.Jpeg) == 0 {
		test.Fatal("expected non-empty JPEG strip for live shot after playing goto")
	}
}

func TestShotOnlyUpdatesStudioPositionToCapturedRange(test *testing.T) {
	opened := openStudio(test)

	if err := opened.studio.Goto(test.Context(), "click_scene", false); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.studio.Shot(test.Context(), ShotRequest{Only: "intro", Every: "250ms"}); err != nil {
		test.Fatal(err)
	}
	state := opened.studio.State()
	if state.Position.Scene != 0 || state.Position.SceneId != "intro" {
		test.Fatalf("Shot(Only: intro) left position at %+v, expected scene 0 (intro)", state.Position)
	}

	if _, err := opened.studio.Shot(test.Context(), ShotRequest{Only: "intro_red..intro_blue", Every: "250ms"}); err != nil {
		test.Fatal(err)
	}
	state = opened.studio.State()
	if state.Position.Scene != 0 || state.Position.SceneId != "intro" || state.Position.Beat != 2 {
		test.Fatalf("Shot(Only: intro_red..intro_blue) left position at %+v, expected scene 0 beat 2", state.Position)
	}

	if _, err := opened.studio.Shot(test.Context(), ShotRequest{Only: "intro..after_click", Every: "500ms"}); err != nil {
		test.Fatal(err)
	}
	state = opened.studio.State()
	if state.Position.Scene != 1 || state.Position.SceneId != "click_scene" || state.Position.Beat != 1 {
		test.Fatalf("Shot(Only: intro..after_click) left position at %+v, expected scene 1 (click_scene) beat 1", state.Position)
	}
}

func TestLiveGotoHereSettlesPlayingGotoBeforeContinuing(test *testing.T) {
	opened := openStudio(test)

	if err := opened.studio.Goto(test.Context(), "click_scene", true); err != nil {
		test.Fatal(err)
	}
	if err := opened.studio.Goto(test.Context(), "here", false); err != nil {
		test.Fatalf("Goto(here, false) after playing Goto failed: %v", err)
	}
	state := opened.studio.State()
	if state.Status == brokenStatus || state.Problem != "" || state.Position.SceneId != "click_scene" {
		test.Fatalf("Goto(here, false) left unexpected state: %+v", state)
	}

	if err := opened.studio.Goto(test.Context(), "click_scene", true); err != nil {
		test.Fatal(err)
	}
	if err := opened.studio.Goto(test.Context(), "here", true); err != nil {
		test.Fatalf("Goto(here, true) after playing Goto failed: %v", err)
	}
	state = opened.studio.State()
	if state.Status == brokenStatus || state.Problem != "" || state.Position.SceneId != "click_scene" {
		test.Fatalf("Goto(here, true) left unexpected state: %+v", state)
	}
	opened.studio.Pause()
	opened.awaitStillness(test.Context())
	state = opened.studio.State()
	if state.Status == brokenStatus || state.Problem != "" {
		test.Fatalf("playing run after Goto(here, true) broke: %+v", state)
	}
}

func TestFilmAndShotOnlyUpdatePositionBeatForPartialOpenEndedAndChainedLiveTakes(test *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		io.WriteString(response, clickPage)
	}))
	test.Cleanup(app.Close)
	work := test.TempDir()
	path := filepath.Join(work, "script.jaml")
	writeStudioFile(test, filepath.Join(work, "mfs", "swatch.tsx"), fmt.Sprintf(swatchTemplate, "#ff0000"))
	validScript := strings.Replace(
		fmt.Sprintf(studioScript, app.URL),
		"    - id: mid_card\n      layers:\n        - name: card\n          template: swatch\n        - keep: app\n",
		"    - id: mid_card\n      layers:\n        - keep: app\n        - name: card\n          template: swatch\n",
		1,
	)
	writeStudioFile(test, path, validScript)

	assembler := &_ControllableFilmAssembler{inner: ffmpeg.NewFilmAssembler()}
	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	studio, err := Open(ctx, Opening{ScriptPath: path, Provide: func(ctx context.Context, loaded script.Script) context.Context {
		return ioc.WithProvided(ctx, loaded,
			ioc.As[speech.VoiceSynthesizer](speech.Silent{}),
			ioc.As[sound.Synthesizer](sound.Silent{}),
			ioc.As[film.FilmAssembler](assembler),
		)
	}})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { studio.Close() })
	if problem := studio.State().Problem; problem != "" {
		test.Fatal(problem)
	}
	opened := _Opened{studio: studio, path: path, dir: work}
	opened.awaitStillness(ctx)

	introLastBeat := len(opened.studio.State().Scenes[0].Beats) - 1

	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "intro_red..intro_blue"}); err != nil {
		test.Fatal(err)
	}
	state := opened.studio.State()
	if state.Position.Scene != 0 || state.Position.Beat != introLastBeat {
		test.Fatalf("Film(Only: intro_red..intro_blue) left position %+v, expected scene 0 beat %d", state.Position, introLastBeat)
	}

	if _, err := opened.studio.Shot(test.Context(), ShotRequest{Only: "intro_blue..click_scene", Every: "250ms"}); err != nil {
		test.Fatal(err)
	}
	state = opened.studio.State()
	if state.Position.Scene != 0 || state.Position.Beat != introLastBeat {
		test.Fatalf("Shot(Only: intro_blue..click_scene) left position %+v, expected scene 0 beat %d", state.Position, introLastBeat)
	}

	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "intro_blue..click_scene"}); err != nil {
		test.Fatal(err)
	}
	state = opened.studio.State()
	if state.Position.Scene != 0 || state.Position.Beat != introLastBeat {
		test.Fatalf("Film(Only: intro_blue..click_scene) left position %+v, expected scene 0 beat %d", state.Position, introLastBeat)
	}

	if err := opened.studio.Goto(test.Context(), "click_scene", false); err != nil {
		test.Fatal(err)
	}
	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "here..after_click"}); err != nil {
		test.Fatal(err)
	}
	state = opened.studio.State()
	if state.Position.Scene != 1 || state.Position.Beat != 1 {
		test.Fatalf("Film(Only: here..after_click) left position %+v, expected scene 1 beat 1", state.Position)
	}

	countDone := func() int {
		test.Helper()
		answer, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `document.querySelectorAll('#done').length`})
		if err != nil {
			test.Fatal(err)
		}
		count, err := strconv.Atoi(fmt.Sprint(answer.(map[string]any)["result"]))
		if err != nil {
			test.Fatal(err)
		}
		return count
	}
	doneAfterFirstTake := countDone()
	if doneAfterFirstTake < 1 {
		test.Fatalf("expected at least 1 #done element after Film(here..after_click), got %d", doneAfterFirstTake)
	}

	chained, err := opened.studio.Film(test.Context(), FilmRequest{Only: "here..end"})
	if err != nil {
		test.Fatal(err)
	}
	if len(chained.Scenes) == 0 || chained.Scenes[0] != 1 {
		test.Fatalf("chained Film(Only: here..end) filmed scenes %v, expected to start at scene 1", chained.Scenes)
	}
	if doneAfterChained := countDone(); doneAfterChained != doneAfterFirstTake {
		test.Fatalf("chained Film(Only: here..end) re-executed beat 0 click: #done went from %d to %d", doneAfterFirstTake, doneAfterChained)
	}

	assembler.setFailure(errors.New("scene zero encoder failure"))
	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "intro..kept_page"}); err == nil {
		test.Fatal("expected Film(Only: intro..kept_page) to fail on scene 0")
	}
	failedState := opened.studio.State()
	if failedState.Position.Scene != 0 || failedState.Status != showingStatus {
		test.Fatalf("failed multi-scene Film left unexpected state: position=%+v status=%q", failedState.Position, failedState.Status)
	}
}

func TestFilmDensityOverrideRestoresLiveStageAtReachedPosition(test *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		io.WriteString(response, clickPage)
	}))
	test.Cleanup(app.Close)
	work := test.TempDir()
	path := filepath.Join(work, "script.jaml")
	writeStudioFile(test, filepath.Join(work, "mfs", "swatch.tsx"), fmt.Sprintf(swatchTemplate, "#ff0000"))
	validScript := strings.Replace(
		fmt.Sprintf(studioScript, app.URL),
		"    - id: mid_card\n      layers:\n        - name: card\n          template: swatch\n        - keep: app\n",
		"    - id: mid_card\n      layers:\n        - keep: app\n        - name: card\n          template: swatch\n",
		1,
	)
	writeStudioFile(test, path, validScript)

	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	studio, err := Open(ctx, Opening{ScriptPath: path, Provide: func(ctx context.Context, loaded script.Script) context.Context {
		return ioc.WithProvided(ctx, loaded,
			ioc.As[speech.VoiceSynthesizer](speech.Silent{}),
			ioc.As[sound.Synthesizer](sound.Silent{}),
			ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()),
		)
	}})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { studio.Close() })
	if problem := studio.State().Problem; problem != "" {
		test.Fatal(problem)
	}
	opened := _Opened{studio: studio, path: path, dir: work}
	opened.awaitStillness(ctx)

	countDone := func() int {
		test.Helper()
		answer, inspectErr := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `document.querySelectorAll('#done').length`})
		if inspectErr != nil {
			test.Fatal(inspectErr)
		}
		count, parseErr := strconv.Atoi(fmt.Sprint(answer.(map[string]any)["result"]))
		if parseErr != nil {
			test.Fatal(parseErr)
		}
		return count
	}

	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "intro..after_click", Density: 2}); err != nil {
		test.Fatal(err)
	}
	state := opened.studio.State()
	if state.Position.Scene != 1 || state.Position.Beat != 1 {
		test.Fatalf("Film(intro..after_click, Density: 2) left position %+v, expected scene 1 beat 1", state.Position)
	}

	shotHere, err := opened.studio.Shot(test.Context(), ShotRequest{At: "here"})
	if err != nil {
		test.Fatal(err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(shotHere.Jpeg))
	if err != nil {
		test.Fatal(err)
	}
	if decoded.Bounds().Dx() != 640 || decoded.Bounds().Dy() != 360 {
		test.Fatalf("Shot(At: here) after density override was %dx%d, want 640x360", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}
	if len(shotHere.Report.Layers) == 0 {
		test.Fatalf("Shot(At: here) after density override had empty Layers report")
	}
	if seen := colorAt(test, shotHere.Jpeg, 500, 100); !isGreen(seen) {
		test.Fatalf("Shot(At: here) after density override saw %v, expected green clicked app background", seen)
	}

	doneBeforeChain := countDone()
	if doneBeforeChain < 1 {
		test.Fatalf("expected #done count >= 1 after density-overridden intro..after_click, got %d", doneBeforeChain)
	}

	chained, err := opened.studio.Film(test.Context(), FilmRequest{Only: "here..end"})
	if err != nil {
		test.Fatal(err)
	}
	if len(chained.Scenes) == 0 || chained.Scenes[0] != 1 {
		test.Fatalf("chained Film(Only: here..end) filmed scenes %v, expected to start at scene 1", chained.Scenes)
	}
	if doneAfterChain := countDone(); doneAfterChain != doneBeforeChain {
		test.Fatalf("chained Film(Only: here..end) re-clicked #go: #done went from %d to %d", doneBeforeChain, doneAfterChain)
	}

	if _, err := opened.studio.Film(test.Context(), FilmRequest{Only: "intro", Density: 2}); err != nil {
		test.Fatal(err)
	}
	introShot, err := opened.studio.Shot(test.Context(), ShotRequest{At: "here"})
	if err != nil {
		test.Fatal(err)
	}
	introDecoded, err := jpeg.Decode(bytes.NewReader(introShot.Jpeg))
	if err != nil {
		test.Fatal(err)
	}
	if introDecoded.Bounds().Dx() != 640 || introDecoded.Bounds().Dy() != 360 {
		test.Fatalf("Shot(At: here) after intro density override was %dx%d, want 640x360", introDecoded.Bounds().Dx(), introDecoded.Bounds().Dy())
	}
	if len(introShot.Report.Layers) == 0 {
		test.Fatalf("Shot(At: here) after intro density override had empty Layers report")
	}
	if seen := colorAt(test, introShot.Jpeg, 320, 180); !isBlue(seen) {
		test.Fatalf("Shot(At: here) after intro density override saw %v, expected blue swatch", seen)
	}
	if err := opened.studio.PerformStep(test.Context(), `{layer: {name: card, state: red}}`); err != nil {
		test.Fatalf("PerformStep on card layer after intro density override failed: %v", err)
	}
	if seen := opened.shotColor(test, ShotRequest{At: "here"}); !isRed(seen) {
		test.Fatalf("expected red swatch after PerformStep, saw %v", seen)
	}
}

func TestEditingScriptSizeOrDensityReloadsAndRestoresVisibleStage(test *testing.T) {
	opened := openStudio(test)

	if err := opened.studio.Goto(test.Context(), "click_scene", false); err != nil {
		test.Fatal(err)
	}

	written, err := os.ReadFile(opened.path)
	if err != nil {
		test.Fatal(err)
	}
	resized := strings.Replace(string(written), "size: {width: 640, height: 360}", "size: {width: 800, height: 450}", 1)
	if resized == string(written) {
		test.Fatal("failed to update moviefilm.size in test script")
	}
	writeStudioFile(test, opened.path, resized)
	opened.studio.Settle(test.Context())

	state := opened.studio.State()
	if state.Problem != "" {
		test.Fatalf("reload after size edit failed: %s", state.Problem)
	}
	if state.Size != (script.Size{Width: 800, Height: 450}) {
		test.Fatalf("state.Size after size edit = %+v, want 800x450", state.Size)
	}

	resizedShot, err := opened.studio.Shot(test.Context(), ShotRequest{At: "here"})
	if err != nil {
		test.Fatal(err)
	}
	resizedImage, err := jpeg.Decode(bytes.NewReader(resizedShot.Jpeg))
	if err != nil {
		test.Fatal(err)
	}
	if resizedImage.Bounds().Dx() != 800 || resizedImage.Bounds().Dy() != 450 {
		test.Fatalf("Shot(At: here) after size edit was %dx%d, want 800x450", resizedImage.Bounds().Dx(), resizedImage.Bounds().Dy())
	}
	if len(resizedShot.Report.Layers) == 0 {
		test.Fatalf("Shot(At: here) after size edit had empty Layers report")
	}
	goAnswer, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `document.querySelectorAll('#go').length`})
	if err != nil {
		test.Fatalf("inspecting #go after size edit failed: %v", err)
	}
	if count, parseErr := strconv.Atoi(fmt.Sprint(goAnswer.(map[string]any)["result"])); parseErr != nil || count != 1 {
		test.Fatalf("expected #go count 1 after size edit, got %+v (%v)", goAnswer, parseErr)
	}
	if err := opened.studio.PerformStep(test.Context(), `{click: "#go"}`); err != nil {
		test.Fatalf("PerformStep click after size edit failed: %v", err)
	}
	doneAnswer, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `document.querySelectorAll('#done').length`})
	if err != nil {
		test.Fatal(err)
	}
	if count, parseErr := strconv.Atoi(fmt.Sprint(doneAnswer.(map[string]any)["result"])); parseErr != nil || count < 1 {
		test.Fatalf("expected #done after PerformStep click, got %+v (%v)", doneAnswer, parseErr)
	}

	withDensity := strings.Replace(resized, "size: {width: 800, height: 450}\n  fps: 30", "size: {width: 800, height: 450}\n  density: 2\n  fps: 30", 1)
	if withDensity == resized {
		test.Fatal("failed to insert moviefilm.density in test script")
	}
	writeStudioFile(test, opened.path, withDensity)
	opened.studio.Settle(test.Context())

	state = opened.studio.State()
	if state.Problem != "" {
		test.Fatalf("reload after density edit failed: %s", state.Problem)
	}

	denseShot, err := opened.studio.Shot(test.Context(), ShotRequest{At: "here"})
	if err != nil {
		test.Fatal(err)
	}
	denseImage, err := jpeg.Decode(bytes.NewReader(denseShot.Jpeg))
	if err != nil {
		test.Fatal(err)
	}
	if denseImage.Bounds().Dx() != 1600 || denseImage.Bounds().Dy() != 900 {
		test.Fatalf("Shot(At: here) after density=2 edit was %dx%d, want 1600x900", denseImage.Bounds().Dx(), denseImage.Bounds().Dy())
	}
	if len(denseShot.Report.Layers) == 0 {
		test.Fatalf("Shot(At: here) after density=2 edit had empty Layers report")
	}
	goAfterDensity, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `document.querySelectorAll('#go').length`})
	if err != nil {
		test.Fatalf("inspecting #go after density edit failed: %v", err)
	}
	if count, parseErr := strconv.Atoi(fmt.Sprint(goAfterDensity.(map[string]any)["result"])); parseErr != nil || count != 1 {
		test.Fatalf("expected #go count 1 after density edit, got %+v (%v)", goAfterDensity, parseErr)
	}
}

func TestGotoPausedAndPerformStepWaitForAllParallelBranchesBeforeSettling(test *testing.T) {
	delayedPage := `<!doctype html><meta charset="utf-8"><style>body { margin: 0; background: #ffff00 } #go { position: absolute; left: 200px; top: 200px; width: 100px; height: 40px } #after { position: absolute; left: 200px; top: 260px; width: 100px; height: 40px }</style>
<button id="go">go</button><script>
document.getElementById("go").addEventListener("click", () => {
  setTimeout(() => {
    document.body.insertAdjacentHTML("beforeend", '<div id="done">done<button id="after">after</button></div>');
    document.getElementById("after").addEventListener("click", () => {
      document.body.insertAdjacentHTML("beforeend", '<div id="clicked-after">ok</div>');
    });
  }, 150);
});
</script>`

	app := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "text/html")
		io.WriteString(response, delayedPage)
	}))
	test.Cleanup(app.Close)

	work := test.TempDir()
	path := filepath.Join(work, "script.jaml")
	writeStudioFile(test, filepath.Join(work, "mfs", "swatch.tsx"), fmt.Sprintf(swatchTemplate, "#ff0000"))
	scriptBody := fmt.Sprintf(`
config:
  app: %s

voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  swatch:
    jsx: mfs/swatch.tsx
    states: [red, blue]

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  captions: {burn: false, file: false}
  scenes:
    - id: intro
      layers:
        - name: card
          template: swatch
      steps:
        - say: "Intro."
    - id: parallel_scene
      layers:
        - name: app
          browser:
            url: ${config.app + "/delayed"}
            ready: "#go"
      steps:
        - parallel:
            - wait: 500ms
            - steps:
                - click: "#go"
                - wait: {ready: "#done"}
        - say: "After parallel."
`, app.URL)
	writeStudioFile(test, path, scriptBody)

	ctx, cancel := context.WithTimeout(test.Context(), 2*time.Minute)
	test.Cleanup(cancel)
	studio, err := Open(ctx, Opening{ScriptPath: path, Provide: func(ctx context.Context, loaded script.Script) context.Context {
		return ioc.WithProvided(ctx, loaded,
			ioc.As[speech.VoiceSynthesizer](speech.Silent{}),
			ioc.As[sound.Synthesizer](sound.Silent{}),
			ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()),
		)
	}})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { studio.Close() })
	if problem := studio.State().Problem; problem != "" {
		test.Fatal(problem)
	}
	opened := _Opened{studio: studio, path: path, dir: work}
	opened.awaitStillness(ctx)

	countSelector := func(selector string) int {
		test.Helper()
		answer, inspectErr := opened.studio.Inspect(test.Context(), Question{
			Side:       stage.InApp,
			Expression: fmt.Sprintf(`document.querySelectorAll(%q).length`, selector),
		})
		if inspectErr != nil {
			test.Fatal(inspectErr)
		}
		count, parseErr := strconv.Atoi(fmt.Sprint(answer.(map[string]any)["result"]))
		if parseErr != nil {
			test.Fatal(parseErr)
		}
		return count
	}

	if err := opened.studio.Goto(test.Context(), "parallel_scene", false); err != nil {
		test.Fatal(err)
	}
	if doneCount := countSelector("#done"); doneCount != 1 {
		test.Fatalf("Goto(parallel_scene, false) settled before parallel click+ready branch completed: #done count = %d, want 1", doneCount)
	}

	if err := opened.studio.Goto(test.Context(), "intro", false); err != nil {
		test.Fatal(err)
	}
	if err := opened.studio.Goto(test.Context(), "parallel_scene", true); err != nil {
		test.Fatal(err)
	}
	if err := opened.studio.PerformStep(test.Context(), `{click: "#after"}`); err != nil {
		test.Fatalf("PerformStep after playing Goto(parallel_scene, true) failed: %v", err)
	}
	if doneCount := countSelector("#done"); doneCount != 1 {
		test.Fatalf("PerformStep settled before parallel branch completed: #done count = %d, want 1", doneCount)
	}
	if clickedAfter := countSelector("#clicked-after"); clickedAfter != 1 {
		test.Fatalf("PerformStep click on #after did not fire: #clicked-after count = %d, want 1", clickedAfter)
	}
}

func TestLoadResetReloadRecoversVisibleStageAfterTemplatePageError(test *testing.T) {
	opened := openStudio(test)
	if err := opened.studio.Goto(test.Context(), "click_scene", false); err != nil {
		test.Fatal(err)
	}

	originalScriptBytes, err := os.ReadFile(opened.path)
	if err != nil {
		test.Fatal(err)
	}
	originalScript := string(originalScriptBytes)
	resized := strings.Replace(originalScript, "size: {width: 640, height: 360}", "size: {width: 800, height: 450}", 1)
	if resized == originalScript {
		test.Fatal("failed to replace moviefilm.size in test script")
	}

	swatchPath := filepath.Join(opened.dir, "mfs", "swatch.tsx")
	originalSwatchBytes, err := os.ReadFile(swatchPath)
	if err != nil {
		test.Fatal(err)
	}
	originalSwatch := string(originalSwatchBytes)

	writeStudioFile(test, opened.path, resized)
	writeStudioFile(test, swatchPath, "throw new Error(\"boom\");\n"+originalSwatch)
	opened.studio.Settle(test.Context())

	if state := opened.studio.State(); state.Status != brokenStatus || state.Problem == "" {
		test.Fatalf("expected broken status after top-level template throw during size reload, got %+v", state)
	}

	writeStudioFile(test, swatchPath, originalSwatch)
	opened.studio.Settle(test.Context())

	state := opened.studio.State()
	if state.Problem != "" || state.Status == brokenStatus {
		test.Fatalf("expected recovery after fixing template throw, got %+v", state)
	}
	if state.Size != (script.Size{Width: 800, Height: 450}) {
		test.Fatalf("state.Size = %+v, want 800x450", state.Size)
	}

	shot, err := opened.studio.Shot(test.Context(), ShotRequest{At: "here"})
	if err != nil {
		test.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(shot.Jpeg))
	if err != nil {
		test.Fatal(err)
	}
	if img.Bounds().Dx() != 800 || img.Bounds().Dy() != 450 {
		test.Fatalf("Shot(At: here) after recovery was %dx%d, want 800x450", img.Bounds().Dx(), img.Bounds().Dy())
	}
	if len(shot.Report.Layers) == 0 {
		test.Fatalf("Shot(At: here) after recovery had empty Layers report")
	}
	goAnswer, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `document.querySelectorAll('#go').length`})
	if err != nil {
		test.Fatalf("inspecting #go after recovery failed: %v", err)
	}
	if count, parseErr := strconv.Atoi(fmt.Sprint(goAnswer.(map[string]any)["result"])); parseErr != nil || count != 1 {
		test.Fatalf("expected #go count 1 after recovery, got %+v (%v)", goAnswer, parseErr)
	}
}

func TestLoadResetReloadRecoversVisibleStageAfterRestoreFailure(test *testing.T) {
	opened := openStudio(test)
	if err := opened.studio.Goto(test.Context(), "after_click", false); err != nil {
		test.Fatal(err)
	}

	originalScriptBytes, err := os.ReadFile(opened.path)
	if err != nil {
		test.Fatal(err)
	}
	originalScript := string(originalScriptBytes)
	resized := strings.Replace(originalScript, "size: {width: 640, height: 360}", "size: {width: 800, height: 450}", 1)
	if resized == originalScript {
		test.Fatal("failed to replace moviefilm.size in test script")
	}
	brokenRestore := strings.Replace(resized, `- click: "#go"`, "- layer: {name: pointer, show: true, at: \"app #missing\"}\n                - click: \"#go\"", 1)
	if brokenRestore == resized {
		test.Fatal("failed to inject failing restore step in test script")
	}

	writeStudioFile(test, opened.path, brokenRestore)
	opened.studio.Settle(test.Context())

	if state := opened.studio.State(); state.Status != brokenStatus || state.Problem == "" {
		test.Fatalf("expected broken status when restoreStageTo fails after size change, got %+v", state)
	}

	writeStudioFile(test, opened.path, resized)
	opened.studio.Settle(test.Context())

	state := opened.studio.State()
	if state.Problem != "" || state.Status == brokenStatus {
		test.Fatalf("expected recovery after fixing restore step, got %+v", state)
	}
	shot, err := opened.studio.Shot(test.Context(), ShotRequest{At: "here"})
	if err != nil {
		test.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(shot.Jpeg))
	if err != nil {
		test.Fatal(err)
	}
	if img.Bounds().Dx() != 800 || img.Bounds().Dy() != 450 {
		test.Fatalf("Shot(At: here) after restore recovery was %dx%d, want 800x450", img.Bounds().Dx(), img.Bounds().Dy())
	}
	if len(shot.Report.Layers) == 0 {
		test.Fatalf("Shot(At: here) after restore recovery had empty Layers report")
	}
	doneAnswer, err := opened.studio.Inspect(test.Context(), Question{Side: stage.InApp, Expression: `document.querySelectorAll('#done').length`})
	if err != nil {
		test.Fatalf("inspecting #done after restore recovery failed: %v", err)
	}
	if count, parseErr := strconv.Atoi(fmt.Sprint(doneAnswer.(map[string]any)["result"])); parseErr != nil || count < 1 {
		test.Fatalf("expected #done count >= 1 after restore recovery, got %+v (%v)", doneAnswer, parseErr)
	}
}
