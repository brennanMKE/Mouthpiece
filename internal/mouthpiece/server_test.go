package mouthpiece

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type engineFunc func(context.Context, Input) (Result, error)

func (f engineFunc) Speak(ctx context.Context, in Input) (Result, error) { return f(ctx, in) }

func handler(engine engineFunc, change func(*Config)) http.Handler {
	config := Config{
		Version: "test", MaxChars: 20, Queue: 1, Tokens: func() [][32]byte { return [][32]byte{sha256.Sum256([]byte("secret"))} },
		Info: EngineInfo{Model: "m", Engine: "e", Languages: []string{"en", "ko"}, LanguageVoices: map[string][]string{"en": {"female", "male"}, "ko": {"female", "male"}}, Formats: []string{"mp3", "wav"}},
	}
	if change != nil {
		change(&config)
	}
	return NewHandler(config, engine)
}

func post(h http.Handler, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/v1/speak", strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func code(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error.Message == "" {
		t.Fatalf("bad error body %q: %v", w.Body, err)
	}
	return body.Error.Code
}

func TestSpeak(t *testing.T) {
	var got Input
	var log bytes.Buffer
	h := handler(func(_ context.Context, in Input) (Result, error) {
		got = in
		return Result{Audio: []byte("sound"), Duration: 1.5}, nil
	}, func(c *Config) { c.Logger = slog.New(slog.NewJSONHandler(&log, nil)) })

	w := post(h, "secret", `{"text":" 안녕하세요 ","language":"ko"}`)
	if w.Code != 200 || w.Body.String() != "sound" || w.Header().Get("Content-Type") != "audio/mpeg" ||
		w.Header().Get("Mouthpiece-Duration") != "1.500" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d %v %q", w.Code, w.Header(), w.Body)
	}
	if want := (Input{"안녕하세요", "ko", "female", "mp3"}); got != want {
		t.Fatalf("engine got %+v, want %+v", got, want)
	}
	if strings.Contains(log.String(), "안녕") || !strings.Contains(log.String(), `"code":"ok"`) {
		t.Fatalf("log: %s", log.String())
	}
	w = post(h, "secret", `{"text":"hi","language":"en","voice":"male","format":"wav"}`)
	if w.Header().Get("Content-Type") != "audio/wav" || got.Voice != "male" {
		t.Fatalf("got %v, %+v", w.Header(), got)
	}
}

func TestRefusals(t *testing.T) {
	h := handler(func(_ context.Context, in Input) (Result, error) {
		if in.Text == "..." {
			return Result{}, ErrNoSpeech
		}
		return Result{}, errors.New("broken")
	}, nil)
	for _, test := range []struct {
		token, body string
		status      int
		code        string
	}{
		{"", `{"text":"hi","language":"en"}`, 401, "unauthorized"},
		{"wrong", `{"text":"hi","language":"en"}`, 401, "unauthorized"},
		{"secret", `nonsense`, 400, "bad_request"},
		{"secret", `{"text":"hi"}`, 400, "bad_request"},
		{"secret", `{"text":"hi","language":"fr"}`, 400, "bad_request"},
		{"secret", `{"text":"hi","language":"en","voice":"robot"}`, 400, "bad_request"},
		{"secret", `{"text":"hi","language":"en","format":"ogg"}`, 400, "bad_request"},
		{"secret", `{"text":"  ","language":"en"}`, 422, "no_speech"},
		{"secret", `{"text":"...","language":"en"}`, 422, "no_speech"},
		{"secret", `{"text":"` + strings.Repeat("가", 21) + `","language":"ko"}`, 413, "too_large"},
		{"secret", `{"text":"` + strings.Repeat("a", 9000) + `","language":"ko"}`, 413, "too_large"},
		{"secret", `{"text":"hi","language":"en"}`, 503, "unavailable"},
	} {
		w := post(h, test.token, test.body)
		if got := code(t, w); w.Code != test.status || got != test.code {
			t.Errorf("%.60s: got %d %s, want %d %s", test.body, w.Code, got, test.status, test.code)
		}
	}
	for _, path := range []string{"/v1/info", "/stats"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 401 {
			t.Errorf("%s without a token: %d", path, w.Code)
		}
	}
}

func TestQueue(t *testing.T) {
	started, finish := make(chan struct{}, 3), make(chan struct{})
	h := handler(func(context.Context, Input) (Result, error) {
		started <- struct{}{}
		<-finish
		return Result{Audio: []byte("x"), Duration: 1}, nil
	}, func(c *Config) { c.NoAuth = true })
	const body = `{"text":"hi","language":"en"}`
	done := make(chan int, 2)
	go func() { done <- post(h, "", body).Code }()
	<-started
	go func() { done <- post(h, "", body).Code }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/info", nil))
		if strings.Contains(w.Body.String(), `"queue_depth":1`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second request never waited")
		}
	}
	w := post(h, "", body)
	if code(t, w) != "busy" || w.Code != 503 || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("got %d %v", w.Code, w.Header())
	}
	close(finish)
	if a, b := <-done, <-done; a != 200 || b != 200 {
		t.Fatalf("got %d and %d", a, b)
	}
}

func TestPages(t *testing.T) {
	h := handler(nil, nil)
	for path, want := range map[string]string{"/healthz": "ok test\n", "/ui/": `id="token"`, "/ui/app.js": "v1/speak", "/ui/style.css": "font"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %.80s", path, w.Code, w.Body)
		}
	}
}

func TestWithoutFFmpeg(t *testing.T) {
	info := EngineInfo{Languages: []string{"en"}, Formats: []string{"wav"}}
	handler := NewHandler(Config{MaxChars: 20, NoAuth: true, Info: info}, wavEngine{})
	for body, want := range map[string]string{
		`{"text":"hi","language":"en"}`:                "format_unavailable",
		`{"text":"hi","language":"en","format":"wav"}`: "sound",
		`{"text":"hi","language":"en","format":"ogg"}`: "bad_request",
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "/v1/speak", strings.NewReader(body)))
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}

type wavEngine struct{}

func (wavEngine) Speak(context.Context, Input) (Result, error) {
	return Result{Audio: []byte("sound")}, nil
}
