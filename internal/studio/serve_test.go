package studio

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/script"
)

type _FailingWriter struct {
	header http.Header
	writes int
}

func (writer *_FailingWriter) Header() http.Header {
	if writer.header == nil {
		writer.header = http.Header{}
	}
	return writer.header
}

func (writer *_FailingWriter) WriteHeader(int) {}

func (writer *_FailingWriter) Write([]byte) (int, error) {
	writer.writes++
	return 0, errors.New("broken pipe")
}

func newServeTestStudio(test *testing.T) (*Studio, http.Handler) {
	test.Helper()
	situation := newSituation()
	show := &_Show{
		ctx: test.Context(),
		loaded: script.Script{
			Moviefilm: script.Moviefilm{
				Size:            script.Size{Width: 640, Height: 360},
				FramesPerSecond: 30,
			},
		},
		plannedScenes: []film.PlannedScene{
			{
				SceneIndex: 0,
				ScenePlay: film.ScenePlay{
					Scene: script.Scene{Id: "intro"},
					Stretches: []film.Stretch{
						{Length: time.Second, Steps: []film.StepPlay{{At: 0}}},
					},
				},
			},
		},
		beats: [][]film.Position{{{}}},
	}
	situation.enter(_Showing{_Place: _Place{show: show}})
	studio := &Studio{
		session: &_Session{
			opening:   Opening{Voices: "silent"},
			root:      test.Context(),
			clock:     newPausedClock(),
			situation: situation,
		},
		situation: situation,
	}
	handler, err := studio.Handler()
	if err != nil {
		test.Fatal(err)
	}
	return studio, handler
}

func TestServeHttpRejectsOversizedBodies(test *testing.T) {
	_, handler := newServeTestStudio(test)
	huge := `{"js":"` + strings.Repeat("a", maxRequestBodyBytes+1024) + `"}`

	for _, path := range []string{"/inspect", "/film", "/shot", "/goto", "/act", "/assemble"} {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(huge))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusRequestEntityTooLarge {
			test.Errorf("POST %s with oversized body returned %d, expected %d", path, recorder.Code, http.StatusRequestEntityTooLarge)
		}
	}

	oversizedForm := strings.Repeat("a", maxRequestBodyBytes+1024)
	formCases := []struct {
		target      string
		contentType string
		body        string
	}{
		{target: "/goto", contentType: "application/x-www-form-urlencoded", body: "at=" + oversizedForm},
		{target: "/goto?at=intro", contentType: "application/x-www-form-urlencoded", body: "pad=" + oversizedForm},
		{target: "/act", contentType: "application/x-www-form-urlencoded", body: "do=" + oversizedForm},
		{target: "/act?do=%7Bclick%3A+%22%23go%22%7D", contentType: "application/x-www-form-urlencoded; charset=utf-8", body: "pad=" + oversizedForm},
	}
	for _, formCase := range formCases {
		request := httptest.NewRequest(http.MethodPost, formCase.target, strings.NewReader(formCase.body))
		request.Header.Set("Content-Type", formCase.contentType)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusRequestEntityTooLarge {
			test.Errorf("POST %s with oversized form body returned %d (%q), expected %d", formCase.target, recorder.Code, recorder.Body.String(), http.StatusRequestEntityTooLarge)
		}
	}
}

func TestServeHttpPlayRefusesBrokenStudio(test *testing.T) {
	studio, handler := newServeTestStudio(test)
	studio.situation.enter(_Broken{_Place: _Place{show: &_Show{}}, problem: "bad script"})

	request := httptest.NewRequest(http.MethodPost, "/play", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnprocessableEntity || !strings.Contains(recorder.Body.String(), "bad script") {
		test.Fatalf("POST /play on broken studio returned %d %q", recorder.Code, recorder.Body.String())
	}
	if state := studio.State(); state.Status != brokenStatus || state.Problem != "bad script" {
		test.Fatalf("POST /play on broken studio altered state to %+v", state)
	}
}

func TestServeHttpValidatesInspectIn(test *testing.T) {
	_, handler := newServeTestStudio(test)
	request := httptest.NewRequest(http.MethodPost, "/inspect", strings.NewReader(`{"in":"bogus","selector":"div"}`))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnprocessableEntity {
		test.Fatalf("POST /inspect with invalid in returned %d (%q), expected 422", recorder.Code, recorder.Body.String())
	}
}

func TestServeHttpFilmRejectsNegativeAndNonFiniteFpsAndDensity(test *testing.T) {
	studio, handler := newServeTestStudio(test)

	for _, payload := range []struct {
		body string
		want string
	}{
		{body: `{"fps": -15}`, want: "fps"},
		{body: `{"density": -1}`, want: "density"},
	} {
		request := httptest.NewRequest(http.MethodPost, "/film", strings.NewReader(payload.body))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnprocessableEntity || !strings.Contains(recorder.Body.String(), payload.want) {
			test.Fatalf("POST /film %s returned %d (%q), expected 422 mentioning %q", payload.body, recorder.Code, recorder.Body.String(), payload.want)
		}
	}

	for _, badDensity := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := studio.Film(test.Context(), FilmRequest{Density: badDensity}); err == nil {
			test.Fatalf("Film with density=%v succeeded, expected validation error", badDensity)
		}
	}
}

func TestServeHttpValidatesFrameAfterAndReturns503WhenClosed(test *testing.T) {
	studio, handler := newServeTestStudio(test)

	for _, query := range []string{"?after=abc", "?after=-5"} {
		request := httptest.NewRequest(http.MethodGet, "/frame"+query, nil)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			test.Errorf("GET /frame%s returned %d, expected 400", query, recorder.Code)
		}
	}

	studio.situation.close()
	request := httptest.NewRequest(http.MethodGet, "/frame?after=0", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable {
		test.Fatalf("GET /frame on closed studio returned %d, expected 503", recorder.Code)
	}
}

func TestServeHttpHandlesFormEncodedGotoAndActAndPlayBool(test *testing.T) {
	_, handler := newServeTestStudio(test)

	invalidPlay := httptest.NewRequest(http.MethodPost, "/goto", strings.NewReader("at=intro&play=maybe"))
	invalidPlay.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	invalidPlayRecorder := httptest.NewRecorder()
	handler.ServeHTTP(invalidPlayRecorder, invalidPlay)
	if invalidPlayRecorder.Code != http.StatusUnprocessableEntity || !strings.Contains(invalidPlayRecorder.Body.String(), "play") {
		test.Fatalf("form-encoded /goto with invalid play returned %d %q", invalidPlayRecorder.Code, invalidPlayRecorder.Body.String())
	}

	formAct := httptest.NewRequest(http.MethodPost, "/act", strings.NewReader("do=%7Bsay%3A+%22hello%22%7D"))
	formAct.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	formActRecorder := httptest.NewRecorder()
	handler.ServeHTTP(formActRecorder, formAct)
	if formActRecorder.Code != http.StatusUnprocessableEntity {
		test.Fatalf("form-encoded /act returned %d %q, expected 422", formActRecorder.Code, formActRecorder.Body.String())
	}
	if strings.Contains(formActRecorder.Body.String(), "invalid JSON") {
		test.Fatalf("form-encoded /act tried to decode body as JSON: %q", formActRecorder.Body.String())
	}
	if !strings.Contains(formActRecorder.Body.String(), "step.say") {
		test.Fatalf("form-encoded /act did not parse form field do: %q", formActRecorder.Body.String())
	}
}

func TestServeStateWhilePlayingSkipsAudit(test *testing.T) {
	studio, handler := newServeTestStudio(test)
	clock := newPausedClock()
	clock.resume()
	done := make(chan struct{})
	run := &_Run{
		situation: studio.situation,
		clock:     clock,
		show:      studio.situation.place().show,
		playing:   &_PlayingStretch{scene: 0, stretch: 0, started: clock.Now()},
		cancel:    func() { close(done) },
		done:      done,
	}
	studio.session.clock = clock
	studio.situation.enter(run)
	test.Cleanup(studio.situation.close)

	request := httptest.NewRequest(http.MethodGet, "/state", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		test.Fatalf("GET /state while playing returned %d %q", recorder.Code, recorder.Body.String())
	}
	var state State
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		test.Fatal(err)
	}
	if state.Status != playingStatus {
		test.Fatalf("expected playing status, got %q", state.Status)
	}
}

func TestServeEventsExitsWhenResponseWriteFails(test *testing.T) {
	studio, _ := newServeTestStudio(test)
	ctx, cancel := context.WithCancel(test.Context())
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx)
	writer := &_FailingWriter{}

	finished := make(chan struct{})
	go func() {
		defer close(finished)
		studio.serveEvents(writer, request)
	}()

	select {
	case <-finished:
	case <-time.After(time.Second):
		test.Fatal("serveEvents did not exit after response write failed")
	}
	if writer.writes != 1 {
		test.Fatalf("expected serveEvents to stop after first failed write, got %d writes", writer.writes)
	}
}

func TestPreviewAudioHushEpochOverlappingBedCacheEvictionAndDelayedFade(test *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		test.Skip("node not installed")
	}
	transformed := api.Transform(previewSource, api.TransformOptions{Loader: api.LoaderTS, Target: api.ES2022})
	if len(transformed.Errors) > 0 {
		test.Fatalf("preview.ts failed to compile: %s", transformed.Errors[0].Text)
	}

	harness := `
const assert = require("node:assert/strict");
const listeners = new Map();
const elements = new Map();
function makeElement(id) {
  const el = {
    id,
    hidden: false,
    textContent: "",
    dataset: {},
    width: 0,
    height: 0,
    addEventListener() {},
    replaceChildren() {},
    append() {},
    getContext() { return { drawImage() {} }; },
  };
  elements.set(id, el);
  return el;
}
for (const id of ["status", "veil", "note", "problem", "play", "restart", "reload", "anchors", "timeline", "caption", "where", "picture"]) {
  makeElement(id);
}
global.HTMLButtonElement = class {};
global.document = {
  getElementById: (id) => elements.get(id) || makeElement(id),
  querySelectorAll: () => [],
  querySelector: () => null,
  createElement: () => makeElement("dyn"),
  addEventListener() {},
};
let eventSourceHandler = null;
global.EventSource = class {
  addEventListener(name, fn) {
    if (name === "message") eventSourceHandler = fn;
  }
};
const createdSources = [];
const createdGains = [];
let fakeTime = 10;
class FakeGain {
  constructor() {
    this.disconnected = false;
    this.calls = [];
    this.gain = {
      value: 1,
      setValueAtTime: (value, at) => this.calls.push(["set", value, at]),
      linearRampToValueAtTime: (value, at) => this.calls.push(["ramp", value, at]),
      cancelScheduledValues: (at) => this.calls.push(["cancel", at]),
    };
    createdGains.push(this);
  }
  connect(target) { return target; }
  disconnect() { this.disconnected = true; }
}
class FakeSource {
  constructor() {
    this.started = [];
    this.stopped = [];
    this.listeners = {};
    this.connectedGain = null;
    this.stopThrows = false;
    createdSources.push(this);
  }
  connect(gain) {
    this.connectedGain = gain;
    return gain;
  }
  addEventListener(name, fn) {
    if (!this.listeners[name]) this.listeners[name] = [];
    this.listeners[name].push(fn);
  }
  emitEnded() {
    for (const fn of this.listeners.ended ?? []) fn();
  }
  start(when, offset) { this.started.push({ when, offset }); }
  stop(when) {
    this.stopped.push(when ?? null);
    if (this.stopThrows) throw new Error("already stopped");
  }
}
global.AudioContext = class {
  constructor() { this.destination = { kind: "dest" }; }
  get currentTime() { return fakeTime; }
  createBufferSource() { return new FakeSource(); }
  createGain() { return new FakeGain(); }
  async decodeAudioData(bytes) {
    if (bytes === "corrupt") throw new Error("bad audio");
    return { duration: 10 };
  }
  async resume() {}
  async suspend() {}
};
const pendingFetches = new Map();
let fetchBehavior = new Map();
global.fetch = (url) => {
  if (url.startsWith("/frame")) return new Promise(() => {});
  const next = fetchBehavior.get(url);
  if (next) return next();
  return new Promise((resolve, reject) => {
    pendingFetches.set(url, { resolve, reject });
  });
};
` + string(transformed.Code) + `
async function flush() {
  for (let i = 0; i < 8; i++) await Promise.resolve();
}
function emit(payload) {
  eventSourceHandler({ data: JSON.stringify(payload) });
}
(async () => {
  emit({ kind: "bed", track: "bed", clip: "hushed.wav", loop: true, volume: 0.5 });
  emit({ kind: "hush" });
  const pendingHush = pendingFetches.get("/clip/hushed.wav");
  assert.ok(pendingHush, "expected fetch for hushed.wav");
  pendingHush.resolve({ ok: true, status: 200, arrayBuffer: async () => "ok" });
  await flush();
  assert.equal(createdSources.length, 0, "hushEpoch must prevent post-hush source.start");
  assert.equal(createdGains[0].disconnected, true, "aborted track ending gain must disconnect");

  let flakyCalls = 0;
  fetchBehavior.set("/clip/flaky.wav", async () => {
    flakyCalls++;
    if (flakyCalls === 1) return { ok: false, status: 503, arrayBuffer: async () => "err" };
    return { ok: true, status: 200, arrayBuffer: async () => "ok" };
  });
  emit({ kind: "sound", clip: "flaky.wav", volume: 0.9 });
  await flush();
  assert.equal(createdSources.length, 0, "503 clip fetch must not start source");
  emit({ kind: "sound", clip: "flaky.wav", volume: 0.9 });
  await flush();
  assert.equal(flakyCalls, 2, "failed clip promise must be evicted from buffers cache");
  assert.equal(createdSources.length, 1, "retry after eviction must succeed");

  fetchBehavior.set("/clip/bedA.wav", async () => ({ ok: true, status: 200, arrayBuffer: async () => "ok" }));
  fetchBehavior.set("/clip/bedB.wav", async () => ({ ok: true, status: 200, arrayBuffer: async () => "ok" }));
  emit({ kind: "bed", track: "music", clip: "bedA.wav", loop: true, volume: 0.5 });
  await flush();
  const bedASource = createdSources[createdSources.length - 1];
  emit({ kind: "bed", track: "music", clip: "bedB.wav", loop: true, volume: 0.5 });
  await flush();
  assert.equal(bedASource.stopped.length, 1, "overlapping bed event must stop previous bed on same track");

  fakeTime = 10;
  let releaseDelayed;
  fetchBehavior.set("/clip/delayed.wav", () => new Promise((resolve) => { releaseDelayed = resolve; }));
  emit({ kind: "bed", track: "sting", clip: "delayed.wav", delay: 2.0, fade: 0.5, volume: 0.6 });
  fakeTime = 10.3;
  releaseDelayed({ ok: true, status: 200, arrayBuffer: async () => "ok" });
  await flush();
  const delayedSource = createdSources[createdSources.length - 1];
  assert.equal(delayedSource.started.length, 1);
  assert.equal(delayedSource.started[0].when, 12);
  assert.equal(delayedSource.connectedGain.gain.value, 0, "fading track gain must initialize at 0");
  assert.deepEqual(delayedSource.connectedGain.calls, [
    ["set", 0, 12],
    ["ramp", 0.6, 12.5],
  ]);

  fakeTime = 20;
  fetchBehavior.set("/clip/reanchor.wav", async () => ({ ok: true, status: 200, arrayBuffer: async () => "ok" }));
  const gainsBeforeReanchor = createdGains.length;
  emit({ kind: "bed", track: "score", clip: "reanchor.wav", loop: true, volume: 0.7 });
  await flush();
  const reanchorEnding = createdGains[gainsBeforeReanchor];
  const reanchorSource = createdSources[createdSources.length - 1];
  const reanchorGain = reanchorSource.connectedGain;
  emit({ kind: "bedEnd", track: "score", delay: 5.0, fade: 0.5 });
  await flush();
  assert.deepEqual(reanchorSource.stopped, [25.5]);
  assert.equal(reanchorEnding.disconnected, false, "delayed bedEnd must not disconnect ending before ended");
  fakeTime = 22;
  emit({ kind: "bedEnd", track: "score", delay: 2.0, fade: 0.5 });
  await flush();
  assert.deepEqual(reanchorSource.stopped, [25.5, 24.5], "re-anchored bedEnd must reschedule still-playing track");
  assert.deepEqual(reanchorEnding.calls.slice(-4), [
    ["cancel", 22],
    ["set", 1, 22],
    ["set", 1, 24],
    ["ramp", 0, 24.5],
  ]);
  reanchorSource.emitEnded();
  assert.equal(reanchorGain.disconnected, true, "ended must disconnect track volume gain");
  assert.equal(reanchorEnding.disconnected, true, "ended must disconnect track ending gain");
  emit({ kind: "bedEnd", track: "score", delay: 1.0, fade: 0.2 });
  await flush();
  assert.equal(reanchorSource.stopped.length, 2, "bedEnd after ended must be ignored");

  fakeTime = 30;
  fetchBehavior.set("/clip/hushfade.wav", async () => ({ ok: true, status: 200, arrayBuffer: async () => "ok" }));
  const gainsBeforeHushFade = createdGains.length;
  emit({ kind: "bed", track: "hushbed", clip: "hushfade.wav", loop: true, volume: 0.6 });
  await flush();
  const hushFadeEnding = createdGains[gainsBeforeHushFade];
  const hushFadeSource = createdSources[createdSources.length - 1];
  const hushFadeGain = hushFadeSource.connectedGain;
  emit({ kind: "bedEnd", track: "hushbed", delay: 4.0, fade: 0.5 });
  await flush();
  emit({ kind: "hush" });
  await flush();
  assert.equal(hushFadeGain.disconnected, true, "hush must disconnect fading track volume gain");
  assert.equal(hushFadeEnding.disconnected, true, "hush must disconnect fading track ending gain");
  assert.equal(hushFadeSource.stopped.includes(null), true, "hush must immediately stop fading track");

  fakeTime = 40;
  fetchBehavior.set("/clip/replaceA.wav", async () => ({ ok: true, status: 200, arrayBuffer: async () => "ok" }));
  fetchBehavior.set("/clip/replaceB.wav", async () => ({ ok: true, status: 200, arrayBuffer: async () => "ok" }));
  const gainsBeforeReplaceA = createdGains.length;
  emit({ kind: "bed", track: "swap", clip: "replaceA.wav", loop: true, volume: 0.5 });
  await flush();
  const replaceAEnding = createdGains[gainsBeforeReplaceA];
  const replaceASource = createdSources[createdSources.length - 1];
  const replaceAGain = replaceASource.connectedGain;
  emit({ kind: "bedEnd", track: "swap", delay: 5.0, fade: 0.5 });
  await flush();
  emit({ kind: "bed", track: "swap", clip: "replaceB.wav", loop: true, volume: 0.5 });
  await flush();
  const replaceBSource = createdSources[createdSources.length - 1];
  assert.equal(replaceASource.stopped.includes(null), true, "replacement bed must stop pending fading track");
  assert.equal(replaceAGain.disconnected, true, "replacement bed must disconnect old volume gain");
  assert.equal(replaceAEnding.disconnected, true, "replacement bed must disconnect old ending gain");
  replaceASource.emitEnded();
  fakeTime = 41;
  emit({ kind: "bedEnd", track: "swap", delay: 2.0, fade: 0.5 });
  await flush();
  assert.deepEqual(replaceBSource.stopped, [43.5], "stale ended event from replaced track must not delete replacement track");

  replaceBSource.stopThrows = true;
  fakeTime = 42;
  emit({ kind: "bedEnd", track: "swap", delay: 1.0, fade: 0.2 });
  await flush();
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	command := exec.CommandContext(test.Context(), nodePath, "-e", harness)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		test.Fatalf("preview.ts audio tests failed: %v\n%s", err, output.String())
	}
}
