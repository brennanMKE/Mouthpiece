package main

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// dnsSD registers a service with the system's Bonjour daemon for as long as it runs.
const dnsSD = "/usr/bin/dns-sd"

const repository = "https://github.com/brennanMKE/Mouthpiece"

// Features this server has now, as bits of one number. Clients rely on the
// values: add new ones at the end, and never reuse one.
const (
	featureSpeech  = 1 << iota // real speech, not the development stub
	featureEnglish             // accepts language "en"
	featureKorean              // accepts language "ko"
)

// keepWhileOpen runs a command until it ends or stdin closes. The server holds
// the other end of stdin, so the command also stops when the server is killed.
// The copy in descriptor 3 is needed because sh gives background jobs /dev/null.
const keepWhileOpen = `exec 3<&0
"$@" 3<&- & child=$!
(read _ <&3; kill "$child") 2>/dev/null & watcher=$!
wait "$child"; status=$?
kill "$watcher" 2>/dev/null
exit "$status"`

// Clients refuse other hosts and paths, so refuse them here, where the owner
// sees it. Each also has to fit in a TXT string of 255 bytes.
var (
	hostPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,240}$`)
	pathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~/-]{0,199}$`)
)

// advertisement is what clients on the local network can discover. Everyone
// there can read it, so it must never say anything about the tokens.
type advertisement struct {
	Port   int
	Scheme string
	Host   string // empty means this computer's .local name
	Path   string
}

// parseAdvertise reads "auto", "off" or a base URL. The advertisement is nil
// unless it is a URL.
func parseAdvertise(setting string) (auto bool, _ *advertisement, _ error) {
	switch setting {
	case "auto":
		return true, nil, nil
	case "off":
		return false, nil, nil
	}
	invalid := errors.New("invalid advertise setting: use auto, off, or a base URL that other computers can reach")
	base, err := url.Parse(setting)
	if err != nil || base.Scheme != "http" && base.Scheme != "https" ||
		base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return false, nil, invalid
	}
	host := base.Hostname()
	ip := net.ParseIP(host)
	if !hostPattern.MatchString(host) || strings.EqualFold(host, "localhost") ||
		ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return false, nil, invalid
	}
	port := 80
	if base.Scheme == "https" {
		port = 443
	}
	if base.Port() != "" {
		port, err = strconv.Atoi(base.Port())
		if err != nil || port < 1 || port > 65535 {
			return false, nil, invalid
		}
	}
	path := strings.TrimRight(base.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	if !pathPattern.MatchString(path) || strings.Contains(path, "//") || slices.Contains(strings.Split(path, "/"), "..") {
		return false, nil, invalid
	}
	return false, &advertisement{Port: port, Scheme: base.Scheme, Host: host, Path: path}, nil
}

// autoAdvertisement returns nil unless the server listens on all addresses,
// because the .local name can lead to any of them.
func autoAdvertisement(address net.Addr) *advertisement {
	tcp, ok := address.(*net.TCPAddr)
	if !ok || !tcp.IP.IsUnspecified() {
		return nil
	}
	return &advertisement{Port: tcp.Port, Scheme: "http", Path: "/"}
}

func features(fake bool, languages []string) uint64 {
	var bits uint64
	if !fake {
		bits |= featureSpeech
	}
	if slices.Contains(languages, "en") {
		bits |= featureEnglish
	}
	if slices.Contains(languages, "ko") {
		bits |= featureKorean
	}
	return bits
}

// buildCommit is the commit that Go recorded in this program, or empty.
func buildCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return commitFrom(info.Settings)
}

func commitFrom(settings []debug.BuildSetting) string {
	values := map[string]string{}
	for _, setting := range settings {
		values[setting.Key] = setting.Value
	}
	commit := values["vcs.revision"]
	if len(commit) > 12 {
		commit = commit[:12]
	}
	if commit != "" && values["vcs.modified"] == "true" {
		commit += "-dirty"
	}
	return commit
}

func (ad advertisement) arguments(noAuth bool, features uint64, commit string) []string {
	auth := "bearer"
	if noAuth {
		auth = "none"
	}
	// An empty name means the computer's name.
	arguments := []string{"-R", "", "_mouthpiece._tcp", "local", strconv.Itoa(ad.Port),
		"txtvers=1", "scheme=" + ad.Scheme, "path=" + ad.Path}
	if ad.Host != "" {
		arguments = append(arguments, "host="+ad.Host)
	}
	arguments = append(arguments, "api=1", "auth="+auth, "features="+strconv.FormatUint(features, 10),
		"name=Mouthpiece", "version="+version)
	if commit != "" {
		arguments = append(arguments, "commit="+commit)
	}
	return append(arguments, "repo="+repository)
}

// advertise runs the command until ctx ends. The returned channel closes when
// the command has stopped. A failure is only logged: the server works without it.
func advertise(ctx context.Context, command string, arguments []string) <-chan struct{} {
	done := make(chan struct{})
	cmd := exec.Command("/bin/sh", append([]string{"-c", keepWhileOpen, "sh", command}, arguments...)...)
	// In its own process group, so that Control-C reaches only the server.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		logger.Error("advertise", "error", err)
		close(done)
		return done
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	go func() {
		defer close(done)
		select {
		case err := <-exited:
			if ctx.Err() == nil {
				logger.Error("advertising stopped", "error", err)
			}
		case <-ctx.Done():
			_ = stdin.Close()
			select {
			case <-exited:
			case <-time.After(2 * time.Second):
				logger.Error("advertising did not stop")
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		}
	}()
	return done
}
