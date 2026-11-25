package main

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestAScriptBecomesAFilmWithPictureSoundAndCaptions(test *testing.T) {
	example := filepath.Join("..", "..", "examples", "hello")
	out := filepath.Join(test.TempDir(), "film.mp4")
	captions := strings.TrimSuffix(out, ".mp4") + ".vtt"

	err := run([]string{"film", "--rehearse", "--standalone", "-o", out, filepath.Join(example, "script.jaml")})

	if err != nil {
		test.Fatal(err)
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
