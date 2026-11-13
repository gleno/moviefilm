package setup

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
)

const endingGrace = 5 * time.Second

type _Served struct {
	place   string
	process *exec.Cmd
	output  *_Output
	ended   chan struct{}
}

func serve(process *exec.Cmd, place string) (*_Served, error) {
	served := &_Served{place: place, process: process, output: &_Output{grew: make(chan struct{}, 1)}, ended: make(chan struct{})}
	process.Stdout = _Stream{output: served.output, written: &served.output.stdout}
	process.Stderr = _Stream{output: served.output, written: &served.output.stderr}
	if err := process.Start(); err != nil {
		return nil, fault.Wrap(err, place)
	}
	go func() {
		process.Wait()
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
		served.output.lock.Lock()
		stdout, stderr := served.output.stdout.String(), served.output.stderr.String()
		served.output.lock.Unlock()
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
	syscall.Kill(-served.process.Process.Pid, syscall.SIGTERM)
	grace := time.NewTimer(endingGrace)
	defer grace.Stop()
	select {
	case <-served.ended:
	case <-grace.C:
		syscall.Kill(-served.process.Process.Pid, syscall.SIGKILL)
		<-served.ended
	}
}

type _Output struct {
	lock   sync.Mutex
	stdout strings.Builder
	stderr strings.Builder
	grew   chan struct{}
}

func (output *_Output) read() string {
	output.lock.Lock()
	defer output.lock.Unlock()
	return output.stdout.String() + output.stderr.String()
}

type _Stream struct {
	output  *_Output
	written *strings.Builder
}

func (stream _Stream) Write(chunk []byte) (int, error) {
	stream.output.lock.Lock()
	stream.written.Write(chunk)
	stream.output.lock.Unlock()
	select {
	case stream.output.grew <- struct{}{}:
	default:
	}
	return len(chunk), nil
}
