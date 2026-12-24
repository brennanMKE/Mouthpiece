// Package mouthpiece is the HTTP side of Mouthpiece: it checks requests, puts
// them in a queue and hands them to a speech engine.
package mouthpiece

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// DefaultMaxChars is about three minutes of speech.
const DefaultMaxChars = 2000

// ErrNoSpeech means the text has nothing in it that can be said.
var ErrNoSpeech = errors.New("nothing to say")

type Input struct {
	Text     string
	Language string
	Voice    string // female or male
	Format   string // mp3 or wav
}

type Result struct {
	Audio     []byte
	Duration  float64 // seconds
	ElapsedMS int64
}

type Engine interface {
	Speak(context.Context, Input) (Result, error)
}

type EngineInfo struct {
	Model     string   `json:"model"`
	Engine    string   `json:"engine"`
	Languages []string `json:"languages"`
	// The voices each language really has. For another one, the engine uses one of these.
	LanguageVoices map[string][]string `json:"language_voices"`
	Formats        []string            `json:"formats"`
}

type Config struct {
	Version  string
	MaxChars int
	Tokens   func() [][sha256.Size]byte // the hashes that count now; unused with NoAuth
	NoAuth   bool
	Queue    int
	Info     EngineInfo
	Logger   *slog.Logger
}

var (
	voices     = []string{"female", "male"}
	mediaTypes = map[string]string{"mp3": "audio/mpeg", "wav": "audio/wav"}
)

func NewHandler(config Config, engine Engine) http.Handler {
	queue := queue{limit: config.Queue}
	metrics := metrics{errors: make(map[string]uint64)}
	mux := http.NewServeMux()
	registerUI(mux, config)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok "+config.Version+"\n")
	})
	mux.HandleFunc("GET /v1/info", func(w http.ResponseWriter, r *http.Request) {
		if !config.checkAuth(w, r) {
			writeError(w, unauthorized)
			return
		}
		running, depth := queue.state()
		writeJSON(w, http.StatusOK, struct {
			EngineInfo
			Voices     []string `json:"voices"`
			MaxChars   int      `json:"max_chars"`
			Running    bool     `json:"running"`
			QueueDepth int      `json:"queue_depth"`
			QueueLimit int      `json:"queue_limit"`
		}{config.Info, voices, config.MaxChars, running, depth, config.Queue})
	})
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, r *http.Request) {
		if !config.checkAuth(w, r) {
			writeError(w, unauthorized)
			return
		}
		writeJSON(w, http.StatusOK, metrics.snapshot())
	})
	mux.HandleFunc("POST /v1/speak", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		start := time.Now()
		input, result, problem := speak(w, r, config, engine, &queue)
		result.ElapsedMS = time.Since(start).Milliseconds()
		metrics.record(problem, result)
		status, code := http.StatusOK, "ok"
		if problem != nil {
			status, code = problem.Status, problem.Code
		}
		if config.Logger != nil {
			// Never log the text: it is somebody's conversation.
			config.Logger.Info("speak", "status", status, "code", code, "elapsed_ms", result.ElapsedMS, "duration_s", result.Duration)
		}
		if problem != nil {
			writeError(w, problem)
			return
		}
		w.Header().Set("Content-Type", mediaTypes[input.Format])
		w.Header().Set("Content-Length", strconv.Itoa(len(result.Audio)))
		w.Header().Set("Mouthpiece-Duration", strconv.FormatFloat(result.Duration, 'f', 3, 64))
		w.Header().Set("Mouthpiece-Elapsed-Ms", strconv.FormatInt(result.ElapsedMS, 10))
		_, _ = w.Write(result.Audio)
	})
	return mux
}

func (config Config) checkAuth(w http.ResponseWriter, r *http.Request) bool {
	if config.NoAuth || authorized(r.Header.Get("Authorization"), config.Tokens()) {
		return true
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	return false
}

func speak(w http.ResponseWriter, r *http.Request, config Config, engine Engine, q *queue) (Input, Result, *requestError) {
	if !config.checkAuth(w, r) {
		return Input{}, Result{}, unauthorized
	}
	input, problem := parseInput(w, r, config)
	if problem != nil {
		return input, Result{}, problem
	}
	ticket, err := q.admit(r.Context())
	if err != nil {
		if errors.Is(err, errQueueFull) {
			w.Header().Set("Retry-After", "1")
			return input, Result{}, busy
		}
		return input, Result{}, unavailable
	}
	defer q.release(ticket)
	if err := ticket.wait(r.Context()); err != nil {
		return input, Result{}, unavailable
	}
	result, err := engine.Speak(r.Context(), input)
	switch {
	case errors.Is(err, ErrNoSpeech):
		return input, Result{}, noSpeech
	case err != nil:
		if config.Logger != nil && r.Context().Err() == nil {
			config.Logger.Error("engine", "error", err)
		}
		return input, Result{}, unavailable
	}
	return input, result, nil
}

func parseInput(w http.ResponseWriter, r *http.Request, config Config) (Input, *requestError) {
	// JSON may escape a character in up to 12 bytes.
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, int64(config.MaxChars)*12+4096))
	var body struct {
		Text     string `json:"text"`
		Language string `json:"language"`
		Voice    string `json:"voice"`
		Format   string `json:"format"`
	}
	if err := decoder.Decode(&body); err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			return Input{}, tooLarge
		}
		return Input{}, badRequest
	}
	input := Input{Text: strings.TrimSpace(body.Text), Language: body.Language, Voice: body.Voice, Format: body.Format}
	if input.Voice == "" {
		input.Voice = "female"
	}
	if input.Format == "" {
		input.Format = "mp3"
	}
	switch {
	case !slices.Contains(config.Info.Languages, input.Language),
		!slices.Contains(voices, input.Voice), mediaTypes[input.Format] == "":
		return input, badRequest
	case !slices.Contains(config.Info.Formats, input.Format):
		return input, noFormat
	case input.Text == "":
		return input, noSpeech
	case utf8.RuneCountInString(input.Text) > config.MaxChars:
		return input, tooLarge
	}
	return input, nil
}

func authorized(header string, tokens [][sha256.Size]byte) bool {
	fields := strings.Fields(header)
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return false
	}
	hash := sha256.Sum256([]byte(fields[1]))
	match := 0
	for _, token := range tokens {
		match |= subtle.ConstantTimeCompare(hash[:], token[:])
	}
	return match == 1
}

type requestError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

var (
	badRequest   = &requestError{400, "bad_request", "Invalid JSON, language, voice, or format."}
	noFormat     = &requestError{400, "format_unavailable", "This server can't make that format. Its owner can install FFmpeg for MP3; WAV always works."}
	unauthorized = &requestError{401, "unauthorized", "A valid bearer token is required."}
	tooLarge     = &requestError{413, "too_large", "The text is longer than the configured limit."}
	noSpeech     = &requestError{422, "no_speech", "The text has nothing to say aloud."}
	busy         = &requestError{503, "busy", "The speech queue is full."}
	unavailable  = &requestError{503, "unavailable", "Speech engine unavailable."}
)

func writeError(w http.ResponseWriter, problem *requestError) {
	writeJSON(w, problem.Status, struct {
		Error *requestError `json:"error"`
	}{problem})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
