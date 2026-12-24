package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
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
	"strings"
	"syscall"
	"time"

	"mouthpiece/internal/mouthpiece"
	"mouthpiece/internal/pokka"
)

const version = "0.1.0-dev"

var (
	//go:embed tone.wav
	toneWAV []byte
	//go:embed tone.mp3
	toneMP3 []byte
)

var logger = slog.New(slog.NewJSONHandler(os.Stderr, nil))

func main() {
	if err := run(os.Args[1:]); err != nil {
		logger.Error("mouthpiece", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: mouthpiece <serve|fetch-model>")
	}
	switch args[0] {
	case "-h", "--help":
		fmt.Println("usage: mouthpiece <serve|fetch-model>")
		return nil
	case "serve":
		return serve(args[1:])
	case "fetch-model":
		return fetchModel(args[1:])
	default:
		return errors.New("unknown command; use mouthpiece --help")
	}
}

func serve(args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := flags.String("addr", envOr("MOUTHPIECE_ADDR", "127.0.0.1:8091"), "HTTP listen address")
	tokenFile := flags.String("tokens-file", os.Getenv("MOUTHPIECE_TOKENS_FILE"), "file containing labeled SHA-256 bearer token hashes")
	maxChars := flags.String("max-chars", envOr("MOUTHPIECE_MAX_CHARS", strconv.Itoa(mouthpiece.DefaultMaxChars)), "maximum characters of text in one request")
	queueLimit := flags.String("queue", envOr("MOUTHPIECE_QUEUE", strconv.Itoa(mouthpiece.DefaultQueue)), "maximum number of waiting requests")
	advertised := flags.String("advertise", envOr("MOUTHPIECE_ADVERTISE", "auto"), "what to announce on the local network: auto, off, or the base URL clients should use")
	noAuth := flags.Bool("insecure-no-auth", false, "disable bearer authentication for local development")
	fake := flags.Bool("fake-engine", false, "use the development stub that makes a short beep")
	ffmpeg := flags.String("ffmpeg", envOr("MOUTHPIECE_FFMPEG", "ffmpeg"), "path to FFmpeg")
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
		config.Tokens, err = readTokens(*tokenFile)
		if err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var engine mouthpiece.Engine = fakeEngine{}
	config.Info = mouthpiece.EngineInfo{Model: "fake", Engine: "fake", Languages: []string{"en", "ko"}}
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

func readTokens(path string) ([][sha256.Size]byte, error) {
	if path == "" {
		return nil, errors.New("set MOUTHPIECE_TOKENS_FILE or pass --tokens-file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open token file: %w", err)
	}
	defer file.Close()

	var tokens [][sha256.Size]byte
	scanner := bufio.NewScanner(file)
	for line := 1; scanner.Scan(); line++ {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("invalid token entry on line %d", line)
		}
		var hash [sha256.Size]byte
		if len(fields[0]) != sha256.Size*2 {
			return nil, fmt.Errorf("invalid SHA-256 hash on line %d", line)
		}
		if _, err := hex.Decode(hash[:], []byte(fields[0])); err != nil {
			return nil, fmt.Errorf("invalid SHA-256 hash on line %d", line)
		}
		tokens = append(tokens, hash)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read token file: %w", err)
	}
	if len(tokens) == 0 {
		return nil, errors.New("token file contains no entries")
	}
	return tokens, nil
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
