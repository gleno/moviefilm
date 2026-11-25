package film

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

type _CountingVoice struct {
	calls []string
}

func (voice *_CountingVoice) SynthesizeVoice(ctx context.Context, declared script.Voice, text string) (speech.Spoken, error) {
	voice.calls = append(voice.calls, text)
	return speech.Silent{}.SynthesizeVoice(ctx, declared, text)
}

func loadFilmContext(test *testing.T, text string, voice speech.VoiceSynthesizer) (context.Context, script.Script) {
	test.Helper()
	directory := test.TempDir()
	for _, jsx := range []string{"slide.tsx", "callout.tsx", "window.tsx"} {
		path := filepath.Join(directory, "mfs", jsx)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			test.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("export function T() { return null }\n"), 0o644); err != nil {
			test.Fatal(err)
		}
	}
	scriptPath := filepath.Join(directory, "script.jaml")
	if err := os.WriteFile(scriptPath, []byte(text), 0o644); err != nil {
		test.Fatal(err)
	}
	loaded, err := script.Load(test.Context(), scriptPath)
	if err != nil {
		test.Fatalf("script.Load: %v", err)
	}
	ctx := ioc.WithProvided(test.Context(), loaded,
		ioc.As[speech.VoiceSynthesizer](voice),
		ioc.As[sound.Synthesizer](sound.Silent{}),
	)
	return ctx, loaded
}

func TestAnchorsAndInstantStepsDoNotSplitJoinedSpeech(test *testing.T) {
	voice := &_CountingVoice{}
	ctx, _ := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
sounds:
  click: {description: click, duration: 500ms}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b]}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: intro
      layers:
        - name: main
          template: slide
          args: {title: Hi}
          state: a
      steps:
        - say: "First line."
        - anchor: mid
        - layer: {name: main, state: b}
        - play: click:0.5
        - say: "Second line."
`, voice)

	planned, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	if len(voice.calls) != 1 {
		test.Fatalf("expected 1 joined TTS call, got %d: %q", len(voice.calls), voice.calls)
	}
	if len(planned[0].ScenePlay.Stretches) != 1 {
		test.Fatalf("stretches = %d, want 1", len(planned[0].ScenePlay.Stretches))
	}
	if len(planned[0].Anchors) != 1 || planned[0].Anchors[0].Name != "mid" || planned[0].Anchors[0].At <= 0 {
		test.Fatalf("anchors = %+v", planned[0].Anchors)
	}
}

func TestParallelOverrunFailsPlanningBeforeFilming(test *testing.T) {
	ctx, _ := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  window: {jsx: mfs/window.tsx}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: demo
      layers:
        - name: app
          browser: {url: "http://localhost:8080"}
      steps:
        - parallel:
            - say: "Hi."
            - steps:
                - wait: 5s
        - say: "Next line."
`, speech.Silent{})

	_, err := Plan(ctx)
	if err == nil || !strings.Contains(err.Error(), "add a wait step to split the stretch") {
		test.Fatalf("err = %v, want overrun error", err)
	}
}

func TestNamedAudioTracksMergeMuteAndShareAcrossScenes(test *testing.T) {
	ctx, _ := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
sounds:
  music: {description: guitar, duration: 5s, loop: true}
  room: {description: room tone, duration: 5s, loop: true}
  swell: {description: riser, duration: 1s}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  audio:
    bed: {sound: music, volume: 0.3, fade: {in: 300ms, out: 500ms}}
  scenes:
    - id: s1
      layers: [{name: main, template: slide, args: {title: One}}]
      audio:
        ambience: {sound: room, volume: 0.2}
      steps: [{say: "One."}]
    - id: s2
      layers: [{name: main, template: slide, args: {title: Two}}]
      audio:
        riser: {sound: swell, volume: 0.6, end: exit}
      steps: [{say: "Two."}]
    - id: s3
      layers: [{name: main, template: slide, args: {title: Three}}]
      audio:
        bed: false
      steps: [{say: "Three."}]
`, speech.Silent{})

	planned, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	if len(planned[0].Tracks) != 2 {
		test.Fatalf("scene 0 tracks = %d, want 2", len(planned[0].Tracks))
	}
	if planned[0].TrackByName("bed") != planned[1].TrackByName("bed") {
		test.Fatalf("expected bed track pointer to be shared across scenes 0 and 1")
	}
	if planned[1].TrackByName("riser") == nil || planned[1].TrackByName("riser").End != script.EndExit {
		test.Fatalf("scene 1 missing exit riser")
	}
	if planned[2].TrackByName("bed") != nil {
		test.Fatalf("scene 2 should have muted bed")
	}
}

func TestPlanRangeScopesTtsAndFoldsPriorOverlays(test *testing.T) {
	voice := &_CountingVoice{}
	ctx, _ := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b]}
  callout: {jsx: mfs/callout.tsx, args: {text: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  overlays:
    - name: badge
      template: callout
      args: {text: initial}
      show: false
  scenes:
    - id: s1
      layers: [{name: main, template: slide, args: {title: One}, state: a}]
      steps:
        - layer: {name: badge, show: true, args: {text: updated}}
        - say: "Skipped scene narration."
    - id: s2
      layers: [{name: main, template: slide, args: {title: Two}, state: a}]
      steps:
        - say: "Before anchor."
        - wait: 500ms
        - anchor: focus
        - say: "Inside anchor."
        - anchor: done
        - wait: 500ms
        - say: "After anchor."
`, voice)

	chosen, err := script.ParseRange("focus..done")
	if err != nil {
		test.Fatal(err)
	}
	planned, err := PlanRange(ctx, &chosen)
	if err != nil {
		test.Fatal(err)
	}
	if len(voice.calls) != 1 || voice.calls[0] != "Inside anchor." {
		test.Fatalf("voice calls = %q, want only [Inside anchor.]", voice.calls)
	}
	if len(planned.Scenes) != 1 || planned.Scenes[0].SceneIndex != 1 {
		test.Fatalf("scenes = %+v", planned.Scenes)
	}
	var badge *FoldedLayer
	for index := range planned.Scenes[0].ScenePlay.Overlays {
		if planned.Scenes[0].ScenePlay.Overlays[index].Name == "badge" {
			badge = &planned.Scenes[0].ScenePlay.Overlays[index]
		}
	}
	if badge == nil || !badge.Visible || badge.Arguments["text"] != "updated" {
		test.Fatalf("folded badge = %+v", badge)
	}
}

func TestReadOnlyVoiceCacheUsesCachedHitWithoutWritingMiss(test *testing.T) {
	dir := test.TempDir()
	voice := script.Voice{Provider: "elevenlabs", Model: "m", Id: "i"}
	writer := speech.Cached{Directory: dir, VoiceSynthesizer: speech.Silent{}}
	if _, err := writer.SynthesizeVoice(test.Context(), voice, "cached line"); err != nil {
		test.Fatal(err)
	}
	reader := speech.Cached{Directory: dir, VoiceSynthesizer: speech.Silent{}, ReadOnly: true}
	if _, err := reader.SynthesizeVoice(test.Context(), voice, "cached line"); err != nil {
		test.Fatal(err)
	}
	if _, err := reader.SynthesizeVoice(test.Context(), voice, "uncached line"); err != nil {
		test.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		test.Fatal(err)
	}
	if len(entries) != 2 {
		test.Fatalf("expected only 2 files (1 cached entry), got %d", len(entries))
	}
}

func TestPlaceCuesSlicesMidStretchStartAndEnd(test *testing.T) {
	planned := PlannedScene{
		ScenePlay: ScenePlay{
			Stretches: []Stretch{{Length: 5 * time.Second}},
		},
		Heard: []Heard{{Voice: Cue{Clip: sound.Clip{Audio: []byte("audio"), Format: "wav"}, Volume: 1}}},
	}
	played := Played{
		StretchStarts: map[int]time.Duration{0: -2 * time.Second},
		StretchEnds:   map[int]time.Duration{0: 1500 * time.Millisecond},
	}
	cues := planned.placeCues(played)
	if len(cues) != 1 {
		test.Fatalf("cues = %+v", cues)
	}
	if cues[0].At != 0 || cues[0].TrimStart != 2*time.Second || cues[0].TrimEnd != 3500*time.Millisecond {
		test.Fatalf("cue = %+v", cues[0])
	}
}
