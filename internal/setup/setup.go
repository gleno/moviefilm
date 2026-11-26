package setup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
)

type _Shell struct {
	directory   string
	environment []string
}

func (shell _Shell) command(commandLine string) *exec.Cmd {
	command := exec.Command("sh", "-c", commandLine)
	command.Dir = shell.directory
	command.Env = shell.environment
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.WaitDelay = waitDelay
	return command
}

type _ServedGroup struct {
	lock       sync.Mutex
	served     []*_Served
	isStopping bool
}

func Start(ctx context.Context) (context.Context, func(), error) {
	loaded := ioc.GetProvided[script.Script](ctx)
	ctx, interrupt := context.WithCancelCause(ctx)
	servedGroup := &_ServedGroup{}
	stop := sync.OnceFunc(func() {
		servedGroup.stop()
		interrupt(nil)
	})
	shell := _Shell{directory: filepath.Dir(loaded.Workshop()), environment: os.Environ()}
	for index, command := range loaded.Setup {
		if ctx.Err() != nil {
			cause := context.Cause(ctx)
			stop()
			return ctx, stop, cause
		}
		for name, value := range command.Environment {
			shell.environment = append(shell.environment, name+"="+value)
		}
		place := fmt.Sprintf("setup[%d]", index)
		if !command.Serve {
			if err := runCommand(ctx, shell.command(command.CommandLine), place); err != nil {
				stop()
				return ctx, stop, err
			}
			continue
		}
		served, err := serve(shell.command(command.CommandLine), place)
		if err != nil {
			stop()
			return ctx, stop, err
		}
		servedGroup.add(served)
		if err := served.awaitReady(ctx, command); err != nil {
			stop()
			return ctx, stop, err
		}
		go servedGroup.interruptWhenEnded(served, interrupt)
	}
	if ctx.Err() != nil {
		cause := context.Cause(ctx)
		stop()
		return ctx, stop, cause
	}
	return ctx, stop, nil
}

func runCommand(ctx context.Context, process *exec.Cmd, place string) error {
	output := newOutput()
	stream := _Stream{output: output, written: &output.stdout}
	process.Stdout = stream
	process.Stderr = stream
	if process.WaitDelay == 0 {
		process.WaitDelay = waitDelay
	}
	if err := process.Start(); err != nil {
		return fault.Wrap(err, place)
	}
	var waitErr error
	var groupAliveAtExit bool
	ended := make(chan struct{})
	go func() {
		waitErr = process.Wait()
		groupAliveAtExit = processGroupAlive(process.Process.Pid)
		close(ended)
	}()
	select {
	case <-ended:
		if waitErr != nil {
			terminateProcessGroupWithSurvivors(process.Process.Pid, ended, endingGrace, &groupAliveAtExit)
			return fault.Wrapf(waitErr, "%s: %s", place, output.read())
		}
		return nil
	case <-ctx.Done():
		terminateProcessGroupWithSurvivors(process.Process.Pid, ended, endingGrace, &groupAliveAtExit)
		return context.Cause(ctx)
	}
}

func (servedGroup *_ServedGroup) add(served *_Served) {
	servedGroup.lock.Lock()
	defer servedGroup.lock.Unlock()
	servedGroup.served = append(servedGroup.served, served)
}

func (servedGroup *_ServedGroup) interruptWhenEnded(served *_Served, interrupt context.CancelCauseFunc) {
	<-served.ended
	servedGroup.lock.Lock()
	stopping := servedGroup.isStopping
	servedGroup.lock.Unlock()
	if !stopping {
		interrupt(fault.Errorf("%s: the served command ended:\n%s", served.place, served.output.read()))
	}
}

func (servedGroup *_ServedGroup) stop() {
	servedGroup.lock.Lock()
	servedGroup.isStopping = true
	served := servedGroup.served
	servedGroup.lock.Unlock()
	for index := len(served) - 1; index >= 0; index-- {
		served[index].end()
	}
}
