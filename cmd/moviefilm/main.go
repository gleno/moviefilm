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
	"math"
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
	"github.com/gleno/moviefilm/internal/playback"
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
  moviefilm film [--only RANGE] [-o PATH] [--html] [--draft] [--density F] [--fps N] [--voices live|cached|silent] [--rehearse] [--strict] [--max-characters N] [--max-sound DUR] [--max-run DUR] [--studio URL] [--standalone] script.jaml
  moviefilm studio [--open] [--port N] [--voices live|cached|silent] [--rehearse] [--max-characters N] [--max-sound DUR] [-o PATH] script.jaml`

const (
	studioPort        = 7700
	shortestShotEvery = 100 * time.Millisecond
)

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
	switch voicing.voices {
	case "live", "cached", "silent":
	default:
		return "", fault.Errorf("invalid --voices %q: expected live, cached, or silent", voicing.voices)
	}
	if voicing.rehearse {
		return "cached", nil
	}
	return voicing.voices, nil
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

	visited := map[string]bool{}
	flags.Visit(func(flagItem *flag.Flag) { visited[flagItem.Name] = true })

	modeCount := 0
	if *atFlag != "" {
		modeCount++
	}
	if *onlyFlag != "" {
		modeCount++
	}
	if *templateFlag != "" {
		modeCount++
	}
	if modeCount > 1 {
		return fault.Errorf("choose at most one of --at, --only, or --template")
	}
	if *onlyFlag != "" && *everyFlag < shortestShotEvery {
		return fault.Errorf("invalid --every %s: must be at least %s", *everyFlag, shortestShotEvery)
	}

	var templateArgs map[string]any
	if *argsFlag != "" {
		if err := json.Unmarshal([]byte(*argsFlag), &templateArgs); err != nil {
			return fault.Wrap(err, "invalid --args JSON object")
		}
	}

	requestedVoices, err := voicing.mode()
	if err != nil {
		return err
	}

	hasCustomBudget := visited["max-characters"] || visited["max-sound"]
	studioUrl, err := resolveStudioUrl(ctx, scriptPath, *studioFlag, *standaloneFlag, requestedVoices, hasCustomBudget)
	if err != nil {
		return err
	}
	if studioUrl != "" {
		everyText := ""
		if *onlyFlag != "" {
			everyText = everyFlag.String()
		}
		return proxyShot(ctx, studioUrl, scriptPath, studio.ShotRequest{
			At:       *atFlag,
			Only:     *onlyFlag,
			Every:    everyText,
			Template: *templateFlag,
			Size:     *sizeFlag,
			State:    *stateFlag,
			Args:     templateArgs,
			Strict:   *strictFlag,
		}, *outputFlag, *strictFlag)
	}

	var chosenRange script.Range
	var chosenPoint script.Point
	switch {
	case *templateFlag != "":
	case *onlyFlag != "":
		parsedRange, err := script.ParseRange(*onlyFlag)
		if err != nil {
			return err
		}
		if rangeUsesHere(parsedRange) {
			return fault.Errorf("%q references \"here\", which requires a running studio", *onlyFlag)
		}
		chosenRange = parsedRange
	default:
		atWritten := *atFlag
		if atWritten == "" {
			atWritten = "start"
		}
		parsedPoint, err := script.ParsePoint(atWritten)
		if err != nil {
			return err
		}
		if pointUsesHere(parsedPoint) {
			return fault.Errorf("%q references \"here\", which requires a running studio", atWritten)
		}
		chosenPoint = parsedPoint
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
	atLabel := ""
	rangeLabel := ""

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
		rangeLabel = *onlyFlag
		plannedRange, err := film.PlanRange(ctx, &chosenRange)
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
		atLabel = *atFlag
		allScenes, err := film.Plan(ctx)
		if err != nil {
			return err
		}
		located, err := film.LocatePoint(allScenes, chosenPoint)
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
	return finishShot(outputPath, atLabel, rangeLabel, jpegBytes, report, *strictFlag)
}

func proxyShot(ctx context.Context, studioUrl string, scriptPath string, request studio.ShotRequest, outputPath string, strict bool) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, studioUrl+"/shot", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(httpRequest)
	if err != nil {
		return fault.Wrap(err, "calling studio /shot")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fault.Errorf("studio /shot: %s", strings.TrimSpace(string(body)))
	}
	header := response.Header.Get("X-Moviefilm-Report")
	if header == "" {
		return fault.Errorf("studio /shot: missing X-Moviefilm-Report header")
	}
	decoded, err := base64.StdEncoding.DecodeString(header)
	if err != nil {
		return fault.Wrap(err, "studio /shot: decoding X-Moviefilm-Report header")
	}
	var report stage.AuditReport
	if err := json.Unmarshal(decoded, &report); err != nil {
		return fault.Wrap(err, "studio /shot: parsing X-Moviefilm-Report header")
	}
	if outputPath == "" {
		absoluteScript, _ := filepath.Abs(scriptPath)
		label := "shot"
		switch {
		case request.Template != "":
			label = "template-" + request.Template
		case request.Only != "":
			label = "strip-" + sanitizeName(request.Only)
		case request.At != "":
			label = sanitizeName(request.At)
		}
		outputPath = filepath.Join(filepath.Dir(absoluteScript), ".moviefilm", "shots", label+".jpg")
	}
	atLabel := ""
	rangeLabel := ""
	switch {
	case request.Template != "":
	case request.Only != "":
		rangeLabel = request.Only
	default:
		atLabel = request.At
	}
	return finishShot(outputPath, atLabel, rangeLabel, body, report, strict)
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
	outputFlag := flags.String("o", "", "output path (.mp4 or .html)")
	htmlFlag := flags.Bool("html", false, "write a self-contained HTML player only (no MP4)")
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
	flags.Visit(func(flagItem *flag.Flag) { visited[flagItem.Name] = true })

	if visited["fps"] && *fpsFlag <= 0 {
		return fault.Errorf("invalid --fps %d: expected a positive integer", *fpsFlag)
	}
	if visited["density"] && (math.IsNaN(*densityFlag) || math.IsInf(*densityFlag, 0) || *densityFlag <= 0) {
		return fault.Errorf("invalid --density %g: expected a positive number", *densityFlag)
	}
	if *htmlFlag && *outputFlag != "" && !strings.EqualFold(filepath.Ext(*outputFlag), ".html") {
		return fault.Errorf("--html writes HTML only; use a .html output path or omit -o (got %q)", *outputFlag)
	}
	htmlOnly := *htmlFlag || strings.EqualFold(filepath.Ext(*outputFlag), ".html")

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

	requestedVoices, err := voicing.mode()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, *maxRun)
	defer cancel()

	hasCustomBudget := visited["max-characters"] || visited["max-sound"]
	studioUrl, err := resolveStudioUrl(ctx, scriptPath, *studioFlag, *standaloneFlag, requestedVoices, hasCustomBudget)
	if err != nil {
		return err
	}
	if studioUrl != "" {
		outputPath := *outputFlag
		if outputPath != "" {
			absoluteOutput, err := filepath.Abs(outputPath)
			if err != nil {
				return fault.Wrap(err, "resolving output path")
			}
			outputPath = absoluteOutput
		}
		return proxyFilm(ctx, studioUrl, studio.FilmRequest{
			Only:    *onlyFlag,
			Output:  outputPath,
			Html:    htmlOnly,
			Fps:     fps,
			Density: density,
			Strict:  *strictFlag,
		})
	}

	var chosen *script.Range
	if *onlyFlag != "" {
		parsed, err := script.ParseRange(*onlyFlag)
		if err != nil {
			return err
		}
		if rangeUsesHere(parsed) {
			return fault.Errorf("%q references \"here\", which requires a running studio", *onlyFlag)
		}
		chosen = &parsed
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

	ctx = ioc.WithProvided(provideVoices(ctx, loaded), ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()), ioc.As[film.PlaybackWriter](playback.NewWriter()))
	plannedRange, err := film.PlanRange(ctx, chosen)
	if err != nil {
		return err
	}

	output := *outputFlag
	if output == "" {
		if chosen != nil {
			ext := ".mp4"
			if htmlOnly {
				ext = ".html"
			}
			output = filepath.Join(loaded.Workshop(), "clips", sanitizeName(plannedRange.FromLabel)+"--"+sanitizeName(plannedRange.ToLabel)+ext)
		} else if htmlOnly {
			output = film.HtmlBeside(loaded.DefaultOutput())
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

	options := film.ShootOptions{Strict: *strictFlag}
	if htmlOnly {
		options.Html = output
	} else {
		options.Output = output
	}
	if _, err := film.Shoot(ioc.WithProvided(ctx, ioc.As[film.ScenePlayer](filmedBrowser)), plannedRange, options); err != nil {
		return fault.Coalesce(err, context.Cause(ctx))
	}
	log.Printf("wrote %s", output)
	return nil
}

func proxyFilm(ctx context.Context, studioUrl string, request studio.FilmRequest) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, studioUrl+"/film", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(httpRequest)
	if err != nil {
		return fault.Wrap(err, "calling studio /film")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fault.Errorf("studio /film: %s", strings.TrimSpace(string(body)))
	}
	var filmed studio.Filmed
	if err := json.Unmarshal(body, &filmed); err != nil {
		return fault.Wrap(err, "studio /film: parsing response")
	}
	if filmed.Path == "" {
		return fault.Errorf("studio /film: response missing output path")
	}
	log.Printf("wrote %s", filmed.Path)
	if filmed.Html != "" && filmed.Html != filmed.Path {
		log.Printf("wrote %s", filmed.Html)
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
	mode, err := voicing.mode()
	if err != nil {
		return err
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
		Voices:     mode,
		Provide: func(ctx context.Context, loaded script.Script) context.Context {
			return ioc.WithProvided(provideVoices(ctx, loaded), ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()), ioc.As[film.PlaybackWriter](playback.NewWriter()))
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
	removeLock, err := studio.WriteLockWithVoices(scriptPath, address, mode)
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

func resolveStudioUrl(ctx context.Context, scriptPath string, explicit string, standalone bool, requestedVoices string, hasCustomBudget bool) (string, error) {
	if standalone {
		return "", nil
	}
	if explicit != "" {
		if hasCustomBudget {
			return "", fault.Errorf("custom spending budgets (--max-characters / --max-sound) cannot be applied to an already-running --studio server (omit --studio, pass --standalone, or set budgets when starting studio)")
		}
		studioUrl := strings.TrimRight(explicit, "/")
		studioVoices, err := probeStudioVoices(ctx, studioUrl)
		if err != nil {
			return "", fault.Wrapf(err, "studio %s health check failed", studioUrl)
		}
		if studioVoices != requestedVoices {
			return "", fault.Errorf("studio %s uses --voices=%s, requested --voices=%s (pass --standalone or restart studio)", studioUrl, studioVoices, requestedVoices)
		}
		return studioUrl, nil
	}
	info, ok := studio.FindLiveStudioInfo(ctx, scriptPath)
	if !ok {
		return "", nil
	}
	studioUrl := strings.TrimRight(info.Url, "/")
	if hasCustomBudget {
		log.Printf("ignoring studio %s: custom budget flags require standalone mode", studioUrl)
		return "", nil
	}
	if info.Voices != requestedVoices {
		log.Printf("ignoring studio %s: voice mode mismatch (studio=%q, requested=%q)", studioUrl, info.Voices, requestedVoices)
		return "", nil
	}
	return studioUrl, nil
}

func probeStudioVoices(ctx context.Context, studioUrl string) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, studioUrl+"/health", nil)
	if err != nil {
		return "", fault.Wrap(err, "building health request")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", fault.Wrap(err, "reaching /health")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	io.Copy(io.Discard, response.Body)
	if err != nil {
		return "", fault.Wrap(err, "reading /health response")
	}
	if response.StatusCode != http.StatusOK {
		return "", fault.Errorf("/health returned HTTP %d", response.StatusCode)
	}
	var health struct {
		Voices string `json:"voices"`
	}
	if err := json.Unmarshal(body, &health); err != nil {
		return "", fault.Wrap(err, "parsing /health JSON")
	}
	if health.Voices == "" {
		return "", fault.Errorf("/health response missing voices mode")
	}
	return health.Voices, nil
}

func pointUsesHere(point script.Point) bool {
	return point.HasAnchor && point.Anchor == "here"
}

func rangeUsesHere(chosen script.Range) bool {
	if chosen.From != nil && pointUsesHere(*chosen.From) {
		return true
	}
	if chosen.To != nil && pointUsesHere(*chosen.To) {
		return true
	}
	return chosen.Scene == "here"
}

func sanitizeName(label string) string {
	if label == "" {
		return "clip"
	}
	replacer := strings.NewReplacer("/", "_", ":", "-", " ", "_", "+", "plus", "..", "--")
	return replacer.Replace(label)
}
