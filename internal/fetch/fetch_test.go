package fetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type server struct {
	content  []byte
	requests []string // their Range headers
	handle   func(w http.ResponseWriter, r *http.Request, count int) bool
}

func start(t *testing.T, s *server) (*Client, File) {
	t.Helper()
	s.content = make([]byte, 600<<10)
	rand.New(rand.NewSource(1)).Read(s.content)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests = append(s.requests, r.Header.Get("Range"))
		if s.handle == nil || !s.handle(w, r, len(s.requests)) {
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(s.content))
		}
	}))
	t.Cleanup(web.Close)
	f := File{URL: web.URL, Path: filepath.Join(t.TempDir(), "folder", "file"), Size: int64(len(s.content)),
		Hash: fmt.Sprintf("%x", sha256.Sum256(s.content))}
	return &Client{HTTP: web.Client(), Stall: 300 * time.Millisecond, Pause: time.Millisecond}, f
}

func get(t *testing.T, c *Client, f File, s *server) (total int64) {
	t.Helper()
	if err := c.Get(context.Background(), f, func(n int64) { total += n }); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(f.Path); !bytes.Equal(data, s.content) || !f.Present() || f.Missing() != 0 {
		t.Fatal("wrong content")
	}
	if _, err := os.Stat(f.partial()); err == nil {
		t.Error("the partial file is still there")
	}
	return total
}

// half sends the first part of the content, and then ends the connection.
func (s *server) half(w http.ResponseWriter) bool {
	w.Header().Set("Content-Length", fmt.Sprint(len(s.content)))
	_, _ = w.Write(s.content[:len(s.content)/2])
	w.(http.Flusher).Flush()
	panic(http.ErrAbortHandler)
}

func TestGoesOnAfterABreak(t *testing.T) {
	s := &server{}
	s.handle = func(w http.ResponseWriter, _ *http.Request, count int) bool { return count == 1 && s.half(w) }
	c, f := start(t, s)
	if total := get(t, c, f, s); total != f.Size || len(s.requests) != 2 || s.requests[1] == "" {
		t.Errorf("%d bytes, requests %q", total, s.requests)
	}
	get(t, c, f, s)
	if len(s.requests) != 2 {
		t.Error("downloaded what is there")
	}
}

func TestGoesOnInAnotherRun(t *testing.T) {
	s := &server{}
	c, f := start(t, s)
	put(t, f, s.content[:1000])
	if f.Missing() != f.Size-1000 {
		t.Errorf("missing %d", f.Missing())
	}
	if total := get(t, c, f, s); total != f.Size-1000 || s.requests[0] != "bytes=1000-" {
		t.Errorf("%d bytes, requests %q", total, s.requests)
	}
}

func put(t *testing.T, f File, partial []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.Path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.partial(), partial, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestBadPartStartsAgain(t *testing.T) {
	for name, partial := range map[string][]byte{
		"wrong": bytes.Repeat([]byte("x"), 1000), "too long": make([]byte, 700<<10), "complete but wrong": make([]byte, 600<<10),
	} {
		s := &server{}
		c, f := start(t, s)
		put(t, f, partial)
		missing := f.Missing()
		var total int64
		if err := c.Get(context.Background(), f, func(n int64) { total += n }); err != nil || !f.Present() {
			t.Errorf("%s: %v", name, err)
		}
		// What was counted as there is taken back when it is thrown away.
		if total != missing {
			t.Errorf("%s: progress %d, missing %d", name, total, missing)
		}
	}
}

func TestServerWithoutRanges(t *testing.T) {
	s := &server{}
	s.handle = func(w http.ResponseWriter, _ *http.Request, _ int) bool { _, _ = w.Write(s.content); return true }
	c, f := start(t, s)
	put(t, f, s.content[:1000])
	if total := get(t, c, f, s); total != f.Size-1000 {
		t.Errorf("progress %d", total)
	}
}

func TestStalledServer(t *testing.T) {
	s := &server{}
	s.handle = func(w http.ResponseWriter, r *http.Request, count int) bool {
		if count > 1 {
			return false
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(s.content)))
		_, _ = w.Write(s.content[:1000])
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return true
	}
	c, f := start(t, s)
	get(t, c, f, s)
}

func TestFailures(t *testing.T) {
	s := &server{}
	c, f := start(t, s)
	f.Hash = fmt.Sprintf("%x", sha256.Sum256(nil))
	if err := c.Get(context.Background(), f, nil); !errors.Is(err, ErrChecksum) || f.Present() || len(s.requests) != 2 {
		t.Errorf("wrong hash: %v after %d requests", err, len(s.requests))
	}
	if _, err := os.Stat(f.Path); err == nil {
		t.Error("kept a file that doesn't match")
	}
	s = &server{handle: func(w http.ResponseWriter, _ *http.Request, _ int) bool { w.WriteHeader(404); return true }}
	c, f = start(t, s)
	if err := c.Get(context.Background(), f, nil); err == nil || len(s.requests) != 1 {
		t.Errorf("404: %v after %d requests", err, len(s.requests))
	}
	c, f = start(t, &server{})
	f.URL = "http://127.0.0.1:1"
	if err := c.Get(context.Background(), f, nil); !errors.Is(err, ErrOffline) {
		t.Errorf("no server: %v", err)
	}
}

func TestStopKeepsThePart(t *testing.T) {
	s := &server{}
	c, f := start(t, s)
	ctx, stop := context.WithCancel(context.Background())
	if err := c.Get(ctx, f, func(int64) { stop() }); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if missing := f.Missing(); missing == 0 || missing == f.Size {
		t.Errorf("missing %d", missing)
	}
	get(t, c, f, s)
}
