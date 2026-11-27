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

type _CountingSound struct {
	calls []string
}

func (spy *_CountingSound) SynthesizeSound(ctx context.Context, declared script.Sound) (sound.Clip, error) {
	spy.calls = append(spy.calls, declared.Description)
	return sound.Silent{}.SynthesizeSound(ctx, declared)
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

func TestPlanLiveRangeAndSharingTracksDoNotMutateSourceTracks(test *testing.T) {
	ctx, loaded := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
sounds:
  music: {description: guitar, duration: 5s, loop: true}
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
      steps: [{say: "First scene speaking."}]
    - id: s2
      layers: [{name: main, template: slide, args: {title: Two}}]
      steps: [{say: "Second scene speaking."}]
    - id: s3
      layers: [{name: main, template: slide, args: {title: Three}}]
      steps: [{say: "Third scene speaking."}]
`, speech.Silent{})

	allScenes, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	originalBed := allScenes[0].TrackByName("bed")
	if originalBed.OmitFadeIn || originalBed.OmitFadeOut {
		test.Fatalf("unexpected initial fade flags: %+v", originalBed)
	}

	chosen, err := script.ParseRange("here..+500ms")
	if err != nil {
		test.Fatal(err)
	}
	liveRange, err := PlanLiveRange(loaded, allScenes, ResolvedPoint{SceneIndex: 1, FromLive: true}, chosen)
	if err != nil {
		test.Fatal(err)
	}
	if originalBed.OmitFadeIn || originalBed.OmitFadeOut {
		test.Fatalf("PlanLiveRange mutated source allScenes track: %+v", originalBed)
	}
	if liveRange.Scenes[0].TrackByName("bed") == originalBed {
		test.Fatalf("PlanLiveRange reused source track pointer instead of cloning")
	}

	sourceTrack := &Track{Name: "bed", SoundName: "music", Cue: Cue{Volume: 0.3}, Fade: script.Fade{Out: script.Duration(500 * time.Millisecond)}}
	nextTrack := &Track{Name: "bed", SoundName: "music", Cue: Cue{Volume: 0.3}, Fade: script.Fade{Out: script.Duration(time.Second)}, OmitFadeOut: true}
	filmed := []FilmedScene{
		{PlannedScene: PlannedScene{Tracks: []*Track{sourceTrack}}},
		{PlannedScene: PlannedScene{Tracks: []*Track{nextTrack}}},
	}
	shared := sharingTracks(filmed)
	if sourceTrack.Fade.Out != script.Duration(500*time.Millisecond) || sourceTrack.OmitFadeOut {
		test.Fatalf("sharingTracks mutated source FilmedScene track: %+v", sourceTrack)
	}
	if filmed[1].PlannedScene.Tracks[0] != nextTrack {
		test.Fatalf("sharingTracks mutated source FilmedScene Tracks slice")
	}
	if shared[0].Tracks[0] != shared[1].Tracks[0] || shared[0].Tracks[0].Fade.Out != script.Duration(time.Second) {
		test.Fatalf("sharingTracks did not share cloned tracks properly: %+v", shared)
	}
}

func TestMarkEdgeFadesDoesNotSuppressExitTrackFadesAcrossNeighbors(test *testing.T) {
	ctx, loaded := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
sounds:
  swell: {description: riser, duration: 1s}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: s1
      layers: [{name: main, template: slide, args: {title: One}}]
      audio:
        fx: {sound: swell, volume: 0.5, end: exit, fade: {in: 200ms, out: 200ms}}
      steps: [{say: "One."}]
    - id: s2
      layers: [{name: main, template: slide, args: {title: Two}}]
      audio:
        fx: {sound: swell, volume: 0.5, end: exit, fade: {in: 200ms, out: 200ms}}
      steps: [{say: "Two."}]
    - id: s3
      layers: [{name: main, template: slide, args: {title: Three}}]
      audio:
        fx: {sound: swell, volume: 0.5, end: exit, fade: {in: 200ms, out: 200ms}}
      steps: [{say: "Three."}]
`, speech.Silent{})

	chosen, err := script.ParseRange("s2..s3")
	if err != nil {
		test.Fatal(err)
	}
	planned, err := PlanRange(ctx, &chosen)
	if err != nil {
		test.Fatal(err)
	}
	fx := planned.Scenes[0].TrackByName("fx")
	if fx == nil {
		test.Fatal("missing fx track")
	}
	if fx.OmitFadeIn || fx.OmitFadeOut {
		test.Fatalf("exit track should keep fades even with same-named neighbor tracks: %+v", fx)
	}

	single := []PlannedScene{{
		SceneIndex: 1,
		Tracks: []*Track{{
			Name:      "fx",
			SoundName: "swell",
			Cue:       Cue{Volume: 0.5},
			Fade:      script.Fade{In: script.Duration(200 * time.Millisecond), Out: script.Duration(200 * time.Millisecond)},
		}},
	}}
	markEdgeFades(loaded, single)
	if single[0].Tracks[0].OmitFadeIn || single[0].Tracks[0].OmitFadeOut {
		test.Fatalf("non-exit track should not suppress fades against EndExit neighbors: %+v", single[0].Tracks[0])
	}
}

func TestOverlayStatePropagatesAcrossEverySceneInPlanAndRanges(test *testing.T) {
	ctx, loaded := loadFilmContext(test, `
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
        - layer: {name: badge, show: true, args: {text: after-s1}}
        - say: "First scene."
    - id: s2
      layers: [{keep: main}]
      steps:
        - layer: {name: badge, args: {text: after-s2}}
        - say: "Second scene."
    - id: s3
      layers: [{keep: main}]
      steps:
        - say: "Third scene."
`, speech.Silent{})

	findBadge := func(overlays []FoldedLayer) *FoldedLayer {
		for index := range overlays {
			if overlays[index].Name == "badge" {
				return &overlays[index]
			}
		}
		return nil
	}

	planned, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	if badge := findBadge(planned[1].ScenePlay.Overlays); badge == nil || !badge.Visible || badge.Arguments["text"] != "after-s1" {
		test.Fatalf("Plan scene 1 badge = %+v", badge)
	}
	if badge := findBadge(planned[2].ScenePlay.Overlays); badge == nil || !badge.Visible || badge.Arguments["text"] != "after-s2" {
		test.Fatalf("Plan scene 2 badge = %+v", badge)
	}
	if _, kept := planned[1].ScenePlay.KeptLayers["main"]; !kept {
		test.Fatalf("Plan scene 1 missing KeptLayers[main]")
	}
	if _, kept := planned[2].ScenePlay.KeptLayers["main"]; !kept {
		test.Fatalf("Plan scene 2 missing KeptLayers[main]")
	}

	anchorRange, err := script.ParseRange("s1..end")
	if err != nil {
		test.Fatal(err)
	}
	plannedAnchors, err := PlanRange(ctx, &anchorRange)
	if err != nil {
		test.Fatal(err)
	}
	if badge := findBadge(plannedAnchors.Scenes[2].ScenePlay.Overlays); badge == nil || badge.Arguments["text"] != "after-s2" {
		test.Fatalf("planAnchorRange scene 2 badge = %+v", badge)
	}

	timeRange, err := script.ParseRange("0s..end")
	if err != nil {
		test.Fatal(err)
	}
	plannedTimes, err := PlanRange(ctx, &timeRange)
	if err != nil {
		test.Fatal(err)
	}
	if badge := findBadge(plannedTimes.Scenes[2].ScenePlay.Overlays); badge == nil || badge.Arguments["text"] != "after-s2" {
		test.Fatalf("planTimeRange scene 2 badge = %+v", badge)
	}

	liveRangeChoice, err := script.ParseRange("here..end")
	if err != nil {
		test.Fatal(err)
	}
	plannedLive, err := PlanLiveRange(loaded, planned, ResolvedPoint{SceneIndex: 0, FromLive: true}, liveRangeChoice)
	if err != nil {
		test.Fatal(err)
	}
	if badge := findBadge(plannedLive.Scenes[2].ScenePlay.Overlays); badge == nil || badge.Arguments["text"] != "after-s2" {
		test.Fatalf("PlanLiveRange scene 2 badge = %+v", badge)
	}
}

func TestLocatePointAndTimeRangesHandleZeroLengthScenesAndEarlyOffsets(test *testing.T) {
	ctx, loaded := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b]}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: card
      layers: [{name: main, template: slide, args: {title: Card}, state: a}]
      steps:
        - layer: {name: main, state: b}
        - anchor: flash
    - id: talk
      layers: [{name: main, template: slide, args: {title: Talk}, state: a}]
      steps:
        - say: "Talking now."
    - id: instant
      layers: [{name: main, template: slide, args: {title: Instant}, state: a}]
      steps:
        - anchor: snap
    - id: finale
      layers: [{name: main, template: slide, args: {title: Finale}, state: a}]
      steps:
        - say: "Done."
`, speech.Silent{})

	allScenes, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	locatedCard, err := LocatePoint(allScenes, script.Point{HasAnchor: true, Anchor: "card"})
	if err != nil || locatedCard.SceneIndex != 0 {
		test.Fatalf("LocatePoint(card) = %+v, err=%v; want scene 0", locatedCard, err)
	}
	locatedFlash, err := LocatePoint(allScenes, script.Point{HasAnchor: true, Anchor: "flash"})
	if err != nil || locatedFlash.SceneIndex != 0 || locatedFlash.Position != (Position{Stretch: 0, Step: 1}) {
		test.Fatalf("LocatePoint(flash) = %+v, err=%v; want scene 0 step 1", locatedFlash, err)
	}
	locatedSnap, err := LocatePoint(allScenes, script.Point{HasAnchor: true, Anchor: "snap"})
	if err != nil || locatedSnap.SceneIndex != 2 {
		test.Fatalf("LocatePoint(snap) = %+v, err=%v; want scene 2", locatedSnap, err)
	}
	locatedZeroTime, err := LocatePoint(allScenes, script.Point{Offset: 0})
	if err != nil || locatedZeroTime.SceneIndex != 0 {
		test.Fatalf("LocatePoint(0s) = %+v, err=%v; want scene 0", locatedZeroTime, err)
	}

	fullTimeRange, err := script.ParseRange("0s..end")
	if err != nil {
		test.Fatal(err)
	}
	plannedTime, err := PlanRange(ctx, &fullTimeRange)
	if err != nil {
		test.Fatal(err)
	}
	if len(plannedTime.Scenes) != 4 {
		test.Fatalf("planTimeRange 0s..end included %d scenes, want all 4 including 0-length scenes", len(plannedTime.Scenes))
	}

	liveChoice, err := script.ParseRange("here..end")
	if err != nil {
		test.Fatal(err)
	}
	plannedLive, err := PlanLiveRange(loaded, allScenes, ResolvedPoint{SceneIndex: 0, FromLive: true}, liveChoice)
	if err != nil {
		test.Fatal(err)
	}
	if len(plannedLive.Scenes) != 4 {
		test.Fatalf("PlanLiveRange here..end included %d scenes, want all 4 including 0-length scenes", len(plannedLive.Scenes))
	}

	earlyStretchScene := ScenePlay{
		Stretches: []Stretch{{
			Length: time.Second,
			Steps:  []StepPlay{{At: 100 * time.Millisecond, Speaks: true}},
		}},
	}
	pos, rem := locateTimeInScene(earlyStretchScene, 20*time.Millisecond)
	if pos != (Position{Stretch: 0, Step: 0}) || rem < 0 {
		test.Fatalf("locateTimeInScene returned pos=%+v rem=%s, want non-negative rem", pos, rem)
	}
}

func TestParallelBranchLongerThanFinalSayExtendsStretchLength(test *testing.T) {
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
`, speech.Silent{})

	planned, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	stretch := planned[0].ScenePlay.Stretches[0]
	if stretch.Length < 5*time.Second {
		test.Fatalf("stretch.Length = %s, want at least 5s for longer parallel branch", stretch.Length)
	}
}

func TestSlicedSceneBeforeExitOmitsExitAnchoredTracks(test *testing.T) {
	ctx, _ := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
sounds:
  swell: {description: riser, duration: 1s}
  music: {description: bed, duration: 5s, loop: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: s1
      layers: [{name: main, template: slide, args: {title: One}}]
      audio:
        bed: {sound: music, volume: 0.3}
        riser: {sound: swell, volume: 0.6, end: exit}
      steps:
        - say: "First part."
        - anchor: cut
        - say: "Second part."
`, speech.Silent{})

	chosen, err := script.ParseRange("start..cut")
	if err != nil {
		test.Fatal(err)
	}
	planned, err := PlanRange(ctx, &chosen)
	if err != nil {
		test.Fatal(err)
	}
	if planned.Scenes[0].TrackByName("riser") != nil {
		test.Fatalf("expected EndExit riser to be omitted when scene is sliced before exit")
	}
	if planned.Scenes[0].TrackByName("bed") == nil {
		test.Fatalf("expected non-exit bed track to remain")
	}
}

func TestPlanRangeRejectsHereAnchor(test *testing.T) {
	ctx, _ := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: s1
      layers: [{name: main, template: slide, args: {title: One}}]
      steps: [{say: "One."}]
`, speech.Silent{})

	for _, text := range []string{"here..end", "here..+1s"} {
		chosen, err := script.ParseRange(text)
		if err != nil {
			test.Fatal(err)
		}
		if _, err := PlanRange(ctx, &chosen); err == nil {
			test.Errorf("PlanRange(%q) succeeded, want error rejecting live here range", text)
		}
	}
}

func TestPlanLiveRangeWithNegativeOffsetDisablesFromLiveAndBuildsHurryScenes(test *testing.T) {
	ctx, loaded := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  window: {jsx: mfs/window.tsx}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: s1
      layers:
        - name: app
          browser: {url: "http://localhost:8080"}
      steps:
        - say: "First browser scene."
    - id: s2
      layers:
        - keep: app
      steps:
        - say: "Second browser scene."
    - id: s3
      layers:
        - keep: app
      steps:
        - say: "Third browser scene."
`, speech.Silent{})

	allScenes, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	chosen, err := script.ParseRange("here-500ms..end")
	if err != nil {
		test.Fatal(err)
	}
	rewound, err := PlanLiveRange(loaded, allScenes, ResolvedPoint{SceneIndex: 2, Offset: -500 * time.Millisecond, FromLive: true}, chosen)
	if err != nil {
		test.Fatal(err)
	}
	if rewound.Scenes[0].ScenePlay.FromLive {
		test.Fatalf("expected FromLive=false for negative offset live range")
	}
	if len(rewound.HurryScenes) == 0 || rewound.HurryScenes[0].SceneIndex != 0 {
		test.Fatalf("expected HurryScenes to include scene 0, got %+v", rewound.HurryScenes)
	}

	directChoice, err := script.ParseRange("here..end")
	if err != nil {
		test.Fatal(err)
	}
	direct, err := PlanLiveRange(loaded, allScenes, ResolvedPoint{SceneIndex: 2, Offset: 0, FromLive: true}, directChoice)
	if err != nil {
		test.Fatal(err)
	}
	if !direct.Scenes[0].ScenePlay.FromLive {
		test.Fatalf("expected FromLive=true for direct live range with zero offset")
	}
	if len(direct.HurryScenes) != 0 {
		test.Fatalf("expected no HurryScenes when FromLive=true, got %+v", direct.HurryScenes)
	}
}

func TestPlaceCuesKeepsTrailingSoundMarkOnCompletedStretchAndDropsAtTruncatedCutoff(test *testing.T) {
	dingClip := sound.Clip{Audio: []byte("ding"), Format: "wav"}
	voiceClip := sound.Clip{Audio: []byte("voice"), Format: "wav"}

	completed := PlannedScene{
		ScenePlay: ScenePlay{
			Stretches: []Stretch{{Length: time.Second}},
		},
		Heard: []Heard{{
			Voice: Cue{Clip: voiceClip, Volume: 1},
			Sounds: []PlacedCue{
				{Cue: Cue{Clip: dingClip, Volume: 0.8}, At: time.Second},
				{Cue: Cue{Clip: dingClip, Volume: 0.5}, At: 1100 * time.Millisecond},
			},
		}},
	}
	completedCues := completed.placeCues(Played{
		StretchStarts: map[int]time.Duration{0: 0},
		StretchEnds:   map[int]time.Duration{0: time.Second},
	})
	if len(completedCues) != 2 {
		test.Fatalf("completed cues = %+v, want voice + trailing sound mark (excluding mark past end)", completedCues)
	}
	if completedCues[1].At != time.Second || completedCues[1].Volume != 0.8 {
		test.Fatalf("trailing sound cue = %+v, want At=1s Volume=0.8", completedCues[1])
	}

	ctx, _ := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
sounds:
  ding: {description: ding, duration: 500ms}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: s1
      layers: [{name: main, template: slide, args: {title: One}}]
      steps:
        - say: "Done! <ding>"
`, speech.Silent{})
	plannedScenes, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	stretchLength := plannedScenes[0].ScenePlay.Stretches[0].Length
	scriptCues := plannedScenes[0].placeCues(Played{
		StretchStarts: map[int]time.Duration{0: 0},
		StretchEnds:   map[int]time.Duration{0: stretchLength},
	})
	if len(scriptCues) != 2 || scriptCues[1].At != stretchLength {
		test.Fatalf("planned trailing mark cues = %+v, want voice + ding at %s", scriptCues, stretchLength)
	}

	cutoffPosition := Position{Stretch: 0, Step: 1}
	truncated := PlannedScene{
		ScenePlay: ScenePlay{
			Stretches: []Stretch{{Length: time.Second}},
			To:        &cutoffPosition,
		},
		Heard: []Heard{{
			Voice: Cue{Clip: voiceClip, Volume: 1},
			Sounds: []PlacedCue{
				{Cue: Cue{Clip: dingClip, Volume: 0.4}, At: 400 * time.Millisecond},
				{Cue: Cue{Clip: dingClip, Volume: 0.8}, At: time.Second},
			},
		}},
	}
	truncatedCues := truncated.placeCues(Played{
		StretchStarts: map[int]time.Duration{0: 0},
		StretchEnds:   map[int]time.Duration{0: time.Second},
	})
	if len(truncatedCues) != 2 {
		test.Fatalf("truncated cues = %+v, want voice + pre-cutoff mark only", truncatedCues)
	}
	if truncatedCues[1].At != 400*time.Millisecond {
		test.Fatalf("kept sound mark = %+v, want At=400ms", truncatedCues[1])
	}
}

func TestPlanAnchorRangeSkipsSynthesisForExcludedToSceneAndExcludedToStretch(test *testing.T) {
	voice := &_CountingVoice{}
	soundSpy := &_CountingSound{}
	ctx, _ := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
sounds:
  keepDing: {description: keep-ding, duration: 500ms}
  skipTrack: {description: skip-track, duration: 2s, loop: true}
  skipDing: {description: skip-ding, duration: 500ms}
  skipClick: {description: skip-click, duration: 500ms}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: s1
      layers: [{name: main, template: slide, args: {title: One}}]
      steps:
        - say: "Scene one spoken. <keepDing>"
        - wait: 200ms
        - anchor: stopStretch
        - play: skipClick
        - say: "Excluded stretch narration. <skipDing>"
    - id: s2
      layers: [{name: main, template: slide, args: {title: Two}}]
      audio:
        bed: {sound: skipTrack, volume: 0.3}
      steps:
        - anchor: topOfS2
        - play: skipClick
        - say: "Excluded scene two narration. <skipDing>"
`, voice)
	ctx = ioc.WithOverride(ctx, ioc.As[sound.Synthesizer](soundSpy))

	chosenSceneCutoff, err := script.ParseRange("s1..topOfS2")
	if err != nil {
		test.Fatal(err)
	}
	plannedSceneCutoff, err := PlanRange(ctx, &chosenSceneCutoff)
	if err != nil {
		test.Fatal(err)
	}
	if len(plannedSceneCutoff.Scenes) != 1 || plannedSceneCutoff.Scenes[0].SceneIndex != 0 {
		test.Fatalf("planned scenes = %+v, want only scene 0", plannedSceneCutoff.Scenes)
	}
	for _, called := range voice.calls {
		if strings.Contains(called, "Excluded scene two") {
			test.Fatalf("synthesized voice for excluded toScene: %q", voice.calls)
		}
	}
	for _, called := range soundSpy.calls {
		if called == "skip-track" {
			test.Fatalf("synthesized track sound for excluded toScene: %q", soundSpy.calls)
		}
	}

	voice.calls = nil
	soundSpy.calls = nil
	chosenStretchCutoff, err := script.ParseRange("start..stopStretch")
	if err != nil {
		test.Fatal(err)
	}
	plannedStretchCutoff, err := PlanRange(ctx, &chosenStretchCutoff)
	if err != nil {
		test.Fatal(err)
	}
	if len(plannedStretchCutoff.Scenes) != 1 {
		test.Fatalf("planned scenes = %d, want 1", len(plannedStretchCutoff.Scenes))
	}
	expectedTo := Position{Stretch: 2, Step: 0}
	if plannedStretchCutoff.Scenes[0].ScenePlay.To == nil || *plannedStretchCutoff.Scenes[0].ScenePlay.To != expectedTo {
		test.Fatalf("To = %+v, want %+v", plannedStretchCutoff.Scenes[0].ScenePlay.To, expectedTo)
	}
	if len(voice.calls) != 1 || voice.calls[0] != "Scene one spoken." {
		test.Fatalf("voice calls = %q, want only [Scene one spoken.]", voice.calls)
	}
	if len(soundSpy.calls) != 1 || soundSpy.calls[0] != "keep-ding" {
		test.Fatalf("sound calls = %q, want only [keep-ding]", soundSpy.calls)
	}

	voice.calls = nil
	soundSpy.calls = nil
	emptySameScene, err := script.ParseRange("s2..topOfS2")
	if err != nil {
		test.Fatal(err)
	}
	if _, err := PlanRange(ctx, &emptySameScene); err == nil {
		test.Fatalf("expected empty range error for s2..topOfS2")
	}
	if len(voice.calls) != 0 || len(soundSpy.calls) != 0 {
		test.Fatalf("expected zero synthesis calls on empty range, got voice=%q sounds=%q", voice.calls, soundSpy.calls)
	}
}

func TestLocateTimeInSceneAndRangesExcludeStepsAtExactUpperBound(test *testing.T) {
	synthetic := ScenePlay{
		Stretches: []Stretch{
			{
				Length: 2 * time.Second,
				Steps: []StepPlay{
					{At: 0, Speaks: true},
					{At: time.Second, Instant: true},
					{At: time.Second, Instant: true},
					{At: time.Second, Speaks: true},
				},
			},
			{
				Length: 0,
				Steps:  []StepPlay{{At: 0, Instant: true}},
			},
			{
				Length: time.Second,
				Steps: []StepPlay{
					{At: 0, Instant: true},
					{At: 0, Speaks: true},
				},
			},
		},
	}

	position, remainder := locateTimeInScene(synthetic, 0)
	if position != (Position{}) || remainder != 0 {
		test.Fatalf("at 0: got %+v %s, want {0 0} 0", position, remainder)
	}

	position, remainder = locateTimeInScene(synthetic, time.Second)
	if position != (Position{Stretch: 0, Step: 1}) || remainder != 0 {
		test.Fatalf("at exact instant cluster (1s): got %+v %s, want {0 1} 0", position, remainder)
	}

	position, remainder = locateTimeInScene(synthetic, 1500*time.Millisecond)
	if position != (Position{Stretch: 0, Step: 3}) || remainder != 500*time.Millisecond {
		test.Fatalf("at mid-say (1.5s): got %+v %s, want {0 3} 500ms", position, remainder)
	}

	position, remainder = locateTimeInScene(synthetic, 2*time.Second)
	if position != (Position{Stretch: 1, Step: 0}) || remainder != 0 {
		test.Fatalf("at zero-length stretch boundary (2s): got %+v %s, want {1 0} 0", position, remainder)
	}

	position, remainder = locateTimeInScene(synthetic, 5*time.Second)
	if position != synthetic.End() || remainder != 0 {
		test.Fatalf("at >= sceneLength (5s): got %+v %s, want End() 0", position, remainder)
	}

	ctx, loaded := loadFilmContext(test, `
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
      layers: [{name: main, template: slide, args: {title: Hi}, state: a}]
      steps:
        - say: "First line."
        - anchor: mid
        - layer: {name: main, state: b}
        - play: click:0.5
        - say: "Second line."
`, speech.Silent{})

	allScenes, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}

	timeChoice, err := script.ParseRange("0s..mid")
	if err != nil {
		test.Fatal(err)
	}
	plannedTime, err := PlanRange(ctx, &timeChoice)
	if err != nil {
		test.Fatal(err)
	}
	timePlay := plannedTime.Scenes[0].ScenePlay
	if timePlay.To == nil || *timePlay.To != (Position{Stretch: 0, Step: 1}) || timePlay.ToOffset == nil || *timePlay.ToOffset != 0 {
		test.Fatalf("planTimeRange 0s..mid To=%+v ToOffset=%v, want {0 1} 0", timePlay.To, timePlay.ToOffset)
	}

	liveChoice, err := script.ParseRange("here..mid")
	if err != nil {
		test.Fatal(err)
	}
	plannedLive, err := PlanLiveRange(loaded, allScenes, ResolvedPoint{SceneIndex: 0, FromLive: true}, liveChoice)
	if err != nil {
		test.Fatal(err)
	}
	livePlay := plannedLive.Scenes[0].ScenePlay
	if livePlay.To == nil || *livePlay.To != (Position{Stretch: 0, Step: 1}) || livePlay.ToOffset == nil || *livePlay.ToOffset != 0 {
		test.Fatalf("PlanLiveRange here..mid To=%+v ToOffset=%v, want {0 1} 0", livePlay.To, livePlay.ToOffset)
	}

	pastMidChoice, err := script.ParseRange("0s..mid+100ms")
	if err != nil {
		test.Fatal(err)
	}
	plannedPastMid, err := PlanRange(ctx, &pastMidChoice)
	if err != nil {
		test.Fatal(err)
	}
	pastPlay := plannedPastMid.Scenes[0].ScenePlay
	if pastPlay.To == nil || *pastPlay.To != (Position{Stretch: 0, Step: 4}) || pastPlay.ToOffset == nil || *pastPlay.ToOffset != 100*time.Millisecond {
		test.Fatalf("planTimeRange 0s..mid+100ms To=%+v ToOffset=%v, want {0 4} 100ms", pastPlay.To, pastPlay.ToOffset)
	}
}

func TestParallelBranchExtensionAdvancesTrailingAnchorAndInstantStepTimes(test *testing.T) {
	ctx, _ := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b]}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: demo
      layers:
        - name: main
          template: slide
          args: {title: Hi}
          state: a
      steps:
        - parallel:
            - say: "Hi."
            - layer: {name: main, state: b, over: 2s}
        - anchor: after_anim
        - layer: {name: main, state: a}
`, speech.Silent{})

	planned, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	if len(planned[0].ScenePlay.Stretches) != 1 {
		test.Fatalf("stretches = %d, want 1", len(planned[0].ScenePlay.Stretches))
	}
	stretch := planned[0].ScenePlay.Stretches[0]
	if stretch.Length != 2*time.Second {
		test.Fatalf("stretch.Length = %s, want 2s", stretch.Length)
	}
	if len(stretch.Steps) != 3 {
		test.Fatalf("steps = %d, want 3", len(stretch.Steps))
	}
	if stretch.Steps[1].At != 2*time.Second {
		test.Fatalf("Steps[1].At = %s, want 2s", stretch.Steps[1].At)
	}
	if stretch.Steps[2].At != 2*time.Second {
		test.Fatalf("Steps[2].At = %s, want 2s", stretch.Steps[2].At)
	}
	if len(planned[0].Anchors) != 1 || planned[0].Anchors[0].Name != "after_anim" || planned[0].Anchors[0].At != 2*time.Second {
		test.Fatalf("anchors = %+v, want after_anim at 2s", planned[0].Anchors)
	}
	position, offset := locateTimeInScene(planned[0].ScenePlay, time.Second)
	if position != (Position{Stretch: 0, Step: 0}) || offset != time.Second {
		test.Fatalf("locateTimeInScene(1s) = %+v, %s; want {0 0}, 1s", position, offset)
	}
}

func TestPlanTimeRangeStartIncludesInstantClusterAndZeroLengthStretch(test *testing.T) {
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
      layers: [{name: main, template: slide, args: {title: Hi}, state: a}]
      steps:
        - say: "First line."
        - anchor: mid
        - layer: {name: main, state: b}
        - play: click:0.5
        - say: "Second line."
`, speech.Silent{})

	allScenes, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	midAt := allScenes[0].Anchors[0].At

	relativeChoice, err := script.ParseRange("mid..+500ms")
	if err != nil {
		test.Fatal(err)
	}
	plannedRelative, err := PlanRange(ctx, &relativeChoice)
	if err != nil {
		test.Fatal(err)
	}
	relativePlay := plannedRelative.Scenes[0].ScenePlay
	if relativePlay.From != (Position{Stretch: 0, Step: 1}) || relativePlay.FromOffset != 0 {
		test.Fatalf("mid..+500ms From=%+v FromOffset=%s, want {0 1} 0", relativePlay.From, relativePlay.FromOffset)
	}

	explicitChoice, err := script.ParseRange(midAt.String() + "..end")
	if err != nil {
		test.Fatal(err)
	}
	plannedExplicit, err := PlanRange(ctx, &explicitChoice)
	if err != nil {
		test.Fatal(err)
	}
	explicitPlay := plannedExplicit.Scenes[0].ScenePlay
	if explicitPlay.From != (Position{Stretch: 0, Step: 1}) || explicitPlay.FromOffset != 0 {
		test.Fatalf("midAt..end From=%+v FromOffset=%s, want {0 1} 0", explicitPlay.From, explicitPlay.FromOffset)
	}

	zeroStretchCtx, _ := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
sounds:
  click: {description: click, duration: 500ms}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: beats
      layers: [{name: main, template: slide, args: {title: Beats}}]
      steps:
        - wait: 1s
        - anchor: cue
        - play: click:0.5
        - wait: 1s
`, speech.Silent{})

	firstHalfChoice, err := script.ParseRange("0s..1s")
	if err != nil {
		test.Fatal(err)
	}
	plannedFirstHalf, err := PlanRange(zeroStretchCtx, &firstHalfChoice)
	if err != nil {
		test.Fatal(err)
	}
	firstHalfPlay := plannedFirstHalf.Scenes[0].ScenePlay
	if firstHalfPlay.To == nil || *firstHalfPlay.To != (Position{Stretch: 1, Step: 0}) || firstHalfPlay.ToOffset == nil || *firstHalfPlay.ToOffset != 0 {
		test.Fatalf("0s..1s To=%+v ToOffset=%v, want {1 0} 0", firstHalfPlay.To, firstHalfPlay.ToOffset)
	}

	secondHalfChoice, err := script.ParseRange("1s..2s")
	if err != nil {
		test.Fatal(err)
	}
	plannedSecondHalf, err := PlanRange(zeroStretchCtx, &secondHalfChoice)
	if err != nil {
		test.Fatal(err)
	}
	secondHalfPlay := plannedSecondHalf.Scenes[0].ScenePlay
	if secondHalfPlay.From != (Position{Stretch: 1, Step: 0}) || secondHalfPlay.FromOffset != 0 {
		test.Fatalf("1s..2s From=%+v FromOffset=%s, want {1 0} 0", secondHalfPlay.From, secondHalfPlay.FromOffset)
	}
}

func TestReadParallelRejectsMultipleSpeakingBranches(test *testing.T) {
	baseCtx, baseLoaded := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: s1
      layers: [{name: main, template: slide, args: {title: One}}]
      steps:
        - wait: 1s
`, speech.Silent{})
	loaded := baseLoaded
	scene := loaded.Moviefilm.Scenes[0]
	scene.Steps = []script.Step{{Parallel: []script.Branch{
		{Steps: []script.Step{{Say: &script.SayStep{Text: "One."}}}},
		{Steps: []script.Step{{Say: &script.SayStep{Text: "Two."}}}},
	}}}
	loaded.Moviefilm.Scenes = []script.Scene{scene}
	ctx := ioc.WithOverride(baseCtx, loaded)
	if _, err := Plan(ctx); err == nil {
		test.Fatalf("Plan succeeded for multiple speaking branches, want error")
	}
}

type _ScaledVoice struct {
	perCharacter time.Duration
	calls        *[]string
}

func (voice _ScaledVoice) SynthesizeVoice(_ context.Context, _ script.Voice, text string) (speech.Spoken, error) {
	if voice.calls != nil {
		*voice.calls = append(*voice.calls, text)
	}
	runes := []rune(text)
	starts := make([]time.Duration, len(runes))
	for index := range runes {
		starts[index] = time.Duration(index) * voice.perCharacter
	}
	length := time.Duration(len(runes)) * voice.perCharacter
	return speech.Spoken{
		Clip:            sound.Clip{Audio: []byte("fake")},
		Length:          length,
		CharacterStarts: starts,
	}, nil
}

func TestParallelMultiStepSpeakingBranchKeepsFlatStretchesAndPreservesOptimisticJoining(test *testing.T) {
	var ttsCalls []string
	ctx, _ := loadFilmContext(test, `
voices:
  narrator: {provider: silent, model: none, id: none, default: true}
sounds:
  bang: {description: bang, duration: 500ms}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b, c]}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: joined
      layers: [{name: main, template: slide, args: {title: One}, state: a}]
      steps:
        - parallel:
            - say: "First <@x> line."
            - steps:
                - wait: {cue: x}
                - layer: {name: main, state: b}
        - parallel:
            - say: "Second <@x> line."
            - steps:
                - wait: {cue: x}
                - layer: {name: main, state: c}
    - id: multi
      layers: [{name: main, template: slide, args: {title: Two}}]
      steps:
        - parallel:
            - steps:
                - say: "First <@a> part."
                - wait: 400ms
                - say: "Watch <bang:wait> and <@b> done."
            - steps:
                - wait: {cue: a}
                - layer: {name: main, state: b, until: b}
`, _ScaledVoice{perCharacter: 50 * time.Millisecond, calls: &ttsCalls})

	planned, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}

	joinedScene := planned[0]
	if len(joinedScene.ScenePlay.Stretches) != 1 || len(joinedScene.Heard) != 1 {
		test.Fatalf("adjacent single-say cue parallels produced %d stretches / %d heard, want 1/1 (optimistic join)", len(joinedScene.ScenePlay.Stretches), len(joinedScene.Heard))
	}
	if len(joinedScene.ScenePlay.Stretches[0].Steps) != 2 {
		test.Fatalf("joined stretch steps = %d, want 2", len(joinedScene.ScenePlay.Stretches[0].Steps))
	}
	step0 := joinedScene.ScenePlay.Stretches[0].Steps[0]
	step1 := joinedScene.ScenePlay.Stretches[0].Steps[1]
	if step0.Parallel == nil || step1.Parallel == nil {
		test.Fatalf("expected ParallelPlan on both joined steps")
	}
	if step0.Parallel.JoinAt != (Position{Stretch: 0, Step: 1}) {
		test.Fatalf("step0 JoinAt = %+v, want {0 1}", step0.Parallel.JoinAt)
	}
	if step1.Parallel.JoinAt != (Position{Stretch: 0, Step: 2}) {
		test.Fatalf("step1 JoinAt = %+v, want {0 2}", step1.Parallel.JoinAt)
	}
	if len(ttsCalls) == 0 || strings.Contains(ttsCalls[0], "<@") {
		test.Fatalf("TTS calls leaked cue marker: %q", ttsCalls)
	}

	multiScene := planned[1]
	if len(multiScene.ScenePlay.Stretches) != 4 || len(multiScene.Heard) != 4 {
		test.Fatalf("multi-stretch parallel stretches/heard = %d/%d, want 4/4", len(multiScene.ScenePlay.Stretches), len(multiScene.Heard))
	}
	launch := multiScene.ScenePlay.Stretches[0].Steps[0]
	if launch.Parallel == nil {
		test.Fatalf("expected ParallelPlan on multi-stretch launch step")
	}
	if launch.Parallel.JoinAt != (Position{Stretch: 3, Step: 1}) {
		test.Fatalf("multi-stretch JoinAt = %+v, want {3 1}", launch.Parallel.JoinAt)
	}
	cueA := launch.Parallel.Cues["a"]
	cueB := launch.Parallel.Cues["b"]
	wantA := 5 * 50 * time.Millisecond
	firstLen := time.Duration(len("First part.")) * 50 * time.Millisecond
	watchLen := time.Duration(len("Watch")) * 50 * time.Millisecond
	wantB := firstLen + 400*time.Millisecond + watchLen + 500*time.Millisecond + 3*50*time.Millisecond
	if cueA.At != wantA || !cueA.Static {
		test.Fatalf("cue a = %+v, want At=%s Static=true", cueA, wantA)
	}
	if cueB.At != wantB || !cueB.Static {
		test.Fatalf("cue b = %+v, want At=%s Static=true", cueB, wantB)
	}
	branchSteps := launch.Branches[0].Steps
	if got := time.Duration(branchSteps[0].ResolvedWait().Duration); got != wantA || !branchSteps[0].ResolvedWait().BoundCue() {
		test.Fatalf("wait cue a duration = %s (bound=%v), want %s", got, branchSteps[0].ResolvedWait().BoundCue(), wantA)
	}
	if got := time.Duration(branchSteps[1].Layer.Over); got != wantB-wantA || branchSteps[1].Layer.Until != "" {
		test.Fatalf("layer until b over = %s (until=%q), want %s", got, branchSteps[1].Layer.Until, wantB-wantA)
	}
}

func TestSpeechCuesRetimeAutomaticallyOnRevoicingAndRejectOverruns(test *testing.T) {
	scriptBody := `
voices:
  narrator: {provider: silent, model: none, id: none, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b, c]}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers: [{name: main, template: slide, args: {title: One}}]
      steps:
        - parallel:
            - say: "Alpha <@a> beta <@b> gamma <@c>."
            - steps:
                - wait: {cue: a}
                - layer: {name: main, state: b, until: b}
                - layer: {name: main, state: c, until: c}
`
	fastCtx, _ := loadFilmContext(test, scriptBody, _ScaledVoice{perCharacter: 40 * time.Millisecond})
	slowCtx, _ := loadFilmContext(test, scriptBody, _ScaledVoice{perCharacter: 80 * time.Millisecond})

	fastPlanned, err := Plan(fastCtx)
	if err != nil {
		test.Fatal(err)
	}
	slowPlanned, err := Plan(slowCtx)
	if err != nil {
		test.Fatal(err)
	}

	fastBranch := fastPlanned[0].ScenePlay.Stretches[0].Steps[0].Branches[0].Steps
	slowBranch := slowPlanned[0].ScenePlay.Stretches[0].Steps[0].Branches[0].Steps
	if time.Duration(slowBranch[0].ResolvedWait().Duration) != 2*time.Duration(fastBranch[0].ResolvedWait().Duration) {
		test.Fatalf("wait cue a did not scale 2x: fast=%s slow=%s", time.Duration(fastBranch[0].ResolvedWait().Duration), time.Duration(slowBranch[0].ResolvedWait().Duration))
	}
	if time.Duration(slowBranch[1].Layer.Over) != 2*time.Duration(fastBranch[1].Layer.Over) {
		test.Fatalf("layer until b did not scale 2x: fast=%s slow=%s", time.Duration(fastBranch[1].Layer.Over), time.Duration(slowBranch[1].Layer.Over))
	}
	if time.Duration(slowBranch[2].Layer.Over) != 2*time.Duration(fastBranch[2].Layer.Over) {
		test.Fatalf("layer until c did not scale 2x: fast=%s slow=%s", time.Duration(fastBranch[2].Layer.Over), time.Duration(slowBranch[2].Layer.Over))
	}

	waitOverrunCtx, _ := loadFilmContext(test, `
voices:
  narrator: {provider: silent, model: none, id: none, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers: [{name: main, template: slide, args: {title: One}}]
      steps:
        - parallel:
            - say: "Hi <@early> there."
            - steps:
                - wait: 2s
                - wait: {cue: early}
`, _ScaledVoice{perCharacter: 50 * time.Millisecond})
	if _, err := Plan(waitOverrunCtx); err == nil || !strings.Contains(err.Error(), `cue "early"`) {
		test.Fatalf("static wait overrun err = %v, want cue early error", err)
	}

	untilOverrunCtx, _ := loadFilmContext(test, `
voices:
  narrator: {provider: silent, model: none, id: none, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b]}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers: [{name: main, template: slide, args: {title: One}}]
      steps:
        - parallel:
            - say: "Hi <@early> there."
            - steps:
                - wait: 2s
                - layer: {name: main, state: b, until: early}
`, _ScaledVoice{perCharacter: 50 * time.Millisecond})
	if _, err := Plan(untilOverrunCtx); err == nil || !strings.Contains(err.Error(), `cue "early"`) {
		test.Fatalf("static until overrun err = %v, want cue early error", err)
	}

	dynamicSpeakingUntilCtx, _ := loadFilmContext(test, `
voices:
  narrator: {provider: silent, model: none, id: none, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b]}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers:
        - name: main
          template: slide
          args: {title: One}
        - name: app
          browser: {url: "http://localhost:8080"}
      steps:
        - parallel:
            - steps:
                - wait: {ready: "#loaded"}
                - say: "Now <@after> ready."
            - layer: {name: main, state: b, until: after}
`, _ScaledVoice{perCharacter: 50 * time.Millisecond})
	if _, err := Plan(dynamicSpeakingUntilCtx); err == nil || !strings.Contains(err.Error(), "dynamic ready") {
		test.Fatalf("until after dynamic speaking ready err = %v, want dynamic ready error", err)
	}

	dynamicSiblingCtx, _ := loadFilmContext(test, `
voices:
  narrator: {provider: silent, model: none, id: none, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b]}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers:
        - name: main
          template: slide
          args: {title: One}
        - name: app
          browser: {url: "http://localhost:8080"}
      steps:
        - parallel:
            - say: "Wait <@a> then <@b> finish."
            - steps:
                - wait: {ready: "#loaded"}
                - wait: {cue: a}
                - layer: {name: main, state: b, until: b}
`, _ScaledVoice{perCharacter: 50 * time.Millisecond})
	dynamicPlanned, err := Plan(dynamicSiblingCtx)
	if err != nil {
		test.Fatalf("dynamic sibling cue wait/until failed: %v", err)
	}
	dynSteps := dynamicPlanned[0].ScenePlay.Stretches[0].Steps[0].Branches[0].Steps
	if dynSteps[1].ResolvedWait().Cue != "a" || dynSteps[1].ResolvedWait().BoundCue() {
		test.Fatalf("post-ready wait cue should stay unbound dynamic: %+v", dynSteps[1].ResolvedWait())
	}
	if dynSteps[2].Layer.Until != "b" || dynSteps[2].Layer.Over != 0 {
		test.Fatalf("post-ready layer until should stay runtime-resolved: %+v", dynSteps[2].Layer)
	}
}

func TestSpeechCuesRangeSlicingAndWebVttStripCueMarkers(test *testing.T) {
	ctx, _ := loadFilmContext(test, `
voices:
  narrator: {provider: silent, model: none, id: none, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b]}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  captions: {burn: false, file: true}
  scenes:
    - id: one
      layers: [{name: main, template: slide, args: {title: One}}]
      steps:
        - anchor: before_parallel
        - parallel:
            - steps:
                - say: "First <@a> stretch."
                - wait: 400ms
                - say: "Second <@b> stretch."
            - steps:
                - wait: {cue: a}
                - layer: {name: main, state: b, until: b}
        - anchor: after_parallel
        - say: "After."
`, _ScaledVoice{perCharacter: 50 * time.Millisecond})

	planned, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}
	scenePlay := planned[0].ScenePlay
	for _, stretch := range scenePlay.Stretches {
		for _, stepPlay := range stretch.Steps {
			if strings.Contains(stepPlay.Caption, "<@") {
				test.Fatalf("caption leaked cue marker: %q", stepPlay.Caption)
			}
		}
	}
	total := scenePlay.TotalLength()
	played := Played{
		StretchStarts: map[int]time.Duration{},
		StretchEnds:   map[int]time.Duration{},
		Length:        total,
	}
	var cursor time.Duration
	for index, stretch := range scenePlay.Stretches {
		played.StretchStarts[index] = cursor
		played.StretchEnds[index] = cursor + stretch.Length
		cursor += stretch.Length + stretch.Linger
	}
	assembly := Assembly{Chunks: []Chunk{{Length: total}}}
	vtt := writeWebVtt(assembly.captionCues(planned, []Played{played}))
	if strings.Contains(vtt, "<@") || !strings.Contains(vtt, "First stretch.") || !strings.Contains(vtt, "Second stretch.") {
		test.Fatalf("unexpected WebVTT output:\n%s", vtt)
	}

	midRange, err := script.ParseRange("900ms..1.6s")
	if err != nil {
		test.Fatal(err)
	}
	sliced, err := PlanRange(ctx, &midRange)
	if err != nil {
		test.Fatal(err)
	}
	if len(sliced.Scenes) != 1 || sliced.Scenes[0].ScenePlay.From.Stretch < 1 {
		test.Fatalf("mid-parallel time slice From = %+v, want Stretch >= 1", sliced.Scenes[0].ScenePlay.From)
	}

	afterRange, err := script.ParseRange("after_parallel..end")
	if err != nil {
		test.Fatal(err)
	}
	afterSliced, err := PlanRange(ctx, &afterRange)
	if err != nil {
		test.Fatal(err)
	}
	if len(afterSliced.Scenes) != 1 || afterSliced.Scenes[0].ScenePlay.From.Stretch != 4 {
		test.Fatalf("after_parallel slice From = %+v, want Stretch == 4", afterSliced.Scenes[0].ScenePlay.From)
	}
}
