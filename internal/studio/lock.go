package studio

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gleno/fault"
)

type StudioLock struct {
	Pid    int    `json:"pid"`
	Url    string `json:"url"`
	Script string `json:"script"`
}

func LockPath(scriptPath string) (string, error) {
	absolute, err := filepath.Abs(scriptPath)
	if err != nil {
		return "", fault.Wrap(err, "studio: resolving script path")
	}
	return filepath.Join(filepath.Dir(absolute), ".moviefilm", "studio.json"), nil
}

func WriteLock(scriptPath string, url string) (func(), error) {
	absolute, err := filepath.Abs(scriptPath)
	if err != nil {
		return nil, fault.Wrap(err, "studio: resolving script path")
	}
	lockPath := filepath.Join(filepath.Dir(absolute), ".moviefilm", "studio.json")
	directory := filepath.Dir(lockPath)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return nil, fault.Wrap(err, "studio: creating workshop directory")
	}
	pid := os.Getpid()
	lock := StudioLock{Pid: pid, Url: url, Script: absolute}
	encoded, err := json.Marshal(lock)
	if err != nil {
		return nil, fault.Wrap(err, "studio: encoding studio lock")
	}
	if err := writeFileAtomically(directory, lockPath, append(encoded, '\n')); err != nil {
		return nil, fault.Wrap(err, "studio: writing studio lock")
	}
	return func() {
		raw, err := os.ReadFile(lockPath)
		if err != nil {
			return
		}
		var current StudioLock
		if json.Unmarshal(raw, &current) == nil && current.Pid == pid && current.Url == url {
			os.Remove(lockPath)
		}
	}, nil
}

func writeFileAtomically(directory string, target string, content []byte) error {
	temporary, err := os.CreateTemp(directory, "studio-*.json.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	keep := false
	defer func() {
		if !keep {
			os.Remove(temporaryPath)
		}
	}()
	if _, err := temporary.Write(content); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Chmod(0o644); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, target); err != nil {
		return err
	}
	keep = true
	return nil
}

func FindLiveStudio(ctx context.Context, scriptPath string) (string, bool) {
	absolute, err := filepath.Abs(scriptPath)
	if err != nil {
		return "", false
	}
	lockPath := filepath.Join(filepath.Dir(absolute), ".moviefilm", "studio.json")
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		return "", false
	}
	var lock StudioLock
	if err := json.Unmarshal(raw, &lock); err != nil || lock.Url == "" || lock.Pid <= 0 {
		os.Remove(lockPath)
		return "", false
	}
	if lock.Script != "" && lock.Script != absolute {
		return "", false
	}
	if !processIsAlive(lock.Pid) {
		os.Remove(lockPath)
		return "", false
	}
	pingContext, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	alive, err := probeStudio(pingContext, strings.TrimRight(lock.Url, "/"))
	if err != nil {
		if !processIsAlive(lock.Pid) || errors.Is(err, syscall.ECONNREFUSED) {
			os.Remove(lockPath)
		}
		return "", false
	}
	if !alive {
		if !processIsAlive(lock.Pid) {
			os.Remove(lockPath)
		}
		return "", false
	}
	return lock.Url, true
}

func processIsAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func probeStudio(ctx context.Context, baseUrl string) (bool, error) {
	status, err := probeEndpoint(ctx, baseUrl+"/health")
	if err != nil {
		return false, err
	}
	if status == http.StatusOK {
		return true, nil
	}
	if status == http.StatusNotFound {
		status, err = probeEndpoint(ctx, baseUrl+"/state")
		if err != nil {
			return false, err
		}
		return status == http.StatusOK, nil
	}
	return false, nil
}

func probeEndpoint(ctx context.Context, endpoint string) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, err
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	return response.StatusCode, nil
}
