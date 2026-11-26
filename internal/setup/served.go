package setup

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
)

const (
	endingGrace    = 5 * time.Second
	waitDelay      = time.Second
	groupPollStep  = 20 * time.Millisecond
	sigkillWait    = 2 * time.Second
	maxOutputBytes = 256 << 10
)

type _Served struct {
	place            string
	process          *exec.Cmd
	output           *_Output
	ended            chan struct{}
	groupAliveAtExit bool
}

func serve(process *exec.Cmd, place string) (*_Served, error) {
	served := &_Served{place: place, process: process, output: newOutput(), ended: make(chan struct{})}
	process.Stdout = _Stream{output: served.output, written: &served.output.stdout}
	process.Stderr = _Stream{output: served.output, written: &served.output.stderr}
	if process.WaitDelay == 0 {
		process.WaitDelay = waitDelay
	}
	if err := process.Start(); err != nil {
		return nil, fault.Wrap(err, place)
	}
	go func() {
		process.Wait()
		served.groupAliveAtExit = processGroupAlive(process.Process.Pid)
		close(served.ended)
	}()
	return served, nil
}

func (served *_Served) awaitReady(ctx context.Context, command script.Command) error {
	if command.Ready == nil {
		return nil
	}
	loaded := ioc.GetProvided[script.Script](ctx)
	for {
		stdout, stderr := served.output.readStreams()
		isReady, err := loaded.IsReady(ctx, command.Ready, stdout, stderr)
		if err != nil {
			return fault.Wrap(err, served.place+".ready")
		}
		if isReady {
			return nil
		}
		select {
		case <-served.output.grew:
		case <-served.ended:
			return fault.Errorf("%s: the served command ended before it was ready:\n%s", served.place, served.output.read())
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

func (served *_Served) end() {
	terminateProcessGroupWithSurvivors(served.process.Process.Pid, served.ended, endingGrace, &served.groupAliveAtExit)
}

func processGroupAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(-pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitForProcessGroupExit(pid int, deadline <-chan time.Time) bool {
	if !processGroupAlive(pid) {
		return true
	}
	ticker := time.NewTicker(groupPollStep)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if !processGroupAlive(pid) {
				return true
			}
		case <-deadline:
			return !processGroupAlive(pid)
		}
	}
}

func terminateProcessGroup(pid int, ended <-chan struct{}, graceDuration time.Duration) {
	terminateProcessGroupWithSurvivors(pid, ended, graceDuration, nil)
}

func terminateProcessGroupWithSurvivors(pid int, ended <-chan struct{}, graceDuration time.Duration, groupAliveAtExit *bool) {
	alreadyEnded := false
	select {
	case <-ended:
		if groupAliveAtExit == nil || !*groupAliveAtExit || !processGroupAlive(pid) {
			return
		}
		alreadyEnded = true
	default:
	}
	syscall.Kill(-pid, syscall.SIGTERM)
	grace := time.NewTimer(graceDuration)
	defer grace.Stop()
	graceExpired := false
	if !alreadyEnded {
		select {
		case <-ended:
		case <-grace.C:
			graceExpired = true
		}
	}
	if !graceExpired && waitForProcessGroupExit(pid, grace.C) {
		return
	}
	if graceExpired {
		select {
		case <-ended:
			if !processGroupAlive(pid) {
				return
			}
		default:
		}
	}
	syscall.Kill(-pid, syscall.SIGKILL)
	<-ended
	killWait := time.NewTimer(sigkillWait)
	defer killWait.Stop()
	waitForProcessGroupExit(pid, killWait.C)
}

type _TailBuffer struct {
	data  []byte
	limit int
}

func (buffer *_TailBuffer) write(chunk []byte) {
	if buffer.limit <= 0 {
		return
	}
	if len(chunk) >= buffer.limit {
		buffer.data = append(buffer.data[:0], chunk[len(chunk)-buffer.limit:]...)
		return
	}
	overflow := len(buffer.data) + len(chunk) - buffer.limit
	if overflow > 0 {
		copy(buffer.data, buffer.data[overflow:])
		buffer.data = buffer.data[:len(buffer.data)-overflow]
	}
	buffer.data = append(buffer.data, chunk...)
}

func (buffer *_TailBuffer) text() string {
	return string(buffer.data)
}

type _Output struct {
	lock   sync.Mutex
	stdout _TailBuffer
	stderr _TailBuffer
	grew   chan struct{}
}

func newOutput() *_Output {
	return &_Output{
		stdout: _TailBuffer{limit: maxOutputBytes},
		stderr: _TailBuffer{limit: maxOutputBytes},
		grew:   make(chan struct{}, 1),
	}
}

func (output *_Output) readStreams() (string, string) {
	output.lock.Lock()
	defer output.lock.Unlock()
	return output.stdout.text(), output.stderr.text()
}

func (output *_Output) read() string {
	output.lock.Lock()
	defer output.lock.Unlock()
	return output.stdout.text() + output.stderr.text()
}

type _Stream struct {
	output  *_Output
	written *_TailBuffer
}

func (stream _Stream) Write(chunk []byte) (int, error) {
	stream.output.lock.Lock()
	stream.written.write(chunk)
	stream.output.lock.Unlock()
	select {
	case stream.output.grew <- struct{}{}:
	default:
	}
	return len(chunk), nil
}
