package setup

import (
	"context"
	"errors"
	"os"
	"os/exec"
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

func TestStartStopsBeforeLaunchingCommandsWhenContextIsAlreadyCancelled(test *testing.T) {
	directory := test.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "slide.tsx"), []byte("export function Slide() { return null }\n"), 0o644); err != nil {
		test.Fatal(err)
	}
	path := filepath.Join(directory, "script.jaml")
	if err := os.WriteFile(path, []byte("setup:\n  - cmd: \"echo ran > marker\"\n"+scriptTail), 0o644); err != nil {
		test.Fatal(err)
	}
	loaded, err := script.Load(test.Context(), path)
	if err != nil {
		test.Fatal(err)
	}
	cancelled, cancel := context.WithCancelCause(test.Context())
	expectedCause := os.ErrDeadlineExceeded
	cancel(expectedCause)

	_, stop, err := Start(ioc.WithProvided(cancelled, loaded))
	test.Cleanup(stop)
	if err != expectedCause {
		test.Fatalf("Start error = %v, want %v", err, expectedCause)
	}
	if _, statErr := os.Stat(filepath.Join(directory, "marker")); statErr == nil {
		test.Fatalf("command ran despite cancelled context")
	}
}

func TestNonServedCommandKillsItsProcessGroupOnContextCancel(test *testing.T) {
	directory := test.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "slide.tsx"), []byte("export function Slide() { return null }\n"), 0o644); err != nil {
		test.Fatal(err)
	}
	path := filepath.Join(directory, "script.jaml")
	setupYaml := "setup:\n  - cmd: \"sleep 30 & echo $! > child; echo ready > started; wait\"\n"
	if err := os.WriteFile(path, []byte(setupYaml+scriptTail), 0o644); err != nil {
		test.Fatal(err)
	}
	loaded, err := script.Load(test.Context(), path)
	if err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(test.Context())
	defer cancel(nil)

	done := make(chan error, 1)
	go func() {
		_, stop, startErr := Start(ioc.WithProvided(ctx, loaded))
		defer stop()
		done <- startErr
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(filepath.Join(directory, "started")); statErr == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, statErr := os.Stat(filepath.Join(directory, "started")); statErr != nil {
		test.Fatalf("command never started")
	}
	childText, err := os.ReadFile(filepath.Join(directory, "child"))
	if err != nil {
		test.Fatal(err)
	}
	childPid, err := strconv.Atoi(strings.TrimSpace(string(childText)))
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() {
		_ = syscall.Kill(childPid, syscall.SIGKILL)
	})

	cancel(os.ErrClosed)
	select {
	case startErr := <-done:
		if startErr != os.ErrClosed {
			test.Fatalf("Start error = %v, want %v", startErr, os.ErrClosed)
		}
	case <-time.After(3 * time.Second):
		test.Fatalf("Start did not return after context cancellation")
	}

	if killErr := syscall.Kill(childPid, 0); killErr == nil {
		test.Fatalf("child process %d is still running after cancellation", childPid)
	}
}

func TestServedCommandWithDetachedDescendantHoldingStdoutDoesNotHangEnd(test *testing.T) {
	started := start(test, `
  - cmd: "sleep 30 & echo $! > child; echo up; exit 0"
    serve: true
    ready: "up"
`)
	if started.err != nil {
		test.Fatal(started.err)
	}
	childText := strings.TrimSpace(started.read(test, "child"))
	childPid, err := strconv.Atoi(childText)
	if err != nil {
		test.Fatal(err)
	}

	select {
	case <-started.ctx.Done():
	case <-time.After(4 * time.Second):
		test.Fatalf("served command with descendant holding stdout did not finish within WaitDelay")
	}

	started.stop()

	if killErr := syscall.Kill(childPid, 0); !errors.Is(killErr, syscall.ESRCH) {
		_ = syscall.Kill(childPid, syscall.SIGKILL)
		test.Fatalf("detached descendant %d kill(0) = %v, want ESRCH", childPid, killErr)
	}
}

func TestInterruptWhenEndedDoesNotHoldGroupLockDuringCallback(test *testing.T) {
	ended := make(chan struct{})
	close(ended)
	served := &_Served{place: "setup[0]", output: newOutput(), ended: ended}
	servedGroup := &_ServedGroup{served: []*_Served{served}}

	done := make(chan error, 1)
	go servedGroup.interruptWhenEnded(served, func(cause error) {
		servedGroup.lock.Lock()
		servedGroup.isStopping = true
		servedGroup.lock.Unlock()
		done <- cause
	})

	select {
	case cause := <-done:
		if cause == nil || !strings.Contains(cause.Error(), "setup[0]") {
			test.Fatalf("cause = %v, want setup[0] error", cause)
		}
	case <-time.After(3 * time.Second):
		test.Fatalf("deadlock: interrupt callback blocked waiting for servedGroup.lock")
	}
}

func TestOutputCapsStdoutAndStderrToTailLimit(test *testing.T) {
	output := newOutput()
	stdoutStream := _Stream{output: output, written: &output.stdout}
	stderrStream := _Stream{output: output, written: &output.stderr}

	chunk := []byte(strings.Repeat("a", 64<<10))
	for range 5 {
		if _, err := stdoutStream.Write(chunk); err != nil {
			test.Fatal(err)
		}
	}
	if _, err := stdoutStream.Write([]byte("STDOUT-TAIL")); err != nil {
		test.Fatal(err)
	}
	if _, err := stderrStream.Write([]byte(strings.Repeat("b", maxOutputBytes+128) + "STDERR-TAIL")); err != nil {
		test.Fatal(err)
	}

	stdout, stderr := output.readStreams()
	if len(stdout) != maxOutputBytes {
		test.Fatalf("stdout length = %d, want %d", len(stdout), maxOutputBytes)
	}
	if !strings.HasSuffix(stdout, "STDOUT-TAIL") {
		test.Fatalf("stdout lost tail marker")
	}
	if len(stderr) != maxOutputBytes {
		test.Fatalf("stderr length = %d, want %d", len(stderr), maxOutputBytes)
	}
	if !strings.HasSuffix(stderr, "STDERR-TAIL") {
		test.Fatalf("stderr lost tail marker")
	}
}

func TestTerminateProcessGroupSkipsSignalingWhenAlreadyEnded(test *testing.T) {
	ended := make(chan struct{})
	close(ended)
	terminateProcessGroup(os.Getpid(), ended, 50*time.Millisecond)
}

func TestTerminateProcessGroupEscalatesToSigkillWhenSigtermIsIgnored(test *testing.T) {
	shell := _Shell{directory: test.TempDir(), environment: os.Environ()}
	process := shell.command("trap '' TERM; echo ready; sleep 30")
	served, err := serve(process, "setup[0]")
	if err != nil {
		test.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		stdout, _ := served.output.readStreams()
		if strings.Contains(stdout, "ready") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	terminateProcessGroup(served.process.Process.Pid, served.ended, 100*time.Millisecond)
	select {
	case <-served.ended:
	default:
		test.Fatalf("process was not reaped after SIGKILL escalation")
	}
}

func TestStartReturnsCauseWhenServedCommandDiesDuringSubsequentStep(test *testing.T) {
	started := start(test, `
  - cmd: "echo up; sleep 0.1; echo died early; exit 1"
    serve: true
    ready: "up"
  - cmd: "sleep 30"
`)
	if started.err == nil || !strings.Contains(started.err.Error(), "died early") {
		test.Fatalf("Start error = %v, want served command failure", started.err)
	}
	if started.took > 3*time.Second {
		test.Fatalf("Start took %s, expected fast cancellation when served command died", started.took)
	}
}

func TestStoppingTerminatesServedDescendantThatIgnoresSigterm(test *testing.T) {
	started := start(test, `
  - cmd: "(trap '' TERM; echo trapped > trapped; sleep 30) & echo $! > child; until [ -f trapped ]; do sleep 0.01; done; echo up; wait"
    serve: true
    ready: "up"
`)
	if started.err != nil {
		test.Fatal(started.err)
	}
	childPid, err := strconv.Atoi(strings.TrimSpace(started.read(test, "child")))
	if err != nil {
		test.Fatal(err)
	}

	started.stop()

	if killErr := syscall.Kill(childPid, 0); !errors.Is(killErr, syscall.ESRCH) {
		_ = syscall.Kill(childPid, syscall.SIGKILL)
		test.Fatalf("trapped descendant %d kill(0) = %v, want ESRCH", childPid, killErr)
	}
}

func TestNonServedCommandTerminatesDescendantThatIgnoresSigtermOnCancel(test *testing.T) {
	directory := test.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "slide.tsx"), []byte("export function Slide() { return null }\n"), 0o644); err != nil {
		test.Fatal(err)
	}
	path := filepath.Join(directory, "script.jaml")
	setupYaml := "setup:\n  - cmd: \"(trap '' TERM; echo trapped > trapped; sleep 30) & echo $! > child; until [ -f trapped ]; do sleep 0.01; done; echo started > started; wait\"\n"
	if err := os.WriteFile(path, []byte(setupYaml+scriptTail), 0o644); err != nil {
		test.Fatal(err)
	}
	loaded, err := script.Load(test.Context(), path)
	if err != nil {
		test.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(test.Context())
	defer cancel(nil)

	done := make(chan error, 1)
	go func() {
		_, stop, startErr := Start(ioc.WithProvided(ctx, loaded))
		defer stop()
		done <- startErr
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(filepath.Join(directory, "started")); statErr == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, statErr := os.Stat(filepath.Join(directory, "started")); statErr != nil {
		test.Fatalf("command never started")
	}
	childText, err := os.ReadFile(filepath.Join(directory, "child"))
	if err != nil {
		test.Fatal(err)
	}
	childPid, err := strconv.Atoi(strings.TrimSpace(string(childText)))
	if err != nil {
		test.Fatal(err)
	}

	cancel(os.ErrClosed)
	select {
	case startErr := <-done:
		if startErr != os.ErrClosed {
			test.Fatalf("Start error = %v, want %v", startErr, os.ErrClosed)
		}
	case <-time.After(endingGrace + 5*time.Second):
		_ = syscall.Kill(childPid, syscall.SIGKILL)
		test.Fatalf("Start did not return after context cancellation")
	}

	if killErr := syscall.Kill(childPid, 0); !errors.Is(killErr, syscall.ESRCH) {
		_ = syscall.Kill(childPid, syscall.SIGKILL)
		test.Fatalf("trapped descendant %d kill(0) = %v, want ESRCH", childPid, killErr)
	}
}

func TestFailedNonServedCommandTerminatesSurvivingDescendants(test *testing.T) {
	test.Run("trapped sigterm descendant on non-zero exit", func(test *testing.T) {
		started := start(test, `
  - cmd: "(trap '' TERM; echo trapped > trapped; sleep 30) >/dev/null 2>&1 & echo $! > child; until [ -f trapped ]; do sleep 0.01; done; exit 1"
`)
		if started.err == nil {
			test.Fatalf("Start error = nil, want non-zero exit error")
		}
		childPid, err := strconv.Atoi(strings.TrimSpace(started.read(test, "child")))
		if err != nil {
			test.Fatal(err)
		}
		if killErr := syscall.Kill(childPid, 0); !errors.Is(killErr, syscall.ESRCH) {
			_ = syscall.Kill(childPid, syscall.SIGKILL)
			test.Fatalf("trapped descendant %d kill(0) = %v, want ESRCH", childPid, killErr)
		}
	})

	test.Run("detached descendant holding stdout on wait delay", func(test *testing.T) {
		started := start(test, `
  - cmd: "sleep 30 & echo $! > child; exit 0"
`)
		if started.err == nil {
			test.Fatalf("Start error = nil, want ErrWaitDelay")
		}
		if !errors.Is(started.err, exec.ErrWaitDelay) {
			test.Fatalf("Start error = %v, want ErrWaitDelay", started.err)
		}
		childPid, err := strconv.Atoi(strings.TrimSpace(started.read(test, "child")))
		if err != nil {
			test.Fatal(err)
		}
		if killErr := syscall.Kill(childPid, 0); !errors.Is(killErr, syscall.ESRCH) {
			_ = syscall.Kill(childPid, syscall.SIGKILL)
			test.Fatalf("detached descendant %d kill(0) = %v, want ESRCH", childPid, killErr)
		}
	})
}
