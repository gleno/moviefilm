package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gleno/fault"
	"github.com/gleno/ioc"

	"github.com/gleno/moviefilm/internal/elevenlabs"
	"github.com/gleno/moviefilm/internal/ffmpeg"
	"github.com/gleno/moviefilm/internal/film"
	"github.com/gleno/moviefilm/internal/keychain"
	"github.com/gleno/moviefilm/internal/script"
	"github.com/gleno/moviefilm/internal/secret"
	"github.com/gleno/moviefilm/internal/setup"
	"github.com/gleno/moviefilm/internal/sound"
	"github.com/gleno/moviefilm/internal/speech"
	"github.com/gleno/moviefilm/internal/stage"
	"github.com/gleno/moviefilm/internal/studio"
)

const usage = `usage:
  moviefilm check script.jaml
  moviefilm shot [--at POINT | --only RANGE --every DUR | --template NAME [--size WxH] [--state S] [--args JSON]] [-o PATH] [--voices live|cached|silent] [--rehearse] [--strict] [--studio URL] [--standalone] script.jaml
  moviefilm film [--only RANGE] [-o PATH] [--draft] [--density F] [--fps N] [--voices live|cached|silent] [--rehearse] [--strict] [--max-characters N] [--max-sound DUR] [--max-run DUR] [--studio URL] [--standalone] script.jaml
  moviefilm studio [--open] [--port N] [--voices live|cached|silent] [--rehearse] [--max-characters N] [--max-sound DUR] [-o PATH] script.jaml`

const studioPort = 7700

func main() {
	log.SetFlags(0)
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(arguments []string) error {
	if len(arguments) == 0 {
		return fault.Errorf("%s", usage)
	}
	ctx, stopListening := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopListening()
	switch arguments[0] {
	case "check":
		return checkScript(ctx, arguments[1:])
	case "shot":
		return takeShot(ctx, arguments[1:])
	case "film":
		return makeFilm(ctx, arguments[1:])
	case "studio":
		return runStudio(ctx, arguments[1:])
	}
	return fault.Errorf("%s", usage)
}

func checkScript(ctx context.Context, arguments []string) error {
	if len(arguments) != 1 {
		return fault.Errorf("%s", usage)
	}
	loaded, err := script.Load(ctx, arguments[0])
	if err != nil {
		return err
	}
	_, err = stage.BundleTemplates(ctx, loaded)
	return err
}

type _Voicing struct {
	voices         string
	rehearse       bool
	maxCharacters  int
	maxSoundLength time.Duration
}

func (voicing *_Voicing) declare(flags *flag.FlagSet, defaultVoices string) {
	flags.StringVar(&voicing.voices, "voices", defaultVoices, "voice resolution mode: live, cached, or silent")
	flags.BoolVar(&voicing.rehearse, "rehearse", false, "shorthand for --voices=cached")
	flags.IntVar(&voicing.maxCharacters, "max-characters", 2000, "the most characters this run may send to a paid voice")
	flags.DurationVar(&voicing.maxSoundLength, "max-sound", time.Minute, "the most paid sound this run may have made")
}

func (voicing _Voicing) mode() (string, error) {
	mode := voicing.voices
	if voicing.rehearse {
		mode = "cached"
	}
	switch mode {
	case "live", "cached", "silent":
		return mode, nil
	}
	return "", fault.Errorf("invalid --voices %q: expected live, cached, or silent", mode)
}

func (voicing _Voicing) provider() (func(context.Context, script.Script) context.Context, error) {
	mode, err := voicing.mode()
	if err != nil {
		return nil, err
	}
	paidVoice := speech.NewBudgeted(elevenlabs.NewVoiceSynthesizer(), voicing.maxCharacters)
	paidSound := sound.NewBudgeted(elevenlabs.NewSoundSynthesizer(), voicing.maxSoundLength)
	return func(ctx context.Context, loaded script.Script) context.Context {
		var voiceSynthesizer speech.VoiceSynthesizer = speech.Silent{}
		var soundSynthesizer sound.Synthesizer = sound.Silent{}
		switch mode {
		case "live":
			voiceSynthesizer = speech.Cached{
				Directory:        filepath.Join(loaded.Workshop(), "voice"),
				VoiceSynthesizer: speech.ByProvider{"elevenlabs": paidVoice, "silent": speech.Silent{}},
			}
			soundSynthesizer = sound.Cached{
				Directory:   filepath.Join(loaded.Workshop(), "sound"),
				Synthesizer: paidSound,
			}
		case "cached":
			voiceSynthesizer = speech.Cached{
				Directory:        filepath.Join(loaded.Workshop(), "voice"),
				VoiceSynthesizer: speech.Silent{},
				ReadOnly:         true,
			}
			soundSynthesizer = sound.Cached{
				Directory:   filepath.Join(loaded.Workshop(), "sound"),
				Synthesizer: sound.Silent{},
				ReadOnly:    true,
			}
		}
		return ioc.WithProvided(ctx, loaded,
			ioc.As[secret.Source](keychain.New()),
			ioc.As[speech.VoiceSynthesizer](voiceSynthesizer),
			ioc.As[sound.Synthesizer](soundSynthesizer),
		)
	}, nil
}

type _ShotOutput struct {
	Image         string              `json:"image"`
	At            string              `json:"at,omitzero"`
	Range         string              `json:"range,omitzero"`
	Stage         script.Size         `json:"stage"`
	Layers        []stage.LayerReport `json:"layers"`
	Diagnostics   []film.Diagnostic   `json:"diagnostics"`
	PageErrors    []string            `json:"pageErrors"`
	ConsoleErrors []string            `json:"consoleErrors"`
}

func takeShot(ctx context.Context, arguments []string) error {
	var voicing _Voicing
	flags := flag.NewFlagSet("shot", flag.ContinueOnError)
	voicing.declare(flags, "cached")
	atFlag := flags.String("at", "", "point to capture (anchor, scene id, 5:12, 10s)")
	onlyFlag := flags.String("only", "", "range for contact strip")
	everyFlag := flags.Duration("every", 500*time.Millisecond, "sampling interval for --only contact strip")
	templateFlag := flags.String("template", "", "render one template in isolation")
	sizeFlag := flags.String("size", "", "box size WxH for --template")
	stateFlag := flags.String("state", "", "state for --template")
	argsFlag := flags.String("args", "", "JSON args object for --template")
	outputFlag := flags.String("o", "", "output JPEG path")
	strictFlag := flags.Bool("strict", false, "fail on layout warnings and console errors")
	studioFlag := flags.String("studio", "", "explicit studio URL")
	standaloneFlag := flags.Bool("standalone", false, "bypass any running studio")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 1 {
		return fault.Errorf("%s", usage)
	}
	scriptPath := flags.Arg(0)

	var templateArgs map[string]any
	if *argsFlag != "" {
		if err := json.Unmarshal([]byte(*argsFlag), &templateArgs); err != nil {
			return fault.Wrap(err, "invalid --args JSON object")
		}
	}

	if studioUrl := resolveStudioUrl(ctx, scriptPath, *studioFlag, *standaloneFlag); studioUrl != "" {
		return proxyShot(ctx, studioUrl, scriptPath, studio.ShotRequest{
			At:       *atFlag,
			Only:     *onlyFlag,
			Every:    everyFlag.String(),
			Template: *templateFlag,
			Size:     *sizeFlag,
			State:    *stateFlag,
			Args:     templateArgs,
			Strict:   *strictFlag,
		}, *outputFlag, *strictFlag)
	}

	provideVoices, err := voicing.provider()
	if err != nil {
		return err
	}
	loaded, err := script.Load(ctx, scriptPath)
	if err != nil {
		return err
	}
	ctx = provideVoices(ctx, loaded)

	var jpegBytes []byte
	var report stage.AuditReport
	label := "start"

	switch {
	case *templateFlag != "":
		label = "template-" + *templateFlag
		template, ok := loaded.Templates[*templateFlag]
		if !ok {
			return fault.Errorf("no template named %q", *templateFlag)
		}
		shown := stage.Shown{
			Template:       *templateFlag,
			TemplateChange: film.TemplateChange{State: *stateFlag, Arguments: templateArgs},
		}
		if shown.TemplateChange.State == "" && len(template.States) > 0 {
			shown.TemplateChange.State = template.States[0]
		}
		if *sizeFlag != "" {
			parsed, err := script.ParseSize(*sizeFlag)
			if err != nil {
				return err
			}
			shown.Size = &parsed
		}
		opened, err := stage.Open(ctx)
		if err != nil {
			return err
		}
		defer opened.Close()
		if err := opened.ShowAlone(shown); err != nil {
			return err
		}
		jpegBytes, report, err = opened.ShotWithAudit()
		if err != nil {
			return err
		}

	case *onlyFlag != "":
		label = "strip-" + sanitizeName(*onlyFlag)
		chosen, err := script.ParseRange(*onlyFlag)
		if err != nil {
			return err
		}
		plannedRange, err := film.PlanRange(ctx, &chosen)
		if err != nil {
			return err
		}
		runCtx, stopSetup, err := setup.Start(ctx)
		defer stopSetup()
		if err != nil {
			return err
		}
		opened, err := stage.Open(runCtx)
		if err != nil {
			return err
		}
		defer opened.Close()
		frames, auditReport, err := opened.CaptureVirtualRange(runCtx, plannedRange, *everyFlag)
		if err != nil {
			return fault.Coalesce(err, context.Cause(runCtx))
		}
		jpegBytes, err = studio.ComposeStripFrames(frames)
		if err != nil {
			return err
		}
		report = auditReport

	default:
		atWritten := *atFlag
		if atWritten == "" {
			atWritten = "start"
		}
		label = sanitizeName(atWritten)
		point, err := script.ParsePoint(atWritten)
		if err != nil {
			return err
		}
		allScenes, err := film.Plan(ctx)
		if err != nil {
			return err
		}
		located, err := film.LocatePoint(allScenes, point)
		if err != nil {
			return err
		}
		runCtx, stopSetup, err := setup.Start(ctx)
		defer stopSetup()
		if err != nil {
			return err
		}
		opened, err := stage.Open(runCtx)
		if err != nil {
			return err
		}
		defer opened.Close()
		hurry := film.BuildHurryScenes(loaded, located.SceneIndex)
		target := allScenes[located.SceneIndex].ScenePlay
		target.From = located.Position
		target.FromOffset = located.Offset
		overlays, kept := film.FoldStateBefore(loaded, located.SceneIndex)
		target.Overlays = overlays
		target.KeptLayers = kept
		jpegBytes, report, err = opened.CaptureVirtualPoint(runCtx, hurry, target)
		if err != nil {
			return fault.Coalesce(err, context.Cause(runCtx))
		}
	}

	outputPath := *outputFlag
	if outputPath == "" {
		outputPath = filepath.Join(loaded.Workshop(), "shots", label+".jpg")
	}
	return finishShot(outputPath, *atFlag, *onlyFlag, jpegBytes, report, *strictFlag)
}

func proxyShot(ctx context.Context, studioUrl string, scriptPath string, req studio.ShotRequest, outputPath string, strict bool) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, studioUrl+"/shot", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return fault.Wrap(err, "calling studio /shot")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fault.Errorf("studio /shot: %s", strings.TrimSpace(string(body)))
	}
	var report stage.AuditReport
	if header := resp.Header.Get("X-Moviefilm-Report"); header != "" {
		if decoded, err := base64.StdEncoding.DecodeString(header); err == nil {
			json.Unmarshal(decoded, &report)
		}
	}
	if outputPath == "" {
		abs, _ := filepath.Abs(scriptPath)
		label := "shot"
		switch {
		case req.Template != "":
			label = "template-" + req.Template
		case req.Only != "":
			label = "strip-" + sanitizeName(req.Only)
		case req.At != "":
			label = sanitizeName(req.At)
		}
		outputPath = filepath.Join(filepath.Dir(abs), ".moviefilm", "shots", label+".jpg")
	}
	return finishShot(outputPath, req.At, req.Only, body, report, strict)
}

func finishShot(outputPath string, at string, rangeText string, jpegBytes []byte, report stage.AuditReport, strict bool) error {
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return fault.Wrap(err, "creating shot directory")
	}
	if err := os.WriteFile(outputPath, jpegBytes, 0o644); err != nil {
		return fault.Wrap(err, "writing shot")
	}
	if report.Layers == nil {
		report.Layers = []stage.LayerReport{}
	}
	if report.Diagnostics == nil {
		report.Diagnostics = []film.Diagnostic{}
	}
	if report.PageErrors == nil {
		report.PageErrors = []string{}
	}
	if report.ConsoleErrors == nil {
		report.ConsoleErrors = []string{}
	}
	out := _ShotOutput{
		Image:         outputPath,
		At:            at,
		Range:         rangeText,
		Stage:         report.Stage,
		Layers:        report.Layers,
		Diagnostics:   report.Diagnostics,
		PageErrors:    report.PageErrors,
		ConsoleErrors: report.ConsoleErrors,
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return err
	}
	fmt.Println(string(encoded))
	if hard := report.HardError(); hard != nil {
		return hard
	}
	if strict {
		return report.WarningError()
	}
	return nil
}

func makeFilm(ctx context.Context, arguments []string) error {
	var voicing _Voicing
	flags := flag.NewFlagSet("film", flag.ContinueOnError)
	voicing.declare(flags, "live")
	onlyFlag := flags.String("only", "", "range to film (e.g. a..b, ..10s, scene_id)")
	outputFlag := flags.String("o", "", "output MP4 path")
	draftFlag := flags.Bool("draft", false, "shorthand for --fps 15 --density 1 --voices=cached")
	densityFlag := flags.Float64("density", 0, "override pixel density")
	fpsFlag := flags.Int("fps", 0, "override frames per second")
	strictFlag := flags.Bool("strict", false, "fail on layout warnings and console errors")
	maxRun := flags.Duration("max-run", 15*time.Minute, "the longest this run may take")
	studioFlag := flags.String("studio", "", "explicit studio URL")
	standaloneFlag := flags.Bool("standalone", false, "bypass any running studio")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 1 {
		return fault.Errorf("%s", usage)
	}
	scriptPath := flags.Arg(0)

	visited := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { visited[f.Name] = true })

	fps := *fpsFlag
	density := *densityFlag
	if *draftFlag {
		if !visited["fps"] {
			fps = 15
		}
		if !visited["density"] {
			density = 1
		}
		if !visited["voices"] && !visited["rehearse"] {
			voicing.voices = "cached"
		}
	}

	ctx, cancel := context.WithTimeout(ctx, *maxRun)
	defer cancel()

	if studioUrl := resolveStudioUrl(ctx, scriptPath, *studioFlag, *standaloneFlag); studioUrl != "" {
		return proxyFilm(ctx, studioUrl, studio.FilmRequest{
			Only:    *onlyFlag,
			Output:  *outputFlag,
			Fps:     fps,
			Density: density,
			Strict:  *strictFlag,
		})
	}

	provideVoices, err := voicing.provider()
	if err != nil {
		return err
	}
	loaded, err := script.Load(ctx, scriptPath)
	if err != nil {
		return err
	}
	var densityOverride *float64
	var fpsOverride *int
	if density > 0 {
		densityOverride = &density
	}
	if fps > 0 {
		fpsOverride = &fps
	}
	if densityOverride != nil || fpsOverride != nil {
		updated, err := loaded.Moviefilm.WithOverrides(densityOverride, fpsOverride)
		if err != nil {
			return err
		}
		loaded.Moviefilm = updated
	}

	ctx = ioc.WithProvided(provideVoices(ctx, loaded), ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()))
	var chosen *script.Range
	if *onlyFlag != "" {
		parsed, err := script.ParseRange(*onlyFlag)
		if err != nil {
			return err
		}
		chosen = &parsed
	}
	plannedRange, err := film.PlanRange(ctx, chosen)
	if err != nil {
		return err
	}

	output := *outputFlag
	if output == "" {
		if chosen != nil {
			output = filepath.Join(loaded.Workshop(), "clips", sanitizeName(plannedRange.FromLabel)+"--"+sanitizeName(plannedRange.ToLabel)+".mp4")
		} else {
			output = loaded.DefaultOutput()
		}
	}

	ctx, stopSetup, err := setup.Start(ctx)
	defer stopSetup()
	if err != nil {
		return err
	}
	filmedBrowser, err := stage.Open(ctx)
	if err != nil {
		return err
	}
	defer filmedBrowser.Close()

	if _, err := film.Shoot(ioc.WithProvided(ctx, ioc.As[film.ScenePlayer](filmedBrowser)), plannedRange, film.ShootOptions{
		Output: output,
		Strict: *strictFlag,
	}); err != nil {
		return fault.Coalesce(err, context.Cause(ctx))
	}
	log.Printf("wrote %s", output)
	return nil
}

func proxyFilm(ctx context.Context, studioUrl string, req studio.FilmRequest) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, studioUrl+"/film", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return fault.Wrap(err, "calling studio /film")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fault.Errorf("studio /film: %s", strings.TrimSpace(string(body)))
	}
	var filmed studio.Filmed
	if err := json.Unmarshal(body, &filmed); err == nil && filmed.Path != "" {
		log.Printf("wrote %s", filmed.Path)
	}
	return nil
}

func runStudio(ctx context.Context, arguments []string) error {
	var voicing _Voicing
	flags := flag.NewFlagSet("studio", flag.ContinueOnError)
	voicing.declare(flags, "live")
	port := flags.Int("port", studioPort, "the port the studio is served on; 0 picks a free one")
	openBrowser := flags.Bool("open", false, "open the studio preview in the browser")
	outputFlag := flags.String("o", "", "default output MP4 path for /assemble and /film")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 1 {
		return fault.Errorf("%s", usage)
	}
	provideVoices, err := voicing.provider()
	if err != nil {
		return err
	}
	scriptPath, err := filepath.Abs(flags.Arg(0))
	if err != nil {
		return fault.Wrap(err, "finding the script")
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return fault.Wrap(err, "the port is taken; name another with --port")
	}
	defer listener.Close()
	address := "http://" + listener.Addr().String()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	opened, err := studio.Open(ctx, studio.Opening{
		ScriptPath: scriptPath,
		OutputPath: *outputFlag,
		Provide: func(ctx context.Context, loaded script.Script) context.Context {
			return ioc.WithProvided(provideVoices(ctx, loaded), ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()))
		},
	})
	if err != nil {
		return err
	}
	defer opened.Close()
	handler, err := opened.Handler()
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler}
	stopServer := context.AfterFunc(ctx, func() { server.Close() })
	defer stopServer()
	served := make(chan error, 1)
	go func() {
		served <- server.Serve(listener)
	}()
	removeLock, err := studio.WriteLock(scriptPath, address)
	if err != nil {
		server.Close()
		<-served
		return err
	}
	defer removeLock()
	log.Printf("studio at %s", address)
	if *openBrowser {
		exec.Command("open", address).Start()
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fault.Wrap(err, "serving the studio")
	}
	return nil
}

func resolveStudioUrl(ctx context.Context, scriptPath string, explicit string, standalone bool) string {
	if standalone {
		return ""
	}
	if explicit != "" {
		return strings.TrimRight(explicit, "/")
	}
	if found, ok := studio.FindLiveStudio(ctx, scriptPath); ok {
		return strings.TrimRight(found, "/")
	}
	return ""
}

func sanitizeName(label string) string {
	if label == "" {
		return "clip"
	}
	replacer := strings.NewReplacer("/", "_", ":", "-", " ", "_", "+", "plus", "..", "--")
	return replacer.Replace(label)
}
