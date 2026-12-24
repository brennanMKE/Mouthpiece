package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"mouthpiece/internal/mouthpiece"
	"mouthpiece/internal/pokka"
)

const version = "0.2.0-dev"

var (
	//go:embed tone.wav
	toneWAV []byte
	//go:embed tone.mp3
	toneMP3 []byte
)

var logger = slog.New(slog.NewJSONHandler(os.Stderr, nil))

func main() {
	if err := run(os.Args[1:]); err != nil {
		if len(os.Args) > 1 && (os.Args[1] == "token" || os.Args[1] == "setup") { // a person reads this
			if errors.Is(err, errReported) {
				os.Exit(1)
			}
			fmt.Fprintln(os.Stderr, "mouthpiece:", err)
			os.Exit(1)
		}
		logger.Error("mouthpiece", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: mouthpiece <setup|serve|token|fetch-model|version>")
	}
	switch args[0] {
	case "-h", "--help":
		fmt.Println("usage: mouthpiece <setup|serve|token|fetch-model|version>")
		return nil
	case "serve":
		return serve(args[1:])
	case "version":
		fmt.Println(version)
		return nil
	case "setup":
		return setupCommand(args[1:], os.Stdout, os.Stderr)
	case "token":
		return tokenCommand(args[1:], os.Stdout, os.Stderr)
	case "fetch-model":
		return fetchModel(args[1:])
	default:
		return errors.New("unknown command; use mouthpiece --help")
	}
}

func serve(args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := flags.String("addr", envOr("MOUTHPIECE_ADDR", "127.0.0.1:8091"), "HTTP listen address")
	tokenFile := flags.String("tokens-file", os.Getenv("MOUTHPIECE_TOKENS_FILE"), "file of SHA-256 token hashes, from the token command")
	maxChars := flags.String("max-chars", envOr("MOUTHPIECE_MAX_CHARS", strconv.Itoa(mouthpiece.DefaultMaxChars)), "maximum characters of text in one request")
	queueLimit := flags.String("queue", envOr("MOUTHPIECE_QUEUE", strconv.Itoa(mouthpiece.DefaultQueue)), "maximum number of waiting requests")
	advertised := flags.String("advertise", envOr("MOUTHPIECE_ADVERTISE", "auto"), "what to announce on the local network: auto, off, or the base URL clients should use")
	noAuth := flags.Bool("insecure-no-auth", false, "disable bearer authentication for local development")
	fake := flags.Bool("fake-engine", false, "use the development stub that makes a short beep")
	ffmpeg := flags.String("ffmpeg", envOr("MOUTHPIECE_FFMPEG", "ffmpeg"), "path to FFmpeg, which only MP3 needs")
	python := flags.String("python", envOr("MOUTHPIECE_PYTHON", "python3"), "Python interpreter with pokka-tts installed")
	model, modelDir := modelFlags(flags)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 0 {
		return errors.New("serve does not accept positional arguments")
	}
	chars, err := strconv.Atoi(*maxChars)
	if err != nil || chars < 1 || chars > 100000 {
		return errors.New("invalid maximum number of characters")
	}
	queue, err := strconv.Atoi(*queueLimit)
	if err != nil || queue < 0 {
		return errors.New("invalid queue limit")
	}
	auto, ad, err := parseAdvertise(*advertised)
	if err != nil {
		return err
	}
	config := mouthpiece.Config{
		Version: version, MaxChars: chars, NoAuth: *noAuth,
		Queue: queue, Logger: logger,
	}
	if !config.NoAuth {
		tokens, err := openTokens(*tokenFile)
		if err != nil {
			return err
		}
		config.Tokens = tokens.Hashes
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var engine mouthpiece.Engine = fakeEngine{}
	config.Info = mouthpiece.EngineInfo{Model: "fake", Engine: "fake", Languages: []string{"en", "ko"}, LanguageVoices: map[string][]string{"en": {"female", "male"}, "ko": {"female", "male"}}, Formats: []string{"mp3", "wav"}}
	if !*fake {
		worker, err := openEngine(ctx, *ffmpeg, *python, *model, *modelDir)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		defer worker.Close()
		engine = worker
		config.Info = worker.Info()
	}
	server := http.Server{
		Addr: *addr, Handler: mouthpiece.NewHandler(config, engine),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 60 * time.Second,
		IdleTimeout: 60 * time.Second,
	}
	var listen net.ListenConfig
	listener, err := listen.Listen(ctx, "tcp", *addr)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	logger.Info("listening", "address", listener.Addr().String(), "version", version, "engine", config.Info.Engine)
	if auto {
		ad = autoAdvertisement(listener.Addr())
	}
	if ad != nil {
		// Stop advertising as soon as shutdown starts, or if serving fails.
		advertising, withdraw := context.WithCancel(ctx)
		done := advertise(advertising, dnsSD, ad.arguments(config.NoAuth, features(*fake, config.Info.Languages), buildCommit()))
		defer func() {
			withdraw()
			<-done
		}()
		logger.Info("advertising", "port", ad.Port, "scheme", ad.Scheme, "host", ad.Host, "path", ad.Path)
	}
	return serveHTTP(ctx, &server, listener, 30*time.Second)
}

func modelFlags(flags *flag.FlagSet) (model, directory *string) {
	return flags.String("model", envOr("MOUTHPIECE_MODEL", pokka.DefaultModel), "model name"),
		flags.String("model-dir", os.Getenv("MOUTHPIECE_MODEL_DIR"), "model cache root (default ~/.cache/mouthpiece/models)")
}

func fetch(ctx context.Context, model, directory string) (string, error) {
	if directory == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		directory = filepath.Join(home, ".cache", "mouthpiece", "models")
	}
	return pokka.Fetch(ctx, directory, model)
}

func fetchModel(args []string) error {
	flags := flag.NewFlagSet("fetch-model", flag.ContinueOnError)
	model, directory := modelFlags(flags)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("fetch-model does not accept positional arguments")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	path, err := fetch(ctx, *model, *directory)
	if err == nil {
		fmt.Println(path)
	}
	return err
}

func openEngine(ctx context.Context, ffmpeg, python, model, directory string) (*pokka.Engine, error) {
	path, err := fetch(ctx, model, directory)
	if err != nil {
		return nil, err
	}
	startup, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return pokka.Open(startup, ffmpeg, python, path)
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// fakeEngine answers with half a second of a quiet tone.
type fakeEngine struct{}

func (fakeEngine) Speak(_ context.Context, input mouthpiece.Input) (mouthpiece.Result, error) {
	audio := toneWAV
	if input.Format == "mp3" {
		audio = toneMP3
	}
	return mouthpiece.Result{Audio: audio, Duration: 0.5}, nil
}
