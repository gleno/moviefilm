package studio

import (
	"bytes"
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
	Voices string `json:"voices,omitzero"`
}

func LockPath(scriptPath string) (string, error) {
	absolute, err := filepath.Abs(scriptPath)
	if err != nil {
		return "", fault.Wrap(err, "studio: resolving script path")
	}
	return filepath.Join(filepath.Dir(absolute), ".moviefilm", "studio.json"), nil
}

func WriteLock(scriptPath string, url string) (func(), error) {
	return WriteLockWithVoices(scriptPath, url, "")
}

func WriteLockWithVoices(scriptPath string, url string, voices string) (func(), error) {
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
	lock := StudioLock{Pid: pid, Url: url, Script: absolute, Voices: voices}
	encoded, err := json.Marshal(lock)
	if err != nil {
		return nil, fault.Wrap(err, "studio: encoding studio lock")
	}
	content := append(encoded, '\n')
	if err := writeFileAtomically(directory, lockPath, content); err != nil {
		return nil, fault.Wrap(err, "studio: writing studio lock")
	}
	return func() {
		removeStaleLock(lockPath, content)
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

func removeStaleLock(lockPath string, expected []byte) {
	current, err := os.ReadFile(lockPath)
	if err != nil || !bytes.Equal(current, expected) {
		return
	}
	os.Remove(lockPath)
}

func FindLiveStudio(ctx context.Context, scriptPath string) (string, bool) {
	info, ok := FindLiveStudioInfo(ctx, scriptPath)
	if !ok {
		return "", false
	}
	return info.Url, true
}

func FindLiveStudioInfo(ctx context.Context, scriptPath string) (StudioLock, bool) {
	absolute, err := filepath.Abs(scriptPath)
	if err != nil {
		return StudioLock{}, false
	}
	lockPath := filepath.Join(filepath.Dir(absolute), ".moviefilm", "studio.json")
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		return StudioLock{}, false
	}
	var lock StudioLock
	if err := json.Unmarshal(raw, &lock); err != nil || lock.Url == "" || lock.Pid <= 0 {
		removeStaleLock(lockPath, raw)
		return StudioLock{}, false
	}
	if lock.Script != "" && lock.Script != absolute {
		return StudioLock{}, false
	}
	if !processIsAlive(lock.Pid) {
		removeStaleLock(lockPath, raw)
		return StudioLock{}, false
	}
	pingContext, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	alive, voices, err := probeStudio(pingContext, strings.TrimRight(lock.Url, "/"))
	if err != nil {
		if !processIsAlive(lock.Pid) || errors.Is(err, syscall.ECONNREFUSED) {
			removeStaleLock(lockPath, raw)
		}
		return StudioLock{}, false
	}
	if !alive {
		if !processIsAlive(lock.Pid) {
			removeStaleLock(lockPath, raw)
		}
		return StudioLock{}, false
	}
	if lock.Voices == "" && voices != "" {
		lock.Voices = voices
	}
	return lock, true
}

func processIsAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func probeStudio(ctx context.Context, baseUrl string) (bool, string, error) {
	status, body, err := probeEndpoint(ctx, baseUrl+"/health")
	if err != nil {
		return false, "", err
	}
	if status == http.StatusOK {
		var health struct {
			Voices string `json:"voices"`
		}
		_ = json.Unmarshal(body, &health)
		return true, health.Voices, nil
	}
	if status == http.StatusNotFound {
		status, _, err = probeEndpoint(ctx, baseUrl+"/state")
		if err != nil {
			return false, "", err
		}
		return status == http.StatusOK, "", nil
	}
	return false, "", nil
}

func probeEndpoint(ctx context.Context, endpoint string) (int, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	io.Copy(io.Discard, response.Body)
	return response.StatusCode, body, nil
}
