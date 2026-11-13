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
		for name, value := range command.Environment {
			shell.environment = append(shell.environment, name+"="+value)
		}
		place := fmt.Sprintf("setup[%d]", index)
		if !command.Serve {
			if output, err := shell.command(command.CommandLine).CombinedOutput(); err != nil {
				stop()
				return ctx, stop, fault.Wrapf(err, "%s: %s", place, output)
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
	return ctx, stop, nil
}

func (servedGroup *_ServedGroup) add(served *_Served) {
	servedGroup.lock.Lock()
	defer servedGroup.lock.Unlock()
	servedGroup.served = append(servedGroup.served, served)
}

func (servedGroup *_ServedGroup) interruptWhenEnded(served *_Served, interrupt context.CancelCauseFunc) {
	<-served.ended
	servedGroup.lock.Lock()
	defer servedGroup.lock.Unlock()
	if !servedGroup.isStopping {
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
