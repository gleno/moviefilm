package studio

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"os"
	"path/filepath"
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
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		return nil, fault.Wrap(err, "studio: creating workshop directory")
	}
	lock := StudioLock{Pid: os.Getpid(), Url: url, Script: absolute}
	encoded, err := json.Marshal(lock)
	if err != nil {
		return nil, fault.Wrap(err, "studio: encoding studio lock")
	}
	if err := os.WriteFile(lockPath, append(encoded, '\n'), 0o644); err != nil {
		return nil, fault.Wrap(err, "studio: writing studio lock")
	}
	pid := os.Getpid()
	return func() {
		raw, err := os.ReadFile(lockPath)
		if err != nil {
			return
		}
		var current StudioLock
		if json.Unmarshal(raw, &current) == nil && current.Pid == pid {
			os.Remove(lockPath)
		}
	}, nil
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
	if err := syscall.Kill(lock.Pid, 0); err != nil {
		os.Remove(lockPath)
		return "", false
	}
	pingCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	request, err := http.NewRequestWithContext(pingCtx, http.MethodGet, lock.Url+"/state", nil)
	if err != nil {
		return "", false
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		os.Remove(lockPath)
		return "", false
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		os.Remove(lockPath)
		return "", false
	}
	return lock.Url, true
}
