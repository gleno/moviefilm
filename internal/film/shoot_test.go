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
