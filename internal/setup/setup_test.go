package setup

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
)

const scriptTail = `
voices:
  mascot: {provider: silent, model: none, id: none, default: true}

templates:
  slide:
    jsx: slide.tsx

moviefilm:
  size: {width: 640, height: 360}
  fps: 30
  scenes:
    - id: one
      layers:
        - name: slide
          template: slide
      steps:
        - say: "One."
`

type _Started struct {
	directory string
	ctx       context.Context
	stop      func()
	took      time.Duration
	err       error
}

func start(test *testing.T, setup string) _Started {
	test.Helper()
	directory := test.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "slide.tsx"), []byte("export function Slide() { return null }\n"), 0o644); err != nil {
		test.Fatal(err)
	}
	path := filepath.Join(directory, "script.jaml")
	if err := os.WriteFile(path, []byte("setup:\n"+setup+scriptTail), 0o644); err != nil {
		test.Fatal(err)
	}
	loaded, err := script.Load(test.Context(), path)
	if err != nil {
		test.Fatal(err)
	}
	started := _Started{directory: directory}
	began := time.Now()
	started.ctx, started.stop, started.err = Start(ioc.WithProvided(test.Context(), loaded))
	started.took = time.Since(began)
	test.Cleanup(started.stop)
	return started
}

func (started _Started) read(test *testing.T, name string) string {
	test.Helper()
	written, err := os.ReadFile(filepath.Join(started.directory, name))
	if err != nil {
		test.Fatal(err)
	}
	return string(written)
}

func TestCommandsRunInOrderEachToItsEndInTheScriptsDirectory(test *testing.T) {
	started := start(test, `
  - cmd: "sleep 0.2; echo one >> log"
  - cmd: "echo two >> log"
`)

	if started.err != nil {
		test.Fatal(started.err)
	}
	if log := started.read(test, "log"); log != "one\ntwo\n" {
		test.Errorf("the log is %q", log)
	}
}

func TestACommandThatFailsStopsTheSetupAndShowsWhatItSaid(test *testing.T) {
	started := start(test, `
  - cmd: "echo it is broken >&2; exit 3"
  - cmd: "echo two >> log"
`)

	if started.err == nil || !strings.Contains(started.err.Error(), "setup[0]") || !strings.Contains(started.err.Error(), "it is broken") {
		test.Errorf("expected setup[0] with its output, got %v", started.err)
	}
	if _, err := os.Stat(filepath.Join(started.directory, "log")); err == nil {
		test.Errorf("the second command ran")
	}
}

func TestAServedCommandIsAwaitedUntilItsReadyTextAppears(test *testing.T) {
	started := start(test, `
  - cmd: "sleep 0.3; echo listening on 1; sleep 30"
    serve: true
    ready: "listening on"
  - cmd: "echo after >> log"
`)

	if started.err != nil {
		test.Fatal(started.err)
	}
	if started.took < 300*time.Millisecond || started.took > 5*time.Second {
		test.Errorf("the setup took %s", started.took)
	}
	if log := started.read(test, "log"); log != "after\n" {
		test.Errorf("the log is %q", log)
	}
}

func TestAReadyFunctionSeesBothStreamsAsTheyBuildUp(test *testing.T) {
	started := start(test, `
  - cmd: "echo to out; sleep 0.2; echo to err >&2; sleep 30"
    serve: true
    ready: ${ (stdout, stderr) => stdout.includes("to out") && stderr.includes("to err") }
`)

	if started.err != nil {
		test.Fatal(started.err)
	}
	if started.took < 200*time.Millisecond || started.took > 5*time.Second {
		test.Errorf("the setup took %s", started.took)
	}
}

func TestAServedCommandThatEndsBeforeItIsReadyFailsTheSetup(test *testing.T) {
	started := start(test, `
  - cmd: "echo could not bind; exit 1"
    serve: true
    ready: "listening on"
`)

	if started.err == nil || !strings.Contains(started.err.Error(), "could not bind") {
		test.Errorf("expected its output in the error, got %v", started.err)
	}
}

func TestStoppingEndsAServedCommandAndItsChildren(test *testing.T) {
	started := start(test, `
  - cmd: "sleep 30 & echo $! > child; echo up; wait"
    serve: true
    ready: "up"
`)
	if started.err != nil {
		test.Fatal(started.err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(started.read(test, "child")))
	if err != nil {
		test.Fatal(err)
	}

	started.stop()

	if err := syscall.Kill(child, 0); err == nil {
		test.Errorf("the child %d is still running", child)
	}
}

func TestAServedCommandThatEndsLaterInterruptsTheFilm(test *testing.T) {
	started := start(test, `
  - cmd: "echo up; sleep 0.3; echo then it died; exit 1"
    serve: true
    ready: "up"
`)
	if started.err != nil {
		test.Fatal(started.err)
	}

	select {
	case <-started.ctx.Done():
	case <-time.After(5 * time.Second):
		test.Fatal("the film was not interrupted")
	}
	if cause := context.Cause(started.ctx); cause == nil || !strings.Contains(cause.Error(), "setup[0]") || !strings.Contains(cause.Error(), "then it died") {
		test.Errorf("the cause is %v", cause)
	}
}

func TestEnvReachesItsCommandAndTheLaterOnes(test *testing.T) {
	started := start(test, `
  - cmd: "echo $FIRST-$SECOND >> log"
    env: {FIRST: "1"}
  - cmd: "echo $FIRST-$SECOND >> log"
    env: {SECOND: "2"}
`)

	if started.err != nil {
		test.Fatal(started.err)
	}
	if log := started.read(test, "log"); log != "1-\n1-2\n" {
		test.Errorf("the log is %q", log)
	}
}
