package main

import (
	"bufio"
	"context"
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
	film := filepath.Join(example, "out", "film.mp4")
	captions := filepath.Join(example, "out", "film.vtt")
	os.Remove(film)
	os.Remove(captions)

	err := run([]string{"film", "--rehearse", filepath.Join(example, "script.jaml")})

	if err != nil {
		test.Fatal(err)
	}
	probed, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration:stream=codec_type,width,height", "-of", "default=nw=1", film).CombinedOutput()
	if err != nil {
		test.Fatalf("%v\n%s", err, probed)
	}
	for _, expected := range []string{"codec_type=video", "codec_type=audio", "width=1280", "height=720"} {
		if !strings.Contains(string(probed), expected) {
			test.Errorf("expected %s in\n%s", expected, probed)
		}
	}
	length, _ := strconv.ParseFloat(regexp.MustCompile(`duration=([0-9.]+)`).FindStringSubmatch(string(probed))[1], 64)
	if length < 20 || length > 40 {
		test.Errorf("the film lasts %.1f seconds", length)
	}
	written, err := os.ReadFile(captions)
	if err != nil {
		test.Fatal(err)
	}
	if !strings.HasPrefix(string(written), "WEBVTT\n") || !strings.Contains(string(written), "This film was made from a script.") || strings.Count(string(written), "That is all for now.") != 1 {
		test.Errorf("the captions are\n%s", written)
	}
	if strings.Contains(string(written), "<chime") || !strings.Contains(string(written), "\nAn inlay can point at what just happened.\n") {
		test.Errorf("a sound mark reached the captions:\n%s", written)
	}
}

func TestCheckingAScriptFilmsNothing(test *testing.T) {
	example := filepath.Join("..", "..", "examples", "hello")
	film := filepath.Join(example, "out", "film.mp4")
	os.Remove(film)

	err := run([]string{"check", filepath.Join(example, "script.jaml")})

	if err != nil {
		test.Fatal(err)
	}
	if _, err := os.Stat(film); err == nil {
		test.Errorf("checking made a film")
	}
}

func TestAnUnknownCommandIsRefused(test *testing.T) {
	if err := run([]string{"dance"}); err == nil || !strings.Contains(err.Error(), "film") {
		test.Errorf("expected the usage, got %v", err)
	}
}

func TestControlAnswersWhereTheFilmStandsAndShowsIt(test *testing.T) {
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
		served <- controlFilm(ctx, []string{"--port", strconv.Itoa(port), filepath.Join("..", "..", "examples", "hello", "script.jaml")})
	}()
	lines := bufio.NewScanner(announced)
	address := ""
	for address == "" && lines.Scan() {
		if _, found, isAnnounced := strings.Cut(lines.Text(), "control at "); isAnnounced {
			address = found
		}
	}
	go io.Copy(io.Discard, announced)

	answered, err := http.Get(address + "/shot?at=2.0&after=300ms")
	if err != nil {
		test.Fatal(err)
	}
	shot, _ := io.ReadAll(answered.Body)
	answered.Body.Close()
	if answered.Header.Get("Content-Type") != "image/jpeg" || len(shot) < 2000 {
		test.Errorf("the shot is %s of %d bytes: %s", answered.Header.Get("Content-Type"), len(shot), shot)
	}
	answered, err = http.Get(address + "/state")
	if err != nil {
		test.Fatal(err)
	}
	state, _ := io.ReadAll(answered.Body)
	answered.Body.Close()
	if !strings.Contains(string(state), `"status":"paused"`) || !strings.Contains(string(state), `"position":{"screen":2,"beat":0}`) || !strings.Contains(string(state), "That is all for now.") {
		test.Errorf("the state is %s", state)
	}

	cancel()
	if err := <-served; err != nil {
		test.Errorf("control ended with %v", err)
	}
}

func TestATakeFilmsTheExampleScreenByScreenAndAssemblesIt(test *testing.T) {
	example := filepath.Join("..", "..", "examples", "hello")
	film := filepath.Join(example, "out", "film.mp4")
	os.Remove(film)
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
		served <- takeFilm(ctx, []string{"--rehearse", "--port", strconv.Itoa(port), filepath.Join(example, "script.jaml")})
	}()
	lines := bufio.NewScanner(announced)
	address := ""
	for address == "" && lines.Scan() {
		if _, found, isAnnounced := strings.Cut(lines.Text(), "take at "); isAnnounced {
			address = found
		}
	}
	go io.Copy(io.Discard, announced)
	ask := func(path string) string {
		answered, err := http.Get(address + path)
		if err != nil {
			test.Fatal(err)
		}
		defer answered.Body.Close()
		answer, _ := io.ReadAll(answered.Body)
		if answered.StatusCode != http.StatusOK {
			test.Fatalf("%s answered %d: %s", path, answered.StatusCode, answer)
		}
		return string(answer)
	}

	for _, screen := range []string{"0", "1", "2"} {
		if filmed := ask("/film?screen=" + screen); !strings.Contains(filmed, `"screen":`+screen) {
			test.Errorf("filming screen %s answered %s", screen, filmed)
		}
	}
	if assembled := ask("/assemble"); !strings.Contains(assembled, `"screens":[0,1,2]`) {
		test.Errorf("assembling answered %s", assembled)
	}

	probed, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", film).CombinedOutput()
	if err != nil {
		test.Fatalf("%v\n%s", err, probed)
	}
	if length, _ := strconv.ParseFloat(strings.TrimSpace(string(probed)), 64); length < 20 || length > 40 {
		test.Errorf("the film lasts %.1f seconds", length)
	}
	cancel()
	if err := <-served; err != nil {
		test.Errorf("the take ended with %v", err)
	}
}
