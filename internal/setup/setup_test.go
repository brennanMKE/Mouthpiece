package setup

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mouthpiece/internal/fetch"
)

// fake is launchd and the server together. A program is a shell script that
// says its version, and "broken" never starts.
type fake struct {
	plist   string
	loaded  bool
	running string
	loads   int
	onLoad  func()
}

func (f *fake) Loaded(context.Context) bool { return f.loaded }

func (f *fake) Load(ctx context.Context, plist string) error {
	f.loads++
	arguments, err := readArguments(ctx, plist)
	if err != nil || len(arguments) == 0 {
		return errors.New("no job")
	}
	f.loaded, f.running = true, installedVersion(ctx, arguments[0])
	if f.onLoad != nil {
		f.onLoad()
	}
	return nil
}

func (f *fake) Unload(context.Context) error { f.loaded, f.running = false, ""; return nil }

func (f *fake) Version(context.Context, string) (string, error) {
	if f.running == "" || f.running == "9.9.9" {
		return "", errors.New("no answer")
	}
	return f.running, nil
}

func archives() (python, wheel []byte) {
	var tarball bytes.Buffer
	compressed := gzip.NewWriter(&tarball)
	files := tar.NewWriter(compressed)
	content := "#!/bin/sh\n"
	_ = files.WriteHeader(&tar.Header{Name: "python/bin/python3.12", Mode: 0755, Size: int64(len(content)), Typeflag: tar.TypeReg})
	_, _ = files.Write([]byte(content))
	_ = files.WriteHeader(&tar.Header{Name: "python/bin/python3", Linkname: "python3.12", Typeflag: tar.TypeSymlink})
	files.Close()
	compressed.Close()
	var zipped bytes.Buffer
	archive := zip.NewWriter(&zipped)
	w, _ := archive.Create("pokka/__init__.py")
	_, _ = w.Write([]byte("x = 1\n"))
	archive.Close()
	return tarball.Bytes(), zipped.Bytes()
}

type bench struct {
	*Setup
	fake   *fake
	events []Event
	down   atomic.Bool // the download server
	asked  atomic.Int32
}

func newBench(t *testing.T, version string) *bench {
	t.Helper()
	home := t.TempDir()
	b := &bench{}
	python, wheel := archives()
	content := map[string][]byte{"/python.tar.gz": python, "/pokka.whl": wheel, "/model": bytes.Repeat([]byte("m"), 5000)}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.asked.Add(1)
		if b.down.Load() {
			panic(http.ErrAbortHandler)
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content[r.URL.Path]))
	}))
	t.Cleanup(web.Close)
	file := func(name, path string) fetch.File {
		return fetch.File{URL: web.URL + name, Path: path, Size: int64(len(content[name])), Hash: fmt.Sprintf("%x", sha256.Sum256(content[name]))}
	}
	b.Setup = &Setup{Version: version, Program: program(t, home, version),
		Home: filepath.Join(home, "Application Support", "Mouthpiece"), Models: filepath.Join(home, "models"),
		Logs: filepath.Join(home, "Logs"), Plist: filepath.Join(home, "LaunchAgents", "x & y.plist"),
		Report:  func(e Event) { b.events = append(b.events, e) },
		client:  &fetch.Client{HTTP: web.Client(), Stall: time.Second, Pause: time.Millisecond},
		check:   func(_ context.Context, python string) error { _, err := os.Stat(python); return err },
		patient: 50 * time.Millisecond,
	}
	b.assets = []asset{{"python", file("/python.tar.gz", filepath.Join(b.Home, "downloads", "p"))}, {"packages", file("/pokka.whl", filepath.Join(b.Home, "downloads", "w"))}}
	b.model = []fetch.File{file("/model", filepath.Join(b.Models, "pokka-mini", "model"))}
	b.fake = &fake{plist: b.Plist}
	b.service = b.fake
	return b
}

func program(t *testing.T, folder, version string) string {
	t.Helper()
	path := filepath.Join(folder, "program-"+version)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n[ \"$1\" = version ] && echo "+version+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func (b *bench) must(t *testing.T) {
	t.Helper()
	b.events = nil
	if err := b.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if last := b.events[len(b.events)-1]; last.Event != "done" || last.URL != "http://127.0.0.1:8091" || b.fake.running != last.Version {
		t.Fatalf("ended with %+v, running %q", last, b.fake.running)
	}
}

func code(err error) string {
	var known *Error
	if errors.As(err, &known) {
		return known.Code
	}
	return fmt.Sprint(err)
}

func TestInstall(t *testing.T) {
	b := newBench(t, "0.2.0")
	if err := b.Plan(context.Background()); err != nil || len(b.events) != 1 || exists(b.Home) {
		t.Fatalf("plan: %v, %+v", err, b.events)
	}
	plan := b.events[0]
	b.must(t)
	if !reflect.DeepEqual(b.events[0], plan) || plan.Steps[2] != (Step{"model", 5000}) || plan.Steps[0].Bytes == 0 {
		t.Errorf("planned %+v, then %+v", plan, b.events[0])
	}
	done := map[string]int64{}
	for _, e := range b.events {
		if e.Event == "progress" {
			if *e.Done < done[e.Step] || *e.Done > *e.Total {
				t.Errorf("progress went to %d of %d", *e.Done, *e.Total)
			}
			done[e.Step] = *e.Done
		}
	}
	for _, step := range plan.Steps {
		if done[step.ID] != step.Bytes {
			t.Errorf("%s ended at %d of %d", step.ID, done[step.ID], step.Bytes)
		}
	}
	if data, err := os.ReadFile(b.tokens()); err != nil || len(data) != 0 {
		t.Errorf("tokens: %q, %v", data, err)
	}
	if !exists(filepath.Join(b.runtime(), "python/lib/python3.12/site-packages/pokka/__init__.py")) || exists(filepath.Join(b.Home, "downloads")) {
		t.Error("the runtime is not as expected")
	}

	b.asked.Store(0)
	b.fake.loads = 0
	b.must(t)
	if b.asked.Load() != 0 || b.fake.loads != 0 {
		t.Errorf("a second run made %d downloads and %d starts", b.asked.Load(), b.fake.loads)
	}
}

func TestUpdateKeepsSettings(t *testing.T) {
	b := newBench(t, "0.2.0")
	b.must(t)
	if err := os.WriteFile(b.tokens(), []byte("mine\n"), 0600); err != nil {
		t.Fatal(err)
	}
	installed, err := readArguments(context.Background(), b.Plist)
	if err != nil {
		t.Fatal(err)
	}
	installed[len(installed)-1] = "http://name.example/<a>&b"
	if err := os.WriteFile(b.Plist, launchAgent(installed, "/", "/o", "/e"), 0600); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(b.Home, "runtime", "0123456789ab")
	_ = os.MkdirAll(stale, 0755)
	b.Version, b.Program = "0.3.0", program(t, t.TempDir(), "0.3.0")
	b.must(t)
	after, _ := readArguments(context.Background(), b.Plist)
	if !reflect.DeepEqual(after, installed) {
		t.Errorf("settings changed:\n%q\n%q", installed, after)
	}
	if data, _ := os.ReadFile(b.tokens()); string(data) != "mine\n" || exists(stale) {
		t.Errorf("tokens %q, old runtime there: %v", data, exists(stale))
	}

	// An older program leaves a newer server alone, if that works.
	b.Version, b.Program, b.events = "0.2.0", program(t, t.TempDir(), "0.2.0"), nil
	if err := b.Run(context.Background()); err != nil || len(b.events) != 1 || b.events[0].Version != "0.3.0" {
		t.Errorf("newer: %v, %+v", err, b.events)
	}
	b.fake.running = ""
	if err := b.Run(context.Background()); code(err) != "newer_installed" {
		t.Errorf("newer without an answer: %v", err)
	}
}

func TestGoesBack(t *testing.T) {
	b := newBench(t, "0.2.0")
	b.must(t)
	before, _ := os.ReadFile(b.Plist)
	check := func(what, want string, err error) {
		t.Helper()
		after, _ := os.ReadFile(b.Plist)
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(b.binary()), ".setup-*"))
		if code(err) != want || b.fake.running != "0.2.0" || !bytes.Equal(before, after) || len(left) != 0 {
			t.Errorf("%s: %v, running %q, left %q", what, err, b.fake.running, left)
		}
	}
	b.Version, b.Program = "9.9.9", program(t, t.TempDir(), "9.9.9")
	check("doesn't start", "failed", b.Run(context.Background()))

	ctx, stop := context.WithCancel(context.Background())
	b.patient = time.Minute
	b.fake.onLoad = stop
	check("stopped", "cancelled", b.Run(ctx))
}

func TestFirstInstallThatFails(t *testing.T) {
	b := newBench(t, "9.9.9")
	if err := b.Run(context.Background()); code(err) != "failed" || b.fake.loaded || exists(b.Plist) || exists(b.binary()) {
		t.Errorf("%v, loaded %v", err, b.fake.loaded)
	}
}

func TestErrors(t *testing.T) {
	b := newBench(t, "0.2.0")
	b.down.Store(true)
	if err := b.Run(context.Background()); code(err) != "offline" || exists(b.Plist) {
		t.Errorf("offline: %v", err)
	}
	b.down.Store(false)
	unlock, err := b.lock()
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Run(context.Background()); code(err) != "busy" {
		t.Errorf("busy: %v", err)
	}
	unlock()
	good := b.assets[1].Hash
	b.assets[1].Hash = strings.Repeat("0", 64)
	if err := b.Run(context.Background()); code(err) != "checksum" {
		t.Errorf("checksum: %v", err)
	}
	b.assets[1].Hash = good
	b.assets[0].Size = 1 << 50
	if err := b.Run(context.Background()); code(err) != "disk_full" {
		t.Errorf("disk: %v", err)
	}
}

func TestRemove(t *testing.T) {
	b := newBench(t, "0.2.0")
	b.must(t)
	if err := b.Remove(context.Background(), false, false); err != nil {
		t.Fatal(err)
	}
	if b.fake.loaded || exists(b.Plist) || exists(b.runtime()) || !exists(b.tokens()) || !b.model[0].Present() {
		t.Error("removed too much or too little")
	}
	if err := b.Remove(context.Background(), true, true); err != nil || exists(b.Home) || exists(b.model[0].Path) {
		t.Errorf("something is left, %v", err)
	}
}

func TestNewer(t *testing.T) {
	order := []string{"0.1.0", "0.2.0-dev", "0.2.0", "0.10.0", "1.0.0"}
	for i, a := range order {
		for j, b := range order {
			if newer(a, b) != (i > j) {
				t.Errorf("newer(%s, %s)", a, b)
			}
		}
	}
	if newer("", "0.1.0") || newer("what", "0.1.0") {
		t.Error("an unknown version counts as newer")
	}
}

func TestUnsafeArchives(t *testing.T) {
	for _, header := range []tar.Header{
		{Name: "../x", Typeflag: tar.TypeReg}, {Name: "/x", Typeflag: tar.TypeReg},
		{Name: "a/x", Linkname: "../../y", Typeflag: tar.TypeSymlink}, {Name: "x", Linkname: "/etc", Typeflag: tar.TypeSymlink},
		{Name: "x", Linkname: "y", Typeflag: tar.TypeLink},
	} {
		path := filepath.Join(t.TempDir(), "a.tar.gz")
		file, _ := os.Create(path)
		compressed := gzip.NewWriter(file)
		w := tar.NewWriter(compressed)
		_ = w.WriteHeader(&header)
		w.Close()
		compressed.Close()
		file.Close()
		if err := unpackTar(context.Background(), path, t.TempDir()); !errors.Is(err, errArchive) {
			t.Errorf("%+v: %v", header, err)
		}
	}
	for _, name := range []string{"../x", "/x", "p.data/scripts/x"} {
		path := filepath.Join(t.TempDir(), "a.whl")
		file, _ := os.Create(path)
		w := zip.NewWriter(file)
		_, _ = w.Create(name)
		w.Close()
		file.Close()
		if err := unpackWheel(context.Background(), path, t.TempDir()); err == nil {
			t.Errorf("%s was unpacked", name)
		}
	}
}

func TestRuntimeList(t *testing.T) {
	s, err := New("0.0.0", nil)
	if err != nil {
		t.Fatal(err)
	}
	steps := map[string]int{}
	for _, a := range s.assets {
		steps[a.step]++
		if a.Size < 1 || !strings.HasPrefix(a.URL, "https://") {
			t.Errorf("bad entry %+v", a)
		}
	}
	if steps["python"] != 1 || steps["packages"] != 5 || len(steps) != 2 {
		t.Errorf("got %v", steps)
	}
}
