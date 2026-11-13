package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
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
  moviefilm film [--rehearse] [--max-characters N] [--max-sound DURATION] [--max-run DURATION] script.jaml
  moviefilm preview [--rehearse] [--max-characters N] [--max-sound DURATION] [--port N] [--no-open] script.jaml
  moviefilm control [--port N] script.jaml
  moviefilm take [--rehearse] [--max-characters N] [--max-sound DURATION] [--port N] script.jaml
  moviefilm check script.jaml`

const (
	previewPort = 7700
	controlPort = 7701
	takePort    = 7702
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
	case "film":
		return makeFilm(ctx, arguments[1:])
	case "preview":
		return previewFilm(ctx, arguments[1:])
	case "take":
		return takeFilm(ctx, arguments[1:])
	case "control":
		return controlFilm(ctx, arguments[1:])
	case "check":
		return checkScript(ctx, arguments[1:])
	}
	return fault.Errorf("%s", usage)
}

func checkScript(ctx context.Context, arguments []string) error {
	if len(arguments) != 1 {
		return fault.Errorf("%s", usage)
	}
	_, err := script.Load(ctx, arguments[0])
	return err
}

type _Voicing struct {
	rehearse       bool
	maxCharacters  int
	maxSoundLength time.Duration
}

func (voicing *_Voicing) declare(flags *flag.FlagSet) {
	flags.BoolVar(&voicing.rehearse, "rehearse", false, "speak with silence, for free")
	flags.IntVar(&voicing.maxCharacters, "max-characters", 2000, "the most characters this run may send to a paid voice")
	flags.DurationVar(&voicing.maxSoundLength, "max-sound", time.Minute, "the most paid sound this run may have made")
}

func (voicing _Voicing) provider() func(context.Context, script.Script) context.Context {
	paidVoice := speech.NewBudgeted(elevenlabs.NewVoiceSynthesizer(), voicing.maxCharacters)
	paidSound := sound.NewBudgeted(elevenlabs.NewSoundSynthesizer(), voicing.maxSoundLength)
	return func(ctx context.Context, loaded script.Script) context.Context {
		voiceSynthesizer, soundSynthesizer := speech.VoiceSynthesizer(speech.Silent{}), sound.Synthesizer(sound.Silent{})
		if !voicing.rehearse {
			voiceSynthesizer = speech.Cached{
				Directory:        filepath.Join(loaded.Workshop(), "voice"),
				VoiceSynthesizer: speech.ByProvider{"elevenlabs": paidVoice, "silent": speech.Silent{}},
			}
			soundSynthesizer = sound.Cached{Directory: filepath.Join(loaded.Workshop(), "sound"), Synthesizer: paidSound}
		}
		return ioc.WithProvided(ctx, loaded,
			ioc.As[secret.Source](keychain.New()),
			ioc.As[speech.VoiceSynthesizer](voiceSynthesizer),
			ioc.As[sound.Synthesizer](soundSynthesizer),
		)
	}
}

func makeFilm(ctx context.Context, arguments []string) error {
	var voicing _Voicing
	flags := flag.NewFlagSet("film", flag.ContinueOnError)
	voicing.declare(flags)
	maxRun := flags.Duration("max-run", 15*time.Minute, "the longest this run may take")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 1 {
		return fault.Errorf("%s", usage)
	}
	ctx, cancel := context.WithTimeout(ctx, *maxRun)
	defer cancel()

	loaded, err := script.Load(ctx, flags.Arg(0))
	if err != nil {
		return err
	}
	ctx = ioc.WithProvided(voicing.provider()(ctx, loaded), ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()))
	plannedScreens, err := film.Plan(ctx)
	if err != nil {
		return err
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
	if err := film.Shoot(ioc.WithProvided(ctx, ioc.As[film.ScreenPlayer](filmedBrowser)), plannedScreens); err != nil {
		return fault.Coalesce(err, context.Cause(ctx))
	}
	log.Printf("wrote %s", loaded.Moviefilm.Output)
	return nil
}

func previewFilm(ctx context.Context, arguments []string) error {
	var voicing _Voicing
	flags := flag.NewFlagSet("preview", flag.ContinueOnError)
	voicing.declare(flags)
	port := flags.Int("port", previewPort, "the port the preview is served on; 0 picks a free one")
	noOpen := flags.Bool("no-open", false, "do not open the preview in the browser")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 1 {
		return fault.Errorf("%s", usage)
	}
	return serveStudio(ctx, _Serving{
		scriptPath: flags.Arg(0),
		port:       *port,
		open:       studio.Open,
		provide:    voicing.provider(),
		announce: func(address string) {
			log.Printf("preview at %s", address)
			if !*noOpen {
				exec.Command("open", address).Start()
			}
		},
	})
}

func controlFilm(ctx context.Context, arguments []string) error {
	flags := flag.NewFlagSet("control", flag.ContinueOnError)
	port := flags.Int("port", controlPort, "the port the control is served on; 0 picks a free one")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 1 {
		return fault.Errorf("%s", usage)
	}
	return serveStudio(ctx, _Serving{
		scriptPath: flags.Arg(0),
		port:       *port,
		open:       studio.Open,
		provide:    _Voicing{rehearse: true}.provider(),
		announce: func(address string) {
			log.Printf("control at %s\n\n%s", address, studio.Help)
		},
	})
}

func takeFilm(ctx context.Context, arguments []string) error {
	var voicing _Voicing
	flags := flag.NewFlagSet("take", flag.ContinueOnError)
	voicing.declare(flags)
	port := flags.Int("port", takePort, "the port the take is served on; 0 picks a free one")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 1 {
		return fault.Errorf("%s", usage)
	}
	provideVoices := voicing.provider()
	return serveStudio(ctx, _Serving{
		scriptPath: flags.Arg(0),
		port:       *port,
		open:       studio.OpenTake,
		provide: func(ctx context.Context, loaded script.Script) context.Context {
			return ioc.WithProvided(provideVoices(ctx, loaded), ioc.As[film.FilmAssembler](ffmpeg.NewFilmAssembler()))
		},
		announce: func(address string) {
			log.Printf("take at %s\n\n%s", address, studio.Help)
		},
	})
}

type _Serving struct {
	scriptPath string
	port       int
	open       func(context.Context, studio.Opening) (*studio.Studio, error)
	provide    func(context.Context, script.Script) context.Context
	announce   func(address string)
}

func serveStudio(ctx context.Context, serving _Serving) error {
	scriptPath, err := filepath.Abs(serving.scriptPath)
	if err != nil {
		return fault.Wrap(err, "finding the script")
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", serving.port))
	if err != nil {
		return fault.Wrap(err, "the port is taken; name another with --port")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	opened, err := serving.open(ctx, studio.Opening{ScriptPath: scriptPath, Provide: serving.provide})
	if err != nil {
		return err
	}
	defer opened.Close()
	handler, err := opened.Handler()
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler}
	context.AfterFunc(ctx, func() { server.Close() })
	serving.announce("http://" + listener.Addr().String())
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return fault.Wrap(err, "serving the studio")
	}
	return nil
}
