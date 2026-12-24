package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Label is the LaunchAgent's, the same as deploy/install.sh uses.
const Label = "local.mouthpiece.server"

// service is what setup asks of the system. Tests replace it.
type service interface {
	Loaded(ctx context.Context) bool
	Load(ctx context.Context, plist string) error
	Unload(ctx context.Context) error
	Version(ctx context.Context, url string) (string, error) // what /healthz says
}

type launchd struct{}

func (launchd) domain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func (l launchd) run(ctx context.Context, arguments ...string) error {
	out, err := exec.CommandContext(ctx, "/bin/launchctl", arguments...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %s", arguments[0], strings.TrimSpace(string(out)))
	}
	return nil
}

func (l launchd) Loaded(ctx context.Context) bool {
	return l.run(ctx, "print", l.domain()+"/"+Label) == nil
}

func (l launchd) Load(ctx context.Context, plist string) error {
	// The old job may still be going away.
	var err error
	for range 24 {
		if err = l.run(ctx, "bootstrap", l.domain(), plist); err == nil {
			return nil
		}
		if waitErr := sleep(ctx, 500*time.Millisecond); waitErr != nil {
			return waitErr
		}
	}
	return err
}

func (l launchd) Unload(ctx context.Context) error {
	if !l.Loaded(ctx) {
		return nil
	}
	if err := l.run(ctx, "bootout", l.domain()+"/"+Label); err != nil && l.Loaded(ctx) {
		// It may answer "in progress" while the server finishes its last request.
		for range 80 {
			if err := sleep(ctx, 500*time.Millisecond); err != nil {
				return err
			}
			if !l.Loaded(ctx) {
				return nil
			}
		}
		return err
	}
	return nil
}

func (launchd) Version(ctx context.Context, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/healthz", nil)
	if err != nil {
		return "", err
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}} // no proxy
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 100))
	if err != nil {
		return "", err
	}
	version, ok := strings.CutPrefix(strings.TrimSpace(string(body)), "ok ")
	if !ok || response.StatusCode != http.StatusOK {
		return "", errors.New("something else answers at " + url)
	}
	return version, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func portFree(address string) bool {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return false
	}
	listener.Close()
	return true
}

// readArguments returns the program arguments of an installed LaunchAgent, or
// nil if there is none.
func readArguments(ctx context.Context, plist string) ([]string, error) {
	if _, err := os.Stat(plist); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	out, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", plist).Output()
	if err != nil {
		return nil, fmt.Errorf("the installed LaunchAgent can't be read: %s", plist)
	}
	var job struct{ ProgramArguments []string }
	if err := json.Unmarshal(out, &job); err != nil {
		return nil, fmt.Errorf("the installed LaunchAgent can't be read: %w", err)
	}
	return job.ProgramArguments, nil
}

// argument returns the value after an option.
func argument(arguments []string, option string) string {
	for i := range arguments {
		if arguments[i] == option && i+1 < len(arguments) {
			return arguments[i+1]
		}
	}
	return ""
}

func launchAgent(arguments []string, home, stdout, stderr string) []byte {
	var b bytes.Buffer
	text := func(value string) string {
		var escaped bytes.Buffer
		_ = xml.EscapeText(&escaped, []byte(value))
		return "<string>" + escaped.String() + "</string>\n"
	}
	b.WriteString(xml.Header + `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    ` + text(Label) + `    <key>ProgramArguments</key>
    <array>
`)
	for _, a := range arguments {
		b.WriteString("        " + text(a))
	}
	b.WriteString(`    </array>
    <key>WorkingDirectory</key>
    ` + text(home) + `    <key>KeepAlive</key>
    <true/>
    <key>ThrottleInterval</key>
    <integer>10</integer>
    <key>ExitTimeOut</key>
    <integer>35</integer>
    <key>StandardOutPath</key>
    ` + text(stdout) + `    <key>StandardErrorPath</key>
    ` + text(stderr) + `</dict>
</plist>
`)
	return b.Bytes()
}
