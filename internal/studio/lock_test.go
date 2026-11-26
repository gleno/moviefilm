package studio

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestStudioLockWritesAtomicallyAndProbesHealthEndpoint(test *testing.T) {
	directory := test.TempDir()
	scriptPath := filepath.Join(directory, "script.jaml")
	writeStudioFile(test, scriptPath, "")

	var healthHits atomic.Int32
	var stateHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/health":
			healthHits.Add(1)
			writeJson(response, map[string]any{"ok": true, "status": pausedStatus})
		case "/state":
			stateHits.Add(1)
			response.WriteHeader(http.StatusOK)
		default:
			response.WriteHeader(http.StatusNotFound)
		}
	}))
	test.Cleanup(server.Close)

	cleanup, err := WriteLock(scriptPath, server.URL)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(cleanup)

	lockPath, err := LockPath(scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(lockPath))
	if err != nil {
		test.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "studio.json" {
		test.Fatalf("expected only studio.json in workshop directory, got %d entries", len(entries))
	}

	found, ok := FindLiveStudio(test.Context(), scriptPath)
	if !ok || found != server.URL {
		test.Fatalf("expected live studio %s, got %q (%v)", server.URL, found, ok)
	}
	if healthHits.Load() == 0 {
		test.Errorf("FindLiveStudio did not probe /health")
	}
	if stateHits.Load() != 0 {
		test.Errorf("FindLiveStudio unexpectedly probed /state %d times when /health succeeded", stateHits.Load())
	}

	stopReading := make(chan struct{})
	var readErrors atomic.Int32
	var readers sync.WaitGroup
	readers.Add(1)
	go func() {
		defer readers.Done()
		for {
			select {
			case <-stopReading:
				return
			default:
				raw, err := os.ReadFile(lockPath)
				if err != nil {
					continue
				}
				var parsed StudioLock
				if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Url == "" || parsed.Pid <= 0 {
					readErrors.Add(1)
				}
			}
		}
	}()
	for range 25 {
		if _, err := WriteLock(scriptPath, server.URL); err != nil {
			test.Fatal(err)
		}
	}
	close(stopReading)
	readers.Wait()
	if readErrors.Load() != 0 {
		test.Errorf("observed %d partial or corrupt lock reads during atomic writes", readErrors.Load())
	}

	cleanup()
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		test.Errorf("cleanup did not remove studio.json: %v", err)
	}
}

func TestStudioLockPreservesLockFileWhenLiveProcessIsSlowOrBusy(test *testing.T) {
	directory := test.TempDir()
	scriptPath := filepath.Join(directory, "script.jaml")
	writeStudioFile(test, scriptPath, "")

	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	test.Cleanup(unblock)

	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		select {
		case <-release:
		case <-request.Context().Done():
			return
		}
		writeJson(response, map[string]any{"ok": true, "status": filmingStatus})
	}))
	test.Cleanup(server.Close)

	cleanup, err := WriteLock(scriptPath, server.URL)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(cleanup)

	if url, ok := FindLiveStudio(test.Context(), scriptPath); ok {
		test.Fatalf("slow server should time out probe, got %q", url)
	}

	lockPath, err := LockPath(scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	if _, err := os.Stat(lockPath); err != nil {
		test.Fatalf("transient probe timeout deleted live studio lock file: %v", err)
	}

	unblock()
	found, ok := FindLiveStudio(test.Context(), scriptPath)
	if !ok || found != server.URL {
		test.Fatalf("expected studio %s to be discoverable once responsive, got %q (%v)", server.URL, found, ok)
	}
}

func TestStudioLockRemovesStaleLockWhenProcessIsDead(test *testing.T) {
	directory := test.TempDir()
	scriptPath := filepath.Join(directory, "script.jaml")
	writeStudioFile(test, scriptPath, "")

	shortLived := exec.Command("true")
	if err := shortLived.Run(); err != nil {
		test.Fatal(err)
	}
	deadPid := shortLived.Process.Pid
	if syscall.Kill(deadPid, 0) == nil {
		test.Fatalf("expected pid %d to be dead", deadPid)
	}

	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		hits.Add(1)
		response.WriteHeader(http.StatusOK)
	}))
	test.Cleanup(server.Close)

	lockPath, err := LockPath(scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	absolute, err := filepath.Abs(scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	encoded, err := json.Marshal(StudioLock{Pid: deadPid, Url: server.URL, Script: absolute})
	if err != nil {
		test.Fatal(err)
	}
	writeStudioFile(test, lockPath, string(encoded)+"\n")

	if url, ok := FindLiveStudio(test.Context(), scriptPath); ok {
		test.Fatalf("dead PID should not be reported live, got %q", url)
	}
	if hits.Load() != 0 {
		test.Errorf("dead PID lock should not trigger HTTP probes, got %d hits", hits.Load())
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		test.Errorf("dead PID lock file was not removed: %v", err)
	}

	writeStudioFile(test, lockPath, "{not-valid-json")
	if _, ok := FindLiveStudio(test.Context(), scriptPath); ok {
		test.Errorf("corrupt lock file should not be reported live")
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		test.Errorf("corrupt lock file was not removed: %v", err)
	}
}

func TestHealthRouteAnswersImmediatelyWhileSessionTurnIsHeld(test *testing.T) {
	situation := newSituation()
	situation.enter(_Filming{_Place: _Place{show: &_Show{}}})
	studio := &Studio{
		session: &_Session{
			root:      context.Background(),
			situation: situation,
		},
		situation: situation,
	}
	handler, err := studio.Handler()
	if err != nil {
		test.Fatal(err)
	}
	server := httptest.NewServer(handler)
	test.Cleanup(server.Close)

	directory := test.TempDir()
	scriptPath := filepath.Join(directory, "script.jaml")
	writeStudioFile(test, scriptPath, "")
	cleanup, err := WriteLock(scriptPath, server.URL)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(cleanup)

	studio.session.turn.Lock()
	locked := true
	defer func() {
		if locked {
			studio.session.turn.Unlock()
		}
	}()

	probeContext, cancel := context.WithTimeout(test.Context(), time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(probeContext, http.MethodGet, server.URL+"/health", nil)
	if err != nil {
		test.Fatal(err)
	}
	started := time.Now()
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		test.Fatalf("GET /health blocked while session.turn was held: %v", err)
	}
	defer response.Body.Close()
	if elapsed := time.Since(started); elapsed > 400*time.Millisecond {
		test.Errorf("GET /health took %v while session.turn was held", elapsed)
	}
	if response.StatusCode != http.StatusOK {
		test.Fatalf("GET /health returned %d, expected 200", response.StatusCode)
	}
	var health struct {
		Ok     bool   `json:"ok"`
		Status string `json:"status"`
	}
	if err := json.UnmarshalRead(response.Body, &health); err != nil {
		test.Fatal(err)
	}
	if !health.Ok || health.Status != filmingStatus {
		test.Errorf("GET /health returned %+v, expected ok=true status=%q", health, filmingStatus)
	}

	found, ok := FindLiveStudio(test.Context(), scriptPath)
	if !ok || found != server.URL {
		test.Fatalf("FindLiveStudio failed while session.turn was held: %q (%v)", found, ok)
	}

	for _, busy := range []struct {
		phase  _Phase
		status string
	}{
		{_Filming{_Place: _Place{show: &_Show{}}}, filmingStatus},
		{_Loading{_Place: _Place{show: &_Show{}}, note: "building"}, loadingStatus},
	} {
		situation.enter(busy.phase)
		stateRequest, err := http.NewRequestWithContext(probeContext, http.MethodGet, server.URL+"/state", nil)
		if err != nil {
			test.Fatal(err)
		}
		stateResponse, err := http.DefaultClient.Do(stateRequest)
		if err != nil {
			test.Fatalf("GET /state blocked in %s status while session.turn was held: %v", busy.status, err)
		}
		var state State
		decodeErr := json.UnmarshalRead(stateResponse.Body, &state)
		stateResponse.Body.Close()
		if decodeErr != nil {
			test.Fatal(decodeErr)
		}
		if stateResponse.StatusCode != http.StatusOK || state.Status != busy.status {
			test.Errorf("GET /state in %s returned status %d and body status %q", busy.status, stateResponse.StatusCode, state.Status)
		}
	}

	studio.session.turn.Unlock()
	locked = false

	situation.enter(_Broken{_Place: _Place{show: &_Show{}}, problem: "syntax error"})
	brokenResponse, err := http.Get(server.URL + "/state")
	if err != nil {
		test.Fatal(err)
	}
	var broken State
	decodeErr := json.UnmarshalRead(brokenResponse.Body, &broken)
	brokenResponse.Body.Close()
	if decodeErr != nil {
		test.Fatal(decodeErr)
	}
	if brokenResponse.StatusCode != http.StatusOK || broken.Status != brokenStatus || !strings.Contains(broken.Problem, "syntax error") {
		test.Errorf("GET /state in broken status returned %d %+v", brokenResponse.StatusCode, broken)
	}
}

func TestStudioLockPreservesReplacedLockDuringStaleCleanup(test *testing.T) {
	directory := test.TempDir()
	scriptPath := filepath.Join(directory, "script.jaml")
	writeStudioFile(test, scriptPath, "")

	serverB := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		writeJson(response, map[string]any{"ok": true, "status": pausedStatus, "voices": "live"})
	}))
	test.Cleanup(serverB.Close)

	cleanupA, err := WriteLockWithVoices(scriptPath, "http://127.0.0.1:1", "silent")
	if err != nil {
		test.Fatal(err)
	}
	lockPath, err := LockPath(scriptPath)
	if err != nil {
		test.Fatal(err)
	}
	staleBytes, err := os.ReadFile(lockPath)
	if err != nil {
		test.Fatal(err)
	}

	cleanupB, err := WriteLockWithVoices(scriptPath, serverB.URL, "live")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(cleanupB)

	removeStaleLock(lockPath, staleBytes)
	cleanupA()

	info, ok := FindLiveStudioInfo(test.Context(), scriptPath)
	if !ok || info.Url != serverB.URL || info.Voices != "live" {
		test.Fatalf("newer studio lock was clobbered or unreadable: %+v (%v)", info, ok)
	}

	currentBytes, err := os.ReadFile(lockPath)
	if err != nil {
		test.Fatal(err)
	}
	removeStaleLock(lockPath, currentBytes)
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		test.Fatalf("expected matching stale lock to be removed: %v", err)
	}
}

func TestStudioLockAndHealthAdvertiseVoicesMode(test *testing.T) {
	situation := newSituation()
	situation.enter(_Showing{_Place: _Place{show: &_Show{}}})
	studio := &Studio{
		session: &_Session{
			opening:   Opening{Voices: "silent"},
			root:      context.Background(),
			situation: situation,
		},
		situation: situation,
	}
	handler, err := studio.Handler()
	if err != nil {
		test.Fatal(err)
	}
	server := httptest.NewServer(handler)
	test.Cleanup(server.Close)

	response, err := http.Get(server.URL + "/health")
	if err != nil {
		test.Fatal(err)
	}
	var health struct {
		Ok     bool   `json:"ok"`
		Status string `json:"status"`
		Voices string `json:"voices"`
	}
	decodeErr := json.UnmarshalRead(response.Body, &health)
	response.Body.Close()
	if decodeErr != nil {
		test.Fatal(decodeErr)
	}
	if !health.Ok || health.Status != showingStatus || health.Voices != "silent" {
		test.Fatalf("GET /health returned %+v, expected ok=true status=%q voices=%q", health, showingStatus, "silent")
	}

	directory := test.TempDir()
	scriptPath := filepath.Join(directory, "script.jaml")
	writeStudioFile(test, scriptPath, "")

	cleanupPlain, err := WriteLock(scriptPath, server.URL)
	if err != nil {
		test.Fatal(err)
	}
	infoFromHealth, ok := FindLiveStudioInfo(test.Context(), scriptPath)
	if !ok || infoFromHealth.Url != server.URL || infoFromHealth.Voices != "silent" {
		test.Fatalf("FindLiveStudioInfo from plain lock returned %+v (%v)", infoFromHealth, ok)
	}
	cleanupPlain()

	cleanupWithVoices, err := WriteLockWithVoices(scriptPath, server.URL, "live")
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(cleanupWithVoices)
	infoFromLock, ok := FindLiveStudioInfo(test.Context(), scriptPath)
	if !ok || infoFromLock.Url != server.URL || infoFromLock.Voices != "live" {
		test.Fatalf("FindLiveStudioInfo from lock with voices returned %+v (%v)", infoFromLock, ok)
	}
}
