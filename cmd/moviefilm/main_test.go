package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/stage"
	"github.com/gleno/moviefilm/internal/studio"
)

func TestAScriptBecomesAFilmWithPictureSoundAndCaptions(test *testing.T) {
	example := filepath.Join("..", "..", "examples", "hello")
	out := filepath.Join(test.TempDir(), "film.mp4")
	captions := strings.TrimSuffix(out, ".mp4") + ".vtt"

	err := run([]string{"film", "--rehearse", "--standalone", "-o", out, filepath.Join(example, "script.jaml")})

	if err != nil {
		test.Fatal(err)
	}
	if _, err := os.Stat(strings.TrimSuffix(out, ".mp4") + ".html"); err == nil {
		test.Errorf("filming without --html unexpectedly wrote an HTML file")
	}
	probed, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration:stream=codec_type,width,height", "-of", "default=nw=1", out).CombinedOutput()
	if err != nil {
		test.Fatalf("%v\n%s", err, probed)
	}
	for _, expected := range []string{"codec_type=video", "codec_type=audio", "width=1280", "height=720"} {
		if !strings.Contains(string(probed), expected) {
			test.Errorf("expected %s in\n%s", expected, probed)
		}
	}
	length, _ := strconv.ParseFloat(regexp.MustCompile(`duration=([0-9.]+)`).FindStringSubmatch(string(probed))[1], 64)
	if length < 15 || length > 45 {
		test.Errorf("the film lasts %.1f seconds", length)
	}
	written, err := os.ReadFile(captions)
	if err != nil {
		test.Fatal(err)
	}
	if !strings.HasPrefix(string(written), "WEBVTT\n") || !strings.Contains(string(written), "This film was made from a script.") || strings.Count(string(written), "That is all for now.") != 1 {
		test.Errorf("the captions are\n%s", written)
	}
	if strings.Contains(string(written), "<chime") || !strings.Contains(string(written), "\nAn overlay can point at what just happened.\n") {
		test.Errorf("a sound mark reached the captions:\n%s", written)
	}
}

func TestHtmlOnlyFilmWritesDomCassetteWithoutMp4AndRejectsMp4OutputWithHtmlFlag(test *testing.T) {
	example := filepath.Join("..", "..", "examples", "hello")
	scriptPath := filepath.Join(example, "script.jaml")
	dir := test.TempDir()

	if err := run([]string{"film", "--rehearse", "--standalone", "--html", "-o", filepath.Join(dir, "bad.mp4"), scriptPath}); err == nil || !strings.Contains(err.Error(), ".html") {
		test.Fatalf("expected error for --html with .mp4 output, got %v", err)
	}

	outHtml := filepath.Join(dir, "demo.html")
	if err := run([]string{"film", "--rehearse", "--standalone", "-o", outHtml, scriptPath}); err != nil {
		test.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo.mp4")); err == nil {
		test.Errorf("HTML-only mode unexpectedly wrote demo.mp4")
	}
	playerBytes, err := os.ReadFile(outHtml)
	if err != nil {
		test.Fatal(err)
	}
	player := string(playerBytes)
	if strings.Contains(player, `class="cassette"`) {
		test.Errorf("HTML player still contains obsolete video cassette tags")
	}
	for _, expected := range []string{`<script id="soundtrack" type="text/plain">`, `"mountLayer"`, `"placeApp"`, `"setCaption"`, `"liftCurtain"`, `"key"`, `"snapshot"`, `Hello, Borat!`, `"id":"outro"`} {
		if !strings.Contains(player, expected) {
			test.Errorf("the player misses %s", expected)
		}
	}
	if strings.Contains(player, "localhost:47631") {
		test.Errorf("the player still points at the filmed site")
	}

	// Open the generated HTML offline from file:// in Chromium and verify DOM cassette playback.
	driver, err := playwright.Run(&playwright.RunOptions{Browsers: []string{"chromium"}, Verbose: false})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { driver.Stop() })
	browser, err := driver.Chromium.Launch(playwright.BrowserTypeLaunchOptions{Headless: playwright.Bool(true)})
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { browser.Close() })
	page, err := browser.NewPage(playwright.BrowserNewPageOptions{Viewport: &playwright.Size{Width: 1280, Height: 780}})
	if err != nil {
		test.Fatal(err)
	}
	if err := page.Context().SetOffline(true); err != nil {
		test.Fatal(err)
	}
	var pageProblems []string
	page.OnPageError(func(thrown error) { pageProblems = append(pageProblems, thrown.Error()) })
	if _, err := page.Goto("file://" + outHtml); err != nil {
		test.Fatal(err)
	}
	if _, err := page.WaitForFunction(`() => document.body.dataset.state === "paused"`, nil, playwright.PageWaitForFunctionOptions{Timeout: playwright.Float(15000)}); err != nil {
		test.Fatalf("player did not settle at 0: %v", err)
	}
	// Seek into the end of the demo scene where "Hello, Borat!" and the callout overlay are both visible.
	demoTime, err := page.Evaluate(`() => {
		const f = JSON.parse(document.getElementById("film").textContent);
		const demo = f.scenes.find(s => s.id === "demo");
		return demo.starts + demo.length - 100;
	}`)
	if err != nil {
		test.Fatal(err)
	}
	if _, err := page.Evaluate(`(at) => window.moviefilmPlayer.seek(at).then(() => window.moviefilmPlayer.settled())`, demoTime); err != nil {
		test.Fatal(err)
	}
	greeting, err := page.Evaluate(`() => {
		const stageDoc = document.querySelector("#scaler iframe").contentDocument;
		const appDoc = stageDoc.querySelector("#moviefilm-app iframe")?.contentDocument;
		return {
			hasVideo: stageDoc.querySelector("#moviefilm-app video") !== null,
			nameValue: appDoc?.getElementById("name")?.value ?? "",
			greeting: appDoc?.getElementById("greeting")?.textContent ?? "",
		};
	}`)
	if err != nil {
		test.Fatal(err)
	}
	seen := greeting.(map[string]any)
	if seen["hasVideo"] != false || seen["nameValue"] != "Borat" || seen["greeting"] != "Hello, Borat!" {
		test.Fatalf("offline DOM cassette state = %+v, want hasVideo=false nameValue=Borat greeting='Hello, Borat!'", seen)
	}
	// Seek backward to intro scene (0ms) and verify clean rewind.
	if _, err := page.Evaluate(`() => window.moviefilmPlayer.seek(0).then(() => window.moviefilmPlayer.settled())`); err != nil {
		test.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if len(pageProblems) > 0 {
		test.Errorf("offline playback reported page errors: %v", pageProblems)
	}
}

func TestSlicedDraftFilmWritesIntoWorkshopClipsWithoutOverwritingMainFilm(test *testing.T) {
	example := filepath.Join("..", "..", "examples", "hello")
	clip := filepath.Join(example, ".moviefilm", "clips", "demo_callout--demo_end.mp4")
	os.Remove(clip)
	test.Cleanup(func() { os.Remove(clip) })

	if err := run([]string{"film", "--only", "demo_callout..demo_end", "--draft", "--standalone", filepath.Join(example, "script.jaml")}); err != nil {
		test.Fatal(err)
	}
	probed, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration:stream=r_frame_rate", "-of", "default=nw=1", clip).CombinedOutput()
	if err != nil {
		test.Fatalf("%v\n%s", err, probed)
	}
	if !strings.Contains(string(probed), "r_frame_rate=15/1") {
		test.Errorf("expected 15fps draft clip, got:\n%s", probed)
	}
}

func TestCheckValidatesJamlAndBundlesTemplatesWithoutFilming(test *testing.T) {
	example := filepath.Join("..", "..", "examples", "hello")
	if err := run([]string{"check", filepath.Join(example, "script.jaml")}); err != nil {
		test.Fatal(err)
	}

	brokenDir := test.TempDir()
	os.MkdirAll(filepath.Join(brokenDir, "mfs"), 0o755)
	os.WriteFile(filepath.Join(brokenDir, "mfs", "bad.tsx"), []byte(`export function One() { return <div/> } export function Two() { return <div/> }`), 0o644)
	os.WriteFile(filepath.Join(brokenDir, "script.jaml"), []byte(`
voices:
  v: {provider: silent, model: none, id: none, default: true}
templates:
  bad: {jsx: mfs/bad.tsx}
moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  scenes:
    - id: one
      layers:
        - name: bad
          template: bad
      steps:
        - wait: 1s
`), 0o644)
	if err := run([]string{"check", filepath.Join(brokenDir, "script.jaml")}); err == nil {
		test.Errorf("check should fail on template exporting two components")
	}
}

func TestShotWritesJpegAndPrintsStructuredDiagnostics(test *testing.T) {
	example := filepath.Join("..", "..", "examples", "hello")
	out := filepath.Join(test.TempDir(), "callout.jpg")

	oldStdout := os.Stdout
	readPipe, writePipe, err := os.Pipe()
	if err != nil {
		test.Fatal(err)
	}
	os.Stdout = writePipe
	runErr := run([]string{"shot", "--at", "demo_callout", "--standalone", "-o", out, filepath.Join(example, "script.jaml")})
	writePipe.Close()
	os.Stdout = oldStdout
	stdoutBytes, _ := io.ReadAll(readPipe)
	readPipe.Close()

	if runErr != nil {
		test.Fatalf("shot failed: %v\nstdout: %s", runErr, stdoutBytes)
	}
	info, err := os.Stat(out)
	if err != nil || info.Size() < 2000 {
		test.Errorf("shot JPEG at %s invalid: %v %v", out, info, err)
	}
	var parsed _ShotOutput
	if err := json.Unmarshal(stdoutBytes, &parsed); err != nil {
		test.Fatalf("stdout is not valid JSON: %v\n%s", err, stdoutBytes)
	}
	if parsed.Image != out || parsed.Stage.Width != 1280 || len(parsed.Layers) == 0 {
		test.Errorf("unexpected shot JSON report: %+v", parsed)
	}
}

func TestAnUnknownCommandIsRefused(test *testing.T) {
	if err := run([]string{"dance"}); err == nil || !strings.Contains(err.Error(), "studio") {
		test.Errorf("expected the usage, got %v", err)
	}
}

func TestStudioAutoReusesWarmServerForShotAndAssemblesTakes(test *testing.T) {
	example := filepath.Join("..", "..", "examples", "hello")
	scriptPath := filepath.Join(example, "script.jaml")
	assembledOut := filepath.Join(test.TempDir(), "assembled.mp4")

	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		test.Fatal(err)
	}
	port := reserved.Addr().(*net.TCPAddr).Port
	reserved.Close()

	announced, logged := io.Pipe()
	log.SetOutput(logged)
	test.Cleanup(func() { log.SetOutput(os.Stderr) })
	ctx, cancel := context.WithCancel(test.Context())
	served := make(chan error, 1)
	go func() {
		served <- runStudio(ctx, []string{"--rehearse", "--port", strconv.Itoa(port), "-o", assembledOut, scriptPath})
	}()
	lines := bufio.NewScanner(announced)
	address := ""
	for address == "" && lines.Scan() {
		if _, found, isAnnounced := strings.Cut(lines.Text(), "studio at "); isAnnounced {
			address = found
		}
	}
	go io.Copy(io.Discard, announced)

	healthResp, err := http.Get(address + "/health")
	if err != nil {
		test.Fatalf("GET /health failed: %v", err)
	}
	healthBody, _ := io.ReadAll(healthResp.Body)
	healthResp.Body.Close()
	var health struct {
		Ok     bool   `json:"ok"`
		Voices string `json:"voices"`
	}
	if err := json.Unmarshal(healthBody, &health); err != nil || !health.Ok || health.Voices != "cached" {
		test.Errorf("expected /health voices=cached, got %s (err=%v)", healthBody, err)
	}
	lockInfo, foundLock := studio.FindLiveStudioInfo(test.Context(), scriptPath)
	if !foundLock || lockInfo.Voices != "cached" {
		test.Errorf("expected studio lock voices=cached, got %+v found=%v", lockInfo, foundLock)
	}
	if err := run([]string{"film", "--studio", address, scriptPath}); err == nil || !strings.Contains(err.Error(), "cached") || !strings.Contains(err.Error(), "live") {
		test.Errorf("expected voice mismatch error against --rehearse studio, got %v", err)
	}

	shotOut := filepath.Join(test.TempDir(), "warm-shot.jpg")
	if err := run([]string{"shot", "--at", "intro_detail", "-o", shotOut, scriptPath}); err != nil {
		test.Fatalf("warm-proxied shot failed: %v", err)
	}
	if info, err := os.Stat(shotOut); err != nil || info.Size() < 2000 {
		test.Errorf("warm-proxied shot file invalid: %v %v", info, err)
	}

	post := func(path string, body string) string {
		resp, err := http.Post(address+path, "application/json", strings.NewReader(body))
		if err != nil {
			test.Fatal(err)
		}
		defer resp.Body.Close()
		answer, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			test.Fatalf("%s answered %d: %s", path, resp.StatusCode, answer)
		}
		return string(answer)
	}

	post("/film", `{"only":"intro"}`)
	post("/film", `{"only":"outro"}`)
	assembled := post("/assemble", `{}`)
	if !strings.Contains(assembled, `"scenes":[0,2]`) {
		test.Errorf("assembling answered %s", assembled)
	}
	if info, err := os.Stat(assembledOut); err != nil || info.Size() < 1000 {
		test.Errorf("assembled MP4 missing: %v %v", info, err)
	}

	cancel()
	if err := <-served; err != nil {
		test.Errorf("studio ended with %v", err)
	}
}

func TestInvalidVoicesFlagIsRejectedEvenWithStudioUrl(test *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		hits.Add(1)
		http.Error(response, "unexpected request", http.StatusInternalServerError)
	}))
	defer server.Close()

	scriptPath := filepath.Join(test.TempDir(), "script.jaml")
	cases := [][]string{
		{"shot", "--voices=bogus", "--studio", server.URL, scriptPath},
		{"film", "--voices=bogus", "--studio", server.URL, scriptPath},
		{"film", "--draft", "--voices=bogus", "--studio", server.URL, scriptPath},
		{"shot", "--rehearse", "--voices=bogus", "--studio", server.URL, scriptPath},
		{"studio", "--voices=bogus", scriptPath},
	}
	for _, arguments := range cases {
		err := run(arguments)
		if err == nil || !strings.Contains(err.Error(), "invalid --voices") {
			test.Errorf("run(%v) = %v, want invalid --voices error", arguments, err)
		}
	}
	if hits.Load() != 0 {
		test.Errorf("expected zero requests to studio on invalid --voices, got %d", hits.Load())
	}
}

func TestExplicitStudioVoiceModeMismatchReturnsError(test *testing.T) {
	var actionHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			response.Header().Set("Content-Type", "application/json")
			io.WriteString(response, `{"ok":true,"status":"paused","voices":"cached"}`)
			return
		}
		actionHits.Add(1)
		http.Error(response, "should not be called", http.StatusInternalServerError)
	}))
	defer server.Close()

	scriptPath := filepath.Join(test.TempDir(), "script.jaml")
	cases := [][]string{
		{"film", "--voices=live", "--studio", server.URL, scriptPath},
		{"film", "--studio", server.URL, scriptPath},
		{"shot", "--voices=silent", "--studio", server.URL, scriptPath},
	}
	for _, arguments := range cases {
		err := run(arguments)
		if err == nil || !strings.Contains(err.Error(), "cached") {
			test.Errorf("run(%v) = %v, want voice mode mismatch error", arguments, err)
		}
	}
	if actionHits.Load() != 0 {
		test.Errorf("expected zero /shot or /film calls on mismatched studio, got %d", actionHits.Load())
	}
}

func TestAutoDiscoveredStudioIsBypassedWhenVoicesOrBudgetMismatch(test *testing.T) {
	newMockStudio := func(voices string) (*httptest.Server, *atomic.Int32) {
		var actionHits atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			if request.URL.Path == "/health" {
				response.Header().Set("Content-Type", "application/json")
				io.WriteString(response, `{"ok":true,"status":"paused","voices":"`+voices+`"}`)
				return
			}
			actionHits.Add(1)
			http.Error(response, "studio should have been bypassed", http.StatusInternalServerError)
		}))
		test.Cleanup(server.Close)
		return server, &actionHits
	}

	var logBuffer bytes.Buffer
	log.SetOutput(&logBuffer)
	test.Cleanup(func() { log.SetOutput(os.Stderr) })

	cachedServer, cachedHits := newMockStudio("cached")
	cachedScript := filepath.Join(test.TempDir(), "script.jaml")
	removeCachedLock, err := studio.WriteLockWithVoices(cachedScript, cachedServer.URL, "cached")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(removeCachedLock)

	logBuffer.Reset()
	if err := run([]string{"film", cachedScript}); err == nil {
		test.Fatalf("expected standalone film to fail on missing script")
	}
	if cachedHits.Load() != 0 {
		test.Errorf("expected cached studio to be bypassed for live film, got %d hits", cachedHits.Load())
	}
	if !strings.Contains(logBuffer.String(), "ignoring studio") || !strings.Contains(logBuffer.String(), "voice mode mismatch") {
		test.Errorf("expected voice mismatch log line, got %q", logBuffer.String())
	}

	logBuffer.Reset()
	if err := run([]string{"film", "--draft", "--max-characters", "100", cachedScript}); err == nil {
		test.Fatalf("expected standalone film with --max-characters to fail on missing script")
	}
	if err := run([]string{"film", "--draft", "--max-sound", "5s", cachedScript}); err == nil {
		test.Fatalf("expected standalone film with --max-sound to fail on missing script")
	}
	if cachedHits.Load() != 0 {
		test.Errorf("expected cached studio to be bypassed for custom budget flags, got %d hits", cachedHits.Load())
	}

	liveServer, liveHits := newMockStudio("live")
	liveScript := filepath.Join(test.TempDir(), "script.jaml")
	removeLiveLock, err := studio.WriteLockWithVoices(liveScript, liveServer.URL, "live")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(removeLiveLock)

	for _, arguments := range [][]string{
		{"film", "--draft", liveScript},
		{"film", "--rehearse", liveScript},
		{"film", "--voices=silent", liveScript},
		{"shot", liveScript},
	} {
		logBuffer.Reset()
		if err := run(arguments); err == nil {
			test.Errorf("expected %v to bypass live studio and fail on missing script", arguments)
		}
		if !strings.Contains(logBuffer.String(), "ignoring studio") || !strings.Contains(logBuffer.String(), "voice mode mismatch") {
			test.Errorf("expected voice mismatch log for %v, got %q", arguments, logBuffer.String())
		}
	}
	if liveHits.Load() != 0 {
		test.Errorf("expected live studio to be bypassed for draft/rehearse/silent/shot, got %d hits", liveHits.Load())
	}
}

func TestProxyShotRejectsMissingOrCorruptReportHeaderAndEnforcesStrict(test *testing.T) {
	scriptPath := filepath.Join(test.TempDir(), "script.jaml")

	missingServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.WriteHeader(http.StatusOK)
		response.Write([]byte("not-a-studio"))
	}))
	defer missingServer.Close()

	missingOut := filepath.Join(test.TempDir(), "missing.jpg")
	if err := proxyShot(test.Context(), missingServer.URL, scriptPath, studio.ShotRequest{At: "start"}, missingOut, false); err == nil || !strings.Contains(err.Error(), "X-Moviefilm-Report") {
		test.Errorf("expected missing header error, got %v", err)
	}
	if _, err := os.Stat(missingOut); !os.IsNotExist(err) {
		test.Errorf("expected no output file written on missing report header, stat err=%v", err)
	}

	badBase64Server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("X-Moviefilm-Report", "!!!not-base64!!!")
		response.WriteHeader(http.StatusOK)
		response.Write([]byte("jpeg"))
	}))
	defer badBase64Server.Close()

	badBase64Out := filepath.Join(test.TempDir(), "bad-base64.jpg")
	if err := proxyShot(test.Context(), badBase64Server.URL, scriptPath, studio.ShotRequest{At: "start"}, badBase64Out, false); err == nil {
		test.Errorf("expected base64 decode error")
	}
	if _, err := os.Stat(badBase64Out); !os.IsNotExist(err) {
		test.Errorf("expected no output file written on corrupt base64 header, stat err=%v", err)
	}

	badJsonServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("X-Moviefilm-Report", base64.StdEncoding.EncodeToString([]byte("{not-json")))
		response.WriteHeader(http.StatusOK)
		response.Write([]byte("jpeg"))
	}))
	defer badJsonServer.Close()

	badJsonOut := filepath.Join(test.TempDir(), "bad-json.jpg")
	if err := proxyShot(test.Context(), badJsonServer.URL, scriptPath, studio.ShotRequest{At: "start"}, badJsonOut, false); err == nil {
		test.Errorf("expected JSON unmarshal error")
	}
	if _, err := os.Stat(badJsonOut); !os.IsNotExist(err) {
		test.Errorf("expected no output file written on corrupt JSON header, stat err=%v", err)
	}

	warningReport := stage.AuditReport{
		Stage: script.Size{Width: 1280, Height: 720},
		Diagnostics: []film.Diagnostic{
			{Severity: "warn", Code: "overflow", Layer: "card", Detail: "text clips"},
		},
	}
	encodedWarning, err := json.Marshal(warningReport)
	if err != nil {
		test.Fatal(err)
	}
	warningServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("X-Moviefilm-Report", base64.StdEncoding.EncodeToString(encodedWarning))
		response.WriteHeader(http.StatusOK)
		response.Write([]byte("jpeg-bytes"))
	}))
	defer warningServer.Close()

	oldStdout := os.Stdout
	readPipe, writePipe, err := os.Pipe()
	if err != nil {
		test.Fatal(err)
	}
	os.Stdout = writePipe
	strictOut := filepath.Join(test.TempDir(), "strict.jpg")
	strictErr := proxyShot(test.Context(), warningServer.URL, scriptPath, studio.ShotRequest{Template: "card"}, strictOut, true)
	writePipe.Close()
	os.Stdout = oldStdout
	stdoutBytes, _ := io.ReadAll(readPipe)
	readPipe.Close()

	if strictErr == nil || !strings.Contains(strictErr.Error(), "overflow") {
		test.Errorf("expected strict warning error, got %v", strictErr)
	}
	var parsed _ShotOutput
	if err := json.Unmarshal(stdoutBytes, &parsed); err != nil {
		test.Fatalf("expected valid shot JSON output, got %v (%s)", err, stdoutBytes)
	}
	if parsed.At != "" || parsed.Range != "" {
		test.Errorf("template shot leaked at=%q range=%q", parsed.At, parsed.Range)
	}

	nonStrictOut := filepath.Join(test.TempDir(), "non-strict.jpg")
	oldStdout = os.Stdout
	readPipe, writePipe, err = os.Pipe()
	if err != nil {
		test.Fatal(err)
	}
	os.Stdout = writePipe
	nonStrictErr := proxyShot(test.Context(), warningServer.URL, scriptPath, studio.ShotRequest{Template: "card"}, nonStrictOut, false)
	writePipe.Close()
	os.Stdout = oldStdout
	io.ReadAll(readPipe)
	readPipe.Close()
	if nonStrictErr != nil {
		test.Errorf("expected non-strict warning shot to succeed, got %v", nonStrictErr)
	}
}

func TestProxyFilmValidatesResponseAndResolvesRelativeOutputPath(test *testing.T) {
	nonJsonServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.WriteHeader(http.StatusOK)
		io.WriteString(response, "<html>not a studio</html>")
	}))
	defer nonJsonServer.Close()

	if err := proxyFilm(test.Context(), nonJsonServer.URL, studio.FilmRequest{}); err == nil {
		test.Errorf("expected error for non-JSON 200 /film response")
	}

	emptyPathServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(http.StatusOK)
		io.WriteString(response, `{"path":""}`)
	}))
	defer emptyPathServer.Close()

	if err := proxyFilm(test.Context(), emptyPathServer.URL, studio.FilmRequest{}); err == nil {
		test.Errorf("expected error for empty path in /film response")
	}

	var received studio.FilmRequest
	recordingServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			response.Header().Set("Content-Type", "application/json")
			io.WriteString(response, `{"ok":true,"status":"paused","voices":"cached"}`)
			return
		}
		body, _ := io.ReadAll(request.Body)
		_ = json.Unmarshal(body, &received)
		encoded, _ := json.Marshal(studio.Filmed{Path: received.Output})
		response.Header().Set("Content-Type", "application/json")
		response.Write(encoded)
	}))
	defer recordingServer.Close()

	relativeOutput := filepath.Join("relative-dir", "clip.mp4")
	expectedAbsolute, err := filepath.Abs(relativeOutput)
	if err != nil {
		test.Fatal(err)
	}
	scriptPath := filepath.Join(test.TempDir(), "script.jaml")
	if err := run([]string{"film", "--draft", "--studio", recordingServer.URL, "-o", relativeOutput, scriptPath}); err != nil {
		test.Fatalf("proxied film failed: %v", err)
	}
	if !filepath.IsAbs(received.Output) || received.Output != expectedAbsolute {
		test.Errorf("proxied /film received output %q, want absolute %q", received.Output, expectedAbsolute)
	}
}

func TestStandaloneShotAndFilmRejectHerePointAndRangeImmediately(test *testing.T) {
	scriptPath := filepath.Join(test.TempDir(), "missing.jaml")
	cases := [][]string{
		{"shot", "--standalone", "--at", "here", scriptPath},
		{"shot", "--standalone", "--at", "here+250ms", scriptPath},
		{"shot", "--standalone", "--only", "here..demo_end", scriptPath},
		{"film", "--standalone", "--only", "here..demo_end", scriptPath},
	}
	for _, arguments := range cases {
		err := run(arguments)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "studio") {
			test.Errorf("run(%v) = %v, want error mentioning studio", arguments, err)
		}
	}
}

func TestFilmAndShotValidateFlagsAndMutuallyExclusiveShotModes(test *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		hits.Add(1)
		http.Error(response, "unexpected request", http.StatusInternalServerError)
	}))
	defer server.Close()

	scriptPath := filepath.Join(test.TempDir(), "missing.jaml")
	cases := []struct {
		arguments []string
		wantText  string
	}{
		{[]string{"film", "--fps", "0", "--studio", server.URL, scriptPath}, "fps"},
		{[]string{"film", "--fps", "-1", "--studio", server.URL, scriptPath}, "fps"},
		{[]string{"film", "--density", "0", "--studio", server.URL, scriptPath}, "density"},
		{[]string{"film", "--density", "-1", "--studio", server.URL, scriptPath}, "density"},
		{[]string{"shot", "--only", "intro", "--every", "0s", "--studio", server.URL, scriptPath}, "every"},
		{[]string{"shot", "--only", "intro", "--every", "50ms", "--studio", server.URL, scriptPath}, "every"},
		{[]string{"shot", "--template", "slide", "--at", "intro_detail", "--studio", server.URL, scriptPath}, "template"},
		{[]string{"shot", "--template", "slide", "--only", "intro", "--studio", server.URL, scriptPath}, "template"},
		{[]string{"shot", "--at", "intro_detail", "--only", "intro", "--studio", server.URL, scriptPath}, "only"},
	}
	for _, testCase := range cases {
		err := run(testCase.arguments)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), testCase.wantText) {
			test.Errorf("run(%v) = %v, want error mentioning %q", testCase.arguments, err, testCase.wantText)
		}
	}
	if hits.Load() != 0 {
		test.Errorf("expected zero requests to studio on invalid flags, got %d", hits.Load())
	}
}

func TestExplicitStudioRejectsCustomBudgetFlags(test *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		hits.Add(1)
		if request.URL.Path == "/health" {
			response.Header().Set("Content-Type", "application/json")
			io.WriteString(response, `{"ok":true,"status":"paused","voices":"cached"}`)
			return
		}
		http.Error(response, "unexpected request", http.StatusInternalServerError)
	}))
	defer server.Close()

	scriptPath := filepath.Join(test.TempDir(), "script.jaml")
	cases := [][]string{
		{"film", "--draft", "--max-characters", "100", "--studio", server.URL, scriptPath},
		{"film", "--draft", "--max-sound", "5s", "--studio", server.URL, scriptPath},
		{"shot", "--max-characters", "100", "--studio", server.URL, scriptPath},
		{"shot", "--max-sound", "5s", "--studio", server.URL, scriptPath},
	}
	for _, arguments := range cases {
		err := run(arguments)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "budget") || !strings.Contains(err.Error(), "--studio") {
			test.Errorf("run(%v) = %v, want custom budget --studio error", arguments, err)
		}
	}
	if hits.Load() != 0 {
		test.Errorf("expected zero requests to studio when custom budget flags are rejected, got %d", hits.Load())
	}
}

func TestExplicitStudioFailsClosedOnUnhealthyOrMissingVoicesHealthAndAcceptsMatchingVoices(test *testing.T) {
	scriptPath := filepath.Join(test.TempDir(), "script.jaml")

	errorHealthHits := atomic.Int32{}
	errorHealthServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			http.Error(response, "broken", http.StatusInternalServerError)
			return
		}
		errorHealthHits.Add(1)
		http.Error(response, "should not be called", http.StatusInternalServerError)
	}))
	defer errorHealthServer.Close()

	if err := run([]string{"film", "--draft", "--studio", errorHealthServer.URL, scriptPath}); err == nil || !strings.Contains(err.Error(), "500") {
		test.Errorf("500 /health error = %v, want HTTP 500 error", err)
	}
	if errorHealthHits.Load() != 0 {
		test.Errorf("expected zero /film calls on 500 /health, got %d", errorHealthHits.Load())
	}

	missingVoicesHits := atomic.Int32{}
	missingVoicesServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			response.Header().Set("Content-Type", "application/json")
			io.WriteString(response, `{"ok":true,"status":"paused"}`)
			return
		}
		missingVoicesHits.Add(1)
		http.Error(response, "should not be called", http.StatusInternalServerError)
	}))
	defer missingVoicesServer.Close()

	if err := run([]string{"film", "--draft", "--studio", missingVoicesServer.URL, scriptPath}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "voices") {
		test.Errorf("missing voices /health error = %v, want missing voices error", err)
	}
	if missingVoicesHits.Load() != 0 {
		test.Errorf("expected zero /film calls on missing voices /health, got %d", missingVoicesHits.Load())
	}

	mismatchHits := atomic.Int32{}
	mismatchServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			response.Header().Set("Content-Type", "application/json")
			io.WriteString(response, `{"ok":true,"status":"paused","voices":"live"}`)
			return
		}
		mismatchHits.Add(1)
		http.Error(response, "should not be called", http.StatusInternalServerError)
	}))
	defer mismatchServer.Close()

	if err := run([]string{"film", "--draft", "--studio", mismatchServer.URL, scriptPath}); err == nil || !strings.Contains(err.Error(), "live") || !strings.Contains(err.Error(), "cached") {
		test.Errorf("mismatched voices /health error = %v, want voice mismatch error", err)
	}
	if mismatchHits.Load() != 0 {
		test.Errorf("expected zero /film calls on mismatched voices /health, got %d", mismatchHits.Load())
	}

	matchingHits := atomic.Int32{}
	matchingServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			response.Header().Set("Content-Type", "application/json")
			io.WriteString(response, `{"ok":true,"status":"paused","voices":"cached"}`)
			return
		}
		matchingHits.Add(1)
		encoded, _ := json.Marshal(studio.Filmed{Path: "/tmp/out.mp4"})
		response.Header().Set("Content-Type", "application/json")
		response.Write(encoded)
	}))
	defer matchingServer.Close()

	resolved, err := resolveStudioUrl(test.Context(), scriptPath, matchingServer.URL+"/", false, "cached", false)
	if err != nil || resolved != matchingServer.URL {
		test.Fatalf("resolveStudioUrl matching = %q, %v; want %q, nil", resolved, err, matchingServer.URL)
	}
	if err := run([]string{"film", "--draft", "--studio", matchingServer.URL, scriptPath}); err != nil {
		test.Fatalf("matching voices /film failed: %v", err)
	}
	if matchingHits.Load() != 1 {
		test.Errorf("expected 1 /film call on matching voices studio, got %d", matchingHits.Load())
	}
}
