package film

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
)

type _StubAssembler struct {
	assembled Assembly
}

func (assembler *_StubAssembler) OpenPicture(context.Context, PictureFile) (Picture, error) {
	return _StubPicture{}, nil
}

func (assembler *_StubAssembler) AssembleFilm(_ context.Context, assembly Assembly) error {
	assembler.assembled = assembly
	return nil
}

type _StubPicture struct{}

func (_StubPicture) WriteFrame(Frame) error { return nil }
func (_StubPicture) Close() error           { return nil }

type _StubPlayer struct {
	hurried []int
	played  []int
}

func (player *_StubPlayer) HurryScene(_ context.Context, scenePlay ScenePlay) error {
	player.hurried = append(player.hurried, scenePlay.SceneIndex)
	return nil
}

func (player *_StubPlayer) PlayScene(_ context.Context, scenePlay ScenePlay, _ Picture) (Played, error) {
	player.played = append(player.played, scenePlay.SceneIndex)
	return Played{
		StretchStarts: map[int]time.Duration{0: 0},
		Length:        time.Second,
		Closing:       []byte("closing"),
	}, nil
}

func TestShootPassesExplicitOutputAndHandsClosingFrameForward(test *testing.T) {
	ctx, loaded := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers: [{name: main, template: slide, args: {title: One}}]
      steps: [{say: "One."}]
    - id: two
      transition: {kind: dissolve, duration: 500ms}
      layers: [{name: main, template: slide, args: {title: Two}}]
      steps: [{say: "Two."}]
`, speech.Silent{})

	assembler := &_StubAssembler{}
	player := &_StubPlayer{}
	ctx = ioc.WithProvided(ctx,
		ioc.As[FilmAssembler](assembler),
		ioc.As[ScenePlayer](player),
	)
	plannedRange, err := PlanRange(ctx, nil)
	if err != nil {
		test.Fatal(err)
	}
	output := filepath.Join(loaded.Directory(), "custom.mp4")
	if _, err := Shoot(ctx, plannedRange, ShootOptions{Output: output}); err != nil {
		test.Fatal(err)
	}
	if assembler.assembled.Output != output {
		test.Fatalf("output = %q, want %q", assembler.assembled.Output, output)
	}
	if len(player.played) != 2 {
		test.Fatalf("played = %v", player.played)
	}
}

type _WritingAssembler struct {
	openedPaths []string
	payload     string
	assembled   Assembly
}

func (assembler *_WritingAssembler) OpenPicture(_ context.Context, pictureFile PictureFile) (Picture, error) {
	assembler.openedPaths = append(assembler.openedPaths, pictureFile.Path)
	if err := os.WriteFile(pictureFile.Path, []byte(assembler.payload), 0o644); err != nil {
		return nil, err
	}
	return _StubPicture{}, nil
}

func (assembler *_WritingAssembler) AssembleFilm(_ context.Context, assembly Assembly) error {
	assembler.assembled = assembly
	return nil
}

type _FailingPlayer struct {
	failErr error
}

func (_FailingPlayer) HurryScene(context.Context, ScenePlay) error { return nil }

func (player _FailingPlayer) PlayScene(context.Context, ScenePlay, Picture) (Played, error) {
	return Played{}, player.failErr
}

func TestFilmSceneIsolatesCanonicalDraftSlicedLiveAndFailedChunks(test *testing.T) {
	ctx, loaded := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers: [{name: main, template: slide, args: {title: One}}]
      steps:
        - say: "First part."
        - anchor: mid
        - say: "Second part."
`, speech.Silent{})

	plannedScenes, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}

	assembler := &_WritingAssembler{payload: "canonical-bytes"}
	player := &_StubPlayer{}
	filmCtx := ioc.WithProvided(ctx,
		ioc.As[FilmAssembler](assembler),
		ioc.As[ScenePlayer](player),
	)

	canonical, err := FilmScene(filmCtx, 0, plannedScenes[0])
	if err != nil {
		test.Fatal(err)
	}
	wantCanonicalPath := filepath.Join(loaded.Workshop(), "chunks", "00-one-1280x720-30fps.mp4")
	if canonical.PictureFile.Path != wantCanonicalPath {
		test.Fatalf("canonical path = %q, want %q", canonical.PictureFile.Path, wantCanonicalPath)
	}
	if len(assembler.openedPaths) != 1 || !strings.HasSuffix(assembler.openedPaths[0], ".tmp.mp4") || assembler.openedPaths[0] == wantCanonicalPath {
		test.Fatalf("OpenPicture path = %q, want unique .tmp.mp4 path distinct from destination", assembler.openedPaths)
	}

	draftDensity := 0.5
	draftFramesPerSecond := 15
	draftScript := loaded
	draftMoviefilm, err := loaded.Moviefilm.WithOverrides(&draftDensity, &draftFramesPerSecond)
	if err != nil {
		test.Fatal(err)
	}
	draftScript.Moviefilm = draftMoviefilm
	assembler.payload = "draft-bytes"
	draftCtx := ioc.WithOverride(filmCtx, draftScript)
	draft, err := FilmScene(draftCtx, 0, plannedScenes[0])
	if err != nil {
		test.Fatal(err)
	}
	wantDraftPath := filepath.Join(loaded.Workshop(), "chunks", "00-one-640x360-15fps.mp4")
	if draft.PictureFile.Path != wantDraftPath {
		test.Fatalf("draft path = %q, want %q", draft.PictureFile.Path, wantDraftPath)
	}

	slicedPlanned := plannedScenes[0]
	cutoff := Position{Stretch: 0, Step: 1}
	slicedPlanned.ScenePlay.To = &cutoff
	assembler.payload = "sliced-bytes"
	sliced, err := FilmScene(filmCtx, 0, slicedPlanned)
	if err != nil {
		test.Fatal(err)
	}
	wantSlicedPath := filepath.Join(loaded.Workshop(), "chunks", "00-one-1280x720-30fps-slice.mp4")
	if sliced.PictureFile.Path != wantSlicedPath {
		test.Fatalf("sliced path = %q, want %q", sliced.PictureFile.Path, wantSlicedPath)
	}

	livePlanned := plannedScenes[0]
	livePlanned.ScenePlay.FromLive = true
	assembler.payload = "live-bytes"
	live, err := FilmScene(filmCtx, 0, livePlanned)
	if err != nil {
		test.Fatal(err)
	}
	wantLivePath := filepath.Join(loaded.Workshop(), "chunks", "00-one-1280x720-30fps-live.mp4")
	if live.PictureFile.Path != wantLivePath {
		test.Fatalf("live path = %q, want %q", live.PictureFile.Path, wantLivePath)
	}

	assembler.payload = "corrupt-failed-bytes"
	failedCtx := ioc.WithOverride(filmCtx, ioc.As[ScenePlayer](_FailingPlayer{failErr: fault.Errorf("boom")}))
	if _, err := FilmScene(failedCtx, 0, plannedScenes[0]); err == nil {
		test.Fatalf("expected FilmScene to return player error")
	}

	canonicalBytes, err := os.ReadFile(wantCanonicalPath)
	if err != nil {
		test.Fatal(err)
	}
	if string(canonicalBytes) != "canonical-bytes" {
		test.Fatalf("canonical chunk bytes = %q, want %q (clobbered by other take)", string(canonicalBytes), "canonical-bytes")
	}

	entries, err := os.ReadDir(filepath.Join(loaded.Workshop(), "chunks"))
	if err != nil {
		test.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp.") {
			test.Fatalf("leftover temporary chunk file found: %q", entry.Name())
		}
	}
}

func TestAssembleFilmedScenesAlignsZeroLengthSceneWithClosingFrame(test *testing.T) {
	ctx, loaded := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}, states: [a, b]}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 25
  captions:
    file: true
  scenes:
    - id: flash
      layers: [{name: main, template: slide, args: {title: Flash}, state: a}]
      steps:
        - layer: {name: main, state: b}
    - id: talk
      layers: [{name: main, template: slide, args: {title: Talk}, state: a}]
      steps:
        - say: "Hello."
`, speech.Silent{})

	assembler := &_StubAssembler{}
	ctx = ioc.WithProvided(ctx, ioc.As[FilmAssembler](assembler))

	voiceClip := sound.Clip{Audio: []byte("voice"), Format: "wav"}
	filmedScenes := []FilmedScene{
		{
			PlannedScene: PlannedScene{SceneIndex: 0},
			Played: Played{
				Length:  0,
				Closing: []byte("closing-frame"),
			},
			PictureFile: PictureFile{Path: "flash.mp4", FrameRate: 25},
		},
		{
			PlannedScene: PlannedScene{
				SceneIndex: 1,
				ScenePlay: ScenePlay{
					Stretches: []Stretch{{
						Length: time.Second,
						Steps:  []StepPlay{{At: 0, Speaks: true, Caption: "Hello."}},
					}},
				},
				Heard: []Heard{{Voice: Cue{Clip: voiceClip, Volume: 1}}},
			},
			Played: Played{
				StretchStarts: map[int]time.Duration{0: 0},
				Length:        time.Second,
				Closing:       []byte("closing-frame"),
			},
			PictureFile: PictureFile{Path: "talk.mp4", FrameRate: 25},
		},
	}

	output := filepath.Join(loaded.Directory(), "out.mp4")
	if err := AssembleFilmedScenesTo(ctx, output, filmedScenes); err != nil {
		test.Fatal(err)
	}
	if len(assembler.assembled.Chunks) != 2 {
		test.Fatalf("chunks = %d, want 2", len(assembler.assembled.Chunks))
	}
	if assembler.assembled.Chunks[0].Length != 40*time.Millisecond {
		test.Fatalf("chunk[0].Length = %s, want 40ms (1 frame at 25fps)", assembler.assembled.Chunks[0].Length)
	}
	if assembler.assembled.Chunks[1].Length != time.Second {
		test.Fatalf("chunk[1].Length = %s, want 1s", assembler.assembled.Chunks[1].Length)
	}
	if len(assembler.assembled.Chunks[1].PlacedCues) != 1 || assembler.assembled.Chunks[1].PlacedCues[0].At != 0 {
		test.Fatalf("chunk[1].PlacedCues = %+v, want voice cue at 0 relative to chunk 1", assembler.assembled.Chunks[1].PlacedCues)
	}

	vttBytes, err := os.ReadFile(filepath.Join(loaded.Directory(), "out.vtt"))
	if err != nil {
		test.Fatal(err)
	}
	if !strings.Contains(string(vttBytes), "00:00:00.040 --> 00:00:01.040\nHello.") {
		test.Fatalf("vtt did not offset subsequent scene by 1 frame:\n%s", string(vttBytes))
	}

	emptyZeroScene := FilmedScene{
		Played:      Played{Length: 0},
		PictureFile: PictureFile{FrameRate: 25},
	}
	if got := chunkLength(emptyZeroScene); got != 0 {
		test.Fatalf("chunkLength without Closing = %s, want 0", got)
	}
}

func TestPlanLiveRangeMultiSceneIsolatesContinuationChunkFiles(test *testing.T) {
	ctx, loaded := loadFilmContext(test, `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: s0
      layers: [{name: main, template: slide, args: {title: Zero}}]
      steps: [{say: "Scene zero."}]
    - id: s1
      layers: [{name: main, template: slide, args: {title: One}}]
      steps: [{say: "Scene one."}]
`, speech.Silent{})

	allScenes, err := Plan(ctx)
	if err != nil {
		test.Fatal(err)
	}

	assembler := &_WritingAssembler{payload: "canonical-bytes"}
	player := &_StubPlayer{}
	filmCtx := ioc.WithProvided(ctx,
		ioc.As[FilmAssembler](assembler),
		ioc.As[ScenePlayer](player),
	)

	canonicalZero, err := FilmScene(filmCtx, 0, allScenes[0])
	if err != nil {
		test.Fatal(err)
	}
	canonicalOne, err := FilmScene(filmCtx, 1, allScenes[1])
	if err != nil {
		test.Fatal(err)
	}
	wantCanonicalOnePath := filepath.Join(loaded.Workshop(), "chunks", "01-s1-1280x720-30fps.mp4")
	if canonicalOne.PictureFile.Path != wantCanonicalOnePath {
		test.Fatalf("canonical scene 1 path = %q, want %q", canonicalOne.PictureFile.Path, wantCanonicalOnePath)
	}
	if canonicalZero.PictureFile.Path != filepath.Join(loaded.Workshop(), "chunks", "00-s0-1280x720-30fps.mp4") {
		test.Fatalf("canonical scene 0 path = %q", canonicalZero.PictureFile.Path)
	}

	chosen, err := script.ParseRange("here..end")
	if err != nil {
		test.Fatal(err)
	}
	liveRange, err := PlanLiveRange(loaded, allScenes, ResolvedPoint{SceneIndex: 0, FromLive: true}, chosen)
	if err != nil {
		test.Fatal(err)
	}
	if len(liveRange.Scenes) != 2 {
		test.Fatalf("liveRange scenes = %d, want 2", len(liveRange.Scenes))
	}
	if !liveRange.Scenes[0].ScenePlay.FromLive || !liveRange.Scenes[0].ScenePlay.LiveTake {
		test.Fatalf("scene 0 flags: FromLive=%v LiveTake=%v, want true true", liveRange.Scenes[0].ScenePlay.FromLive, liveRange.Scenes[0].ScenePlay.LiveTake)
	}
	if liveRange.Scenes[1].ScenePlay.FromLive || !liveRange.Scenes[1].ScenePlay.LiveTake {
		test.Fatalf("scene 1 flags: FromLive=%v LiveTake=%v, want false true", liveRange.Scenes[1].ScenePlay.FromLive, liveRange.Scenes[1].ScenePlay.LiveTake)
	}

	assembler.payload = "live-bytes"
	liveZero, err := FilmScene(filmCtx, liveRange.Scenes[0].SceneIndex, liveRange.Scenes[0])
	if err != nil {
		test.Fatal(err)
	}
	liveOne, err := FilmScene(filmCtx, liveRange.Scenes[1].SceneIndex, liveRange.Scenes[1])
	if err != nil {
		test.Fatal(err)
	}
	wantLiveZeroPath := filepath.Join(loaded.Workshop(), "chunks", "00-s0-1280x720-30fps-live.mp4")
	wantLiveOnePath := filepath.Join(loaded.Workshop(), "chunks", "01-s1-1280x720-30fps-live.mp4")
	if liveZero.PictureFile.Path != wantLiveZeroPath {
		test.Fatalf("live scene 0 path = %q, want %q", liveZero.PictureFile.Path, wantLiveZeroPath)
	}
	if liveOne.PictureFile.Path != wantLiveOnePath || liveOne.PictureFile.Path == wantCanonicalOnePath {
		test.Fatalf("live scene 1 path = %q, want %q distinct from canonical %q", liveOne.PictureFile.Path, wantLiveOnePath, wantCanonicalOnePath)
	}

	nonCanonicalOne := allScenes[1]
	nonCanonicalOne.ScenePlay.NonCanonical = true
	assembler.payload = "non-canonical-take-bytes"
	takeOne, err := FilmScene(filmCtx, 1, nonCanonicalOne)
	if err != nil {
		test.Fatal(err)
	}
	wantTakeOnePath := filepath.Join(loaded.Workshop(), "chunks", "01-s1-1280x720-30fps-take.mp4")
	if takeOne.PictureFile.Path != wantTakeOnePath || takeOne.PictureFile.Path == wantCanonicalOnePath {
		test.Fatalf("non-canonical scene 1 path = %q, want %q distinct from canonical %q", takeOne.PictureFile.Path, wantTakeOnePath, wantCanonicalOnePath)
	}

	canonicalBytes, err := os.ReadFile(wantCanonicalOnePath)
	if err != nil {
		test.Fatal(err)
	}
	if string(canonicalBytes) != "canonical-bytes" {
		test.Fatalf("canonical scene 1 bytes = %q, want %q", string(canonicalBytes), "canonical-bytes")
	}
}

type _TapingPlayer struct {
	hurriedTaped   []bool
	playedTaped    []bool
	captureClosing []bool
	pictures       []Picture
}

func (player *_TapingPlayer) HurryScene(_ context.Context, scenePlay ScenePlay) error {
	player.hurriedTaped = append(player.hurriedTaped, scenePlay.Taped)
	return nil
}

func (player *_TapingPlayer) PlayScene(_ context.Context, scenePlay ScenePlay, picture Picture) (Played, error) {
	player.playedTaped = append(player.playedTaped, scenePlay.Taped)
	player.captureClosing = append(player.captureClosing, scenePlay.CaptureClosing)
	player.pictures = append(player.pictures, picture)
	played := Played{StretchStarts: map[int]time.Duration{0: 0}, Length: 1500 * time.Millisecond}
	if scenePlay.CaptureClosing {
		played.Closing = []byte("closing")
	}
	if scenePlay.Taped {
		played.Tape = []TapedCall{{At: 0, Call: "clearLayers", Arguments: []any{[]any{}}}}
		played.Cassette = &DomCassette{
			Events: []CassetteEvent{{At: 0, Kind: "snapshot", Data: map[string]any{"scene": scenePlay.Scene.Id}}},
			Assets: map[string]CassetteAsset{
				"shared-font": {Mime: "font/woff2", Data: "AAAA"},
				scenePlay.Scene.Id: {Mime: "image/png", Data: "BBBB"},
			},
		}
	}
	return played, nil
}

type _KeptPlaybackWriter struct {
	written []Playback
}

func (writer *_KeptPlaybackWriter) WritePlayback(_ context.Context, playback Playback) error {
	writer.written = append(writer.written, playback)
	return nil
}

const twoSlideScenes = `
voices:
  v: {provider: silent, model: m, id: i, default: true}
templates:
  slide: {jsx: mfs/slide.tsx, args: {title: string}}
moviefilm:
  size: {width: 1280, height: 720}
  fps: 30
  scenes:
    - id: one
      layers: [{name: main, template: slide, args: {title: One}}]
      steps: [{say: "One."}]
    - id: two
      transition: {kind: dissolve, duration: 300ms}
      layers: [{name: main, template: slide, args: {title: Two}}]
      steps: [{say: "Two."}]
    - id: three
      layers: [{name: main, template: slide, args: {title: Three}}]
      steps: [{say: "Three."}]
`

func TestShootWithHtmlIsHtmlOnlyCapturesClosingOnlyBeforeTransitionsAndDeduplicatesAssets(test *testing.T) {
	ctx, loaded := loadFilmContext(test, twoSlideScenes, speech.Silent{})
	assembler := &_WritingAssembler{}
	player := &_TapingPlayer{}
	writer := &_KeptPlaybackWriter{}
	ctx = ioc.WithProvided(ctx, ioc.As[FilmAssembler](assembler), ioc.As[ScenePlayer](player), ioc.As[PlaybackWriter](writer))
	plannedRange, err := PlanRange(ctx, nil)
	if err != nil {
		test.Fatal(err)
	}
	htmlPath := filepath.Join(loaded.Directory(), "custom.html")
	if _, err := Shoot(ctx, plannedRange, ShootOptions{Html: htmlPath}); err != nil {
		test.Fatal(err)
	}
	if len(assembler.openedPaths) != 0 {
		test.Fatalf("HTML-only shoot opened %d picture files: %v", len(assembler.openedPaths), assembler.openedPaths)
	}
	if assembler.assembled.Output != "" {
		test.Fatalf("HTML-only assembly.Output = %q, want empty", assembler.assembled.Output)
	}
	if len(writer.written) != 1 {
		test.Fatalf("playbacks written = %d", len(writer.written))
	}
	playback := writer.written[0]
	if playback.Output != htmlPath || playback.Soundtrack == "" || playback.Soundtrack != assembler.assembled.Soundtrack {
		test.Fatalf("playback output %q soundtrack %q assembled %q", playback.Output, playback.Soundtrack, assembler.assembled.Soundtrack)
	}
	if len(playback.Scenes) != 3 || playback.Scenes[0].Starts != 0 || playback.Scenes[1].Starts != 1500*time.Millisecond || playback.Scenes[2].Starts != 3*time.Second || playback.Length != 4500*time.Millisecond {
		test.Fatalf("playback timeline = %+v length %s", playback.Scenes, playback.Length)
	}
	wantClosing := []bool{true, false, false}
	for index, scene := range playback.Scenes {
		if player.pictures[index] != nil {
			test.Fatalf("scene %d received non-nil Picture in HTML-only mode", index)
		}
		if !player.playedTaped[index] {
			test.Fatalf("scene %d was not taped", index)
		}
		if player.captureClosing[index] != wantClosing[index] {
			test.Fatalf("scene %d CaptureClosing = %v, want %v", index, player.captureClosing[index], wantClosing[index])
		}
		if len(scene.Tape) != 1 || scene.Cassette == nil || len(scene.Cassette.Events) != 1 {
			test.Fatalf("scene %d tape=%v cassette=%+v", index, scene.Tape, scene.Cassette)
		}
		if len(scene.Cassette.Assets) != 0 {
			test.Fatalf("scene %d cassette still holds per-scene assets %v", index, scene.Cassette.Assets)
		}
	}
	if len(playback.Assets) != 4 || playback.Assets["shared-font"].Mime != "font/woff2" {
		test.Fatalf("playback.Assets = %+v, want 4 deduplicated assets", playback.Assets)
	}
	if playback.Size.Width != 1280 || playback.FrameRate != 30 || playback.Title == "" {
		test.Fatalf("playback header = %+v", playback)
	}
}

func TestShootWithoutHtmlTapesNothing(test *testing.T) {
	ctx, loaded := loadFilmContext(test, twoSlideScenes, speech.Silent{})
	assembler := &_StubAssembler{}
	player := &_TapingPlayer{}
	ctx = ioc.WithProvided(ctx, ioc.As[FilmAssembler](assembler), ioc.As[ScenePlayer](player))
	plannedRange, err := PlanRange(ctx, nil)
	if err != nil {
		test.Fatal(err)
	}
	filmedScenes, err := Shoot(ctx, plannedRange, ShootOptions{Output: filepath.Join(loaded.Directory(), "plain.mp4")})
	if err != nil {
		test.Fatal(err)
	}
	if assembler.assembled.Soundtrack != "" {
		test.Fatalf("soundtrack = %q", assembler.assembled.Soundtrack)
	}
	for index, filmedScene := range filmedScenes {
		if len(filmedScene.Played.Tape) != 0 || filmedScene.Played.Cassette != nil || player.playedTaped[index] {
			test.Fatalf("scene %d was taped", index)
		}
	}
}
