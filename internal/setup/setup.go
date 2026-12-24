// Package setup installs Mouthpiece for one person, without anything that a new
// Mac doesn't have: it gets Python, the packages and the model by itself, and
// tells another program how far it is.
package setup

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mouthpiece/internal/fetch"
	"mouthpiece/internal/pokka"
)

const oldestMacOS = 14 // for the pinned numpy; also in scripts/update-runtime.py

// runtimeList is made by scripts/update-runtime.py.
//
//go:embed runtime.txt
var runtimeList string

// Error has a code for programs and a message for people.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// Step is a part of the work, with the bytes that it still has to download.
type Step struct {
	ID    string `json:"id"`
	Bytes int64  `json:"bytes"`
}

// Event is a line of the output with --json.
type Event struct {
	Event   string `json:"event"`
	Steps   []Step `json:"steps,omitempty"`
	Step    string `json:"step,omitempty"`
	Done    *int64 `json:"done,omitempty"`
	Total   *int64 `json:"total,omitempty"`
	URL     string `json:"url,omitempty"`
	Version string `json:"version,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Setup is one installation. New fills it in; tests change it.
type Setup struct {
	Version string // of this program
	Program string // this program's file
	Home    string // Application Support/Mouthpiece
	Models  string
	Logs    string
	Plist   string
	Report  func(Event)

	service service
	client  *fetch.Client
	assets  []asset
	model   []fetch.File
	check   func(ctx context.Context, python string) error
	patient time.Duration // how long the server may take to start
}

type asset struct {
	step string
	fetch.File
}

func New(version string, report func(Event)) (*Setup, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if program, err = filepath.EvalSymlinks(program); err != nil {
		return nil, err
	}
	s := &Setup{
		Version: version, Program: program, Report: report,
		Home:    filepath.Join(home, "Library", "Application Support", "Mouthpiece"),
		Models:  filepath.Join(home, ".cache", "mouthpiece", "models"),
		Logs:    filepath.Join(home, "Library", "Logs", "mouthpiece"),
		Plist:   filepath.Join(home, "Library", "LaunchAgents", Label+".plist"),
		service: launchd{}, client: fetch.New(), check: importPokka, patient: 90 * time.Second,
	}
	for _, line := range strings.Split(strings.TrimSpace(runtimeList), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		var a asset
		if _, err := fmt.Sscanf(line, "%64s %d %s %s", &a.Hash, &a.Size, &a.step, &a.URL); err != nil {
			return nil, fmt.Errorf("bad line in the runtime list: %q", line)
		}
		a.Path = filepath.Join(s.Home, "downloads", path.Base(a.URL))
		s.assets = append(s.assets, a)
	}
	return s, nil
}

func (s *Setup) tokens() string { return filepath.Join(s.Home, "tokens.txt") }
func (s *Setup) binary() string { return filepath.Join(s.Home, "bin", "mouthpiece") }

// runtime is a folder for exactly this list of files.
func (s *Setup) runtime() string {
	sum := sha256.New()
	for _, a := range s.assets {
		fmt.Fprintln(sum, a.Hash)
	}
	return filepath.Join(s.Home, "runtime", fmt.Sprintf("%x", sum.Sum(nil))[:12])
}

func (s *Setup) python() string { return filepath.Join(s.runtime(), "python", "bin", "python3") }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// prepare finds out what is installed, and where the model belongs.
func (s *Setup) prepare(ctx context.Context) (installed []string, err error) {
	if installed, err = readArguments(ctx, s.Plist); err != nil {
		return nil, err
	}
	if models := argument(installed, "--model-dir"); models != "" {
		s.Models = models
	}
	if s.model == nil {
		s.model, err = pokka.Files(s.Models)
	}
	return installed, err
}

func (s *Setup) steps() []Step {
	steps := []Step{{ID: "python"}, {ID: "packages"}, {ID: "model"}, {ID: "start"}}
	if !exists(s.runtime()) {
		for _, a := range s.assets {
			i := 0
			if a.step == "packages" {
				i = 1
			}
			steps[i].Bytes += a.Missing()
		}
	}
	for _, f := range s.model {
		steps[2].Bytes += f.Missing()
	}
	return steps
}

// Plan reports what would be downloaded, and changes nothing.
func (s *Setup) Plan(ctx context.Context) error {
	if err := supported(); err != nil {
		return err
	}
	if _, err := s.prepare(ctx); err != nil {
		return classify(ctx, err)
	}
	s.Report(Event{Event: "plan", Steps: s.steps()})
	return nil
}

// Run installs or updates. The installed server stays as it is until everything
// that the new one needs is there, and comes back if the new one doesn't start.
func (s *Setup) Run(ctx context.Context) error {
	return classify(ctx, s.run(ctx))
}

func (s *Setup) run(ctx context.Context) error {
	if err := supported(); err != nil {
		return err
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	installed, err := s.prepare(ctx)
	if err != nil {
		return err
	}
	address := argument(installed, "--addr")
	if address == "" {
		address = "127.0.0.1:8091"
	}
	if version := installedVersion(ctx, s.binary()); newer(version, s.Version) {
		// A newer server that works is as good.
		if url := localURL(address); s.answers(ctx, url, version) {
			s.Report(Event{Event: "done", URL: url, Version: version})
			return nil
		}
		return &Error{"newer_installed", fmt.Sprintf("Mouthpiece %s is installed, which is newer than %s, but it doesn't answer.", version, s.Version)}
	}
	loaded := s.service.Loaded(ctx)
	if !loaded && !portFree(address) {
		return &Error{"port_in_use", "Another program is using " + address + ", which Mouthpiece needs."}
	}

	steps := s.steps()
	s.Report(Event{Event: "plan", Steps: steps})
	if err := s.enoughSpace(steps); err != nil {
		return err
	}
	if err := s.getRuntime(ctx, steps); err != nil {
		return err
	}
	progress := s.progress("model", steps[2].Bytes)
	for _, f := range s.model {
		if err := s.client.Get(ctx, f, progress.add); err != nil {
			return err
		}
	}
	progress.finish()
	progress = s.progress("start", 0)
	if err := ctx.Err(); err != nil {
		return err
	}
	url, err := s.start(ctx, installed, address, loaded)
	if err != nil {
		return err
	}
	progress.finish()
	s.clean()
	s.Report(Event{Event: "done", URL: url, Version: s.Version})
	return nil
}

func (s *Setup) lock() (func(), error) {
	if err := os.MkdirAll(s.Home, 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(s.Home, "setup.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, &Error{"busy", "Another setup of Mouthpiece is running."}
	}
	return func() { file.Close() }, nil
}

func (s *Setup) enoughSpace(steps []Step) error {
	need := steps[2].Bytes + 50<<20
	if !exists(s.runtime()) {
		need += steps[0].Bytes + steps[1].Bytes
		for _, a := range s.assets {
			need += 4 * a.Size // unpacked
		}
	}
	var disk syscall.Statfs_t
	if err := syscall.Statfs(s.Home, &disk); err != nil {
		return err
	}
	if free := int64(disk.Bavail) * int64(disk.Bsize); free < need {
		return &Error{"disk_full", fmt.Sprintf("Mouthpiece needs %d MB of free space, and there are %d MB.", need>>20, free>>20)}
	}
	return nil
}

func (s *Setup) getRuntime(ctx context.Context, steps []Step) error {
	if exists(s.runtime()) {
		s.progress("python", 0).finish()
		s.progress("packages", 0).finish()
		return nil
	}
	partial := s.runtime() + ".partial"
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	if err := os.MkdirAll(partial, 0755); err != nil {
		return err
	}
	defer os.RemoveAll(partial)
	for i, step := range []string{"python", "packages"} {
		progress := s.progress(step, steps[i].Bytes)
		for _, a := range s.assets {
			if a.step != step {
				continue
			}
			err := s.client.Get(ctx, a.File, progress.add)
			if err == nil && step == "python" {
				err = unpackTar(ctx, a.Path, partial)
			} else if err == nil {
				err = unpackWheel(ctx, a.Path, filepath.Join(partial, "python", "lib", "python3.12", "site-packages"))
			}
			if err != nil {
				return err
			}
		}
		progress.finish()
	}
	if err := s.check(ctx, filepath.Join(partial, "python", "bin", "python3")); err != nil {
		return err
	}
	return os.Rename(partial, s.runtime())
}

// importPokka also makes Python compile the packages, for a quick first start.
func importPokka(ctx context.Context, python string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, python, "-I", "-c", "import pokka").CombinedOutput(); err != nil {
		if len(out) > 500 {
			out = out[len(out)-500:]
		}
		return fmt.Errorf("the new Python can't load pokka-tts: %w: %s", err, out)
	}
	return nil
}

// start switches to the new version, or back to the old one.
func (s *Setup) start(ctx context.Context, installed []string, address string, loaded bool) (string, error) {
	for _, folder := range []string{filepath.Dir(s.binary()), s.Logs} {
		if err := os.MkdirAll(folder, 0700); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(filepath.Dir(s.Plist), 0755); err != nil {
		return "", err
	}
	// The token command has its own lock, and never makes an empty file itself.
	tokens := argument(installed, "--tokens-file")
	if tokens == "" {
		tokens = s.tokens()
	}
	if file, err := os.OpenFile(tokens, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); err == nil {
		file.Close()
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	advertise := argument(installed, "--advertise")
	if advertise == "" {
		advertise = "auto"
	}
	arguments := []string{s.binary(), "serve", "--addr", address, "--tokens-file", tokens,
		"--python", s.python(), "--ffmpeg", findFFmpeg(installed), "--model-dir", s.Models, "--advertise", advertise}
	plist := launchAgent(arguments, s.Home, filepath.Join(s.Logs, "stdout.log"), filepath.Join(s.Logs, "stderr.log"))

	url := localURL(address)
	if old, err := os.ReadFile(s.Plist); err == nil && loaded && string(old) == string(plist) && sameFile(s.Program, s.binary()) &&
		s.answers(ctx, url, s.Version) {
		return url, nil // nothing to change
	}

	changes := []*replacement{{path: s.binary(), mode: 0755}, {path: s.Plist, mode: 0600}}
	for _, c := range changes {
		defer c.discard()
	}
	program, err := os.Open(s.Program)
	if err != nil {
		return "", err
	}
	defer program.Close()
	if err := changes[0].stage(program); err != nil {
		return "", err
	}
	if err := changes[1].stage(strings.NewReader(string(plist))); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	// From here on, being asked to stop means going back to what was there.
	err = s.service.Unload(ctx)
	for _, c := range changes {
		if err == nil {
			err = c.apply()
		}
	}
	if err == nil {
		err = s.service.Load(ctx, s.Plist)
	}
	if err == nil {
		err = s.await(ctx, url)
	}
	if err == nil {
		return url, nil
	}
	back, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	_ = s.service.Unload(back)
	for _, c := range changes {
		err = errors.Join(err, c.revert())
	}
	if loaded {
		if backErr := s.service.Load(back, s.Plist); backErr != nil {
			err = errors.Join(err, fmt.Errorf("the previous version could not be started again: %w", backErr))
		}
	}
	return "", err
}

func (s *Setup) answers(ctx context.Context, url, version string) bool {
	got, err := s.service.Version(ctx, url)
	return err == nil && got == version
}

func (s *Setup) await(ctx context.Context, url string) error {
	deadline := time.Now().Add(s.patient)
	for {
		if s.answers(ctx, url, s.Version) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("Mouthpiece did not start; see %s", filepath.Join(s.Logs, "stderr.log"))
		}
		if err := sleep(ctx, 200*time.Millisecond); err != nil {
			return err
		}
	}
}

// clean removes what only an older version needed. The server works without it.
func (s *Setup) clean() {
	_ = os.RemoveAll(filepath.Join(s.Home, "downloads"))
	entries, _ := os.ReadDir(filepath.Join(s.Home, "runtime"))
	for _, entry := range entries {
		if entry.Name() != filepath.Base(s.runtime()) {
			_ = os.RemoveAll(filepath.Join(s.Home, "runtime", entry.Name()))
		}
	}
}

// Remove stops the server and takes away what setup added.
func (s *Setup) Remove(ctx context.Context, model, tokens bool) error {
	return classify(ctx, s.remove(ctx, model, tokens))
}

func (s *Setup) remove(ctx context.Context, model, tokens bool) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := s.prepare(ctx); err != nil {
		return err
	}
	if err := s.service.Unload(ctx); err != nil {
		return err
	}
	paths := []string{s.Plist, filepath.Join(s.Home, "bin"), filepath.Join(s.Home, "runtime"), filepath.Join(s.Home, "downloads"), s.Logs}
	if tokens {
		paths = append(paths, s.tokens(), s.tokens()+".lock")
	}
	if model {
		paths = append(paths, filepath.Join(s.Models, pokka.DefaultModel))
	}
	paths = append(paths, filepath.Join(s.Home, "setup.lock"))
	for _, path := range paths {
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	_ = os.Remove(s.Home) // only if it is empty
	if parent := filepath.Dir(s.Models); model && filepath.Base(parent) == "mouthpiece" {
		_ = os.Remove(s.Models) // the same
		_ = os.Remove(parent)
	}
	s.Report(Event{Event: "done"})
	return nil
}

func supported() error {
	version, err := syscall.Sysctl("kern.osproductversion")
	major, _, _ := strings.Cut(version, ".")
	number, _ := strconv.Atoi(major)
	if err != nil || runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || number < oldestMacOS {
		return &Error{"unsupported", fmt.Sprintf("Mouthpiece needs a Mac with Apple silicon and macOS %d or later.", oldestMacOS)}
	}
	return nil
}

func classify(ctx context.Context, err error) error {
	var known *Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &known):
		return known
	case ctx.Err() != nil:
		return &Error{"cancelled", "Setup was stopped. It can go on from here later."}
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return &Error{"disk_full", "The disk is full."}
	case errors.Is(err, fetch.ErrOffline):
		return &Error{"offline", "The download stopped, because the server can't be reached. Setup can go on from here later."}
	case errors.Is(err, fetch.ErrChecksum):
		return &Error{"checksum", "A downloaded file was not what it should be, so it was not used."}
	}
	return &Error{"failed", err.Error()}
}

func installedVersion(ctx context.Context, binary string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binary, "version").Output()
	if err != nil {
		return "" // not installed, or from before this command
	}
	return strings.TrimSpace(string(out))
}

// newer compares versions such as 0.2.0 and 0.2.0-dev, which comes before it.
func newer(a, b string) bool {
	parse := func(version string) (parts [4]int, ok bool) {
		version, pre, isPre := strings.Cut(version, "-")
		_ = pre
		numbers := strings.Split(version, ".")
		if len(numbers) != 3 {
			return parts, false
		}
		for i, n := range numbers {
			value, err := strconv.Atoi(n)
			if err != nil {
				return parts, false
			}
			parts[i] = value
		}
		if !isPre {
			parts[3] = 1
		}
		return parts, true
	}
	x, okX := parse(a)
	y, okY := parse(b)
	if !okX || !okY {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

// findFFmpeg returns "ffmpeg" if there is none: then the server makes WAV only.
func findFFmpeg(installed []string) string {
	if path := argument(installed, "--ffmpeg"); filepath.IsAbs(path) && exists(path) {
		return path
	}
	for _, path := range []string{"/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg"} {
		if exists(path) {
			return path
		}
	}
	return "ffmpeg"
}

func localURL(address string) string {
	port := address[strings.LastIndex(address, ":")+1:]
	return "http://127.0.0.1:" + port
}

func sameFile(a, b string) bool {
	x, errX := os.Open(a)
	if errX != nil {
		return false
	}
	defer x.Close()
	y, errY := os.Open(b)
	if errY != nil {
		return false
	}
	defer y.Close()
	one, two := sha256.New(), sha256.New()
	_, errX = io.Copy(one, x)
	_, errY = io.Copy(two, y)
	return errX == nil && errY == nil && string(one.Sum(nil)) == string(two.Sum(nil))
}
