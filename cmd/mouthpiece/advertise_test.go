package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParseAdvertise(t *testing.T) {
	for setting, want := range map[string]advertisement{
		"https://speech.example/mouthpiece/": {443, "https", "speech.example", "/mouthpiece"},
		"http://speech.example":              {80, "http", "speech.example", "/"},
		"http://192.0.2.5:8091/":             {8091, "http", "192.0.2.5", "/"},
	} {
		auto, ad, err := parseAdvertise(setting)
		if err != nil || auto || ad == nil || *ad != want {
			t.Errorf("%q: %v, %+v, %v", setting, auto, ad, err)
		}
	}
	for setting, want := range map[string]bool{"auto": true, "off": false} {
		if auto, ad, err := parseAdvertise(setting); auto != want || ad != nil || err != nil {
			t.Errorf("%q: %v, %+v, %v", setting, auto, ad, err)
		}
	}
	for _, setting := range []string{"", "on", "speech.example", "ftp://speech.example", "http://",
		"http://localhost:8091", "http://127.0.0.1:8091", "http://0.0.0.0", "http://[::1]:8091",
		"http://user:secret@speech.example", "http://speech.example?token=x", "http://speech.example:0",
		"http://speech.example:70000", "http://speech.example/" + strings.Repeat("a", 200),
		"http://speech.example/a%20b", "http://speech.example/a//b", "http://speech.example/a/../b", "http://sp%20eech.example"} {
		if _, _, err := parseAdvertise(setting); err == nil {
			t.Errorf("%q was accepted", setting)
		} else if strings.Contains(err.Error(), "secret") {
			t.Error("the error repeats the setting")
		}
	}
}

func TestAutoAdvertisement(t *testing.T) {
	for address, want := range map[string]bool{
		"0.0.0.0": true, "::": true, "127.0.0.1": false, "::1": false, "192.0.2.5": false,
	} {
		ad := autoAdvertisement(&net.TCPAddr{IP: net.ParseIP(address), Port: 8091})
		if (ad != nil) != want {
			t.Errorf("%s: %+v", address, ad)
		}
	}
}

func TestAdvertisementArguments(t *testing.T) {
	got := advertisement{443, "https", "speech.example", "/mouthpiece"}.arguments(false, 7, "0123456789ab")
	want := []string{"-R", "", "_mouthpiece._tcp", "local", "443", "txtvers=1", "scheme=https",
		"path=/mouthpiece", "host=speech.example", "api=1", "auth=bearer", "features=7", "name=Mouthpiece",
		"version=" + version, "commit=0123456789ab", "repo=https://github.com/brennanMKE/Mouthpiece"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	got = advertisement{8091, "http", "", "/"}.arguments(true, 0, "")
	if text := strings.Join(got, " "); !strings.Contains(text, " auth=none features=0 ") ||
		strings.Contains(text, "host=") || strings.Contains(text, "commit=") {
		t.Errorf("got %q", got)
	}
}

// Clients rely on these numbers.
func TestFeatures(t *testing.T) {
	for _, test := range []struct {
		fake      bool
		languages []string
		want      uint64
	}{
		{false, []string{"en", "ko"}, 7}, {true, []string{"en", "ko"}, 6},
		{false, []string{"en"}, 3}, {false, []string{"ko", "xx"}, 5},
	} {
		if got := features(test.fake, test.languages); got != test.want {
			t.Errorf("%+v: got %d", test, got)
		}
	}
}

func TestCommitFrom(t *testing.T) {
	revision := debug.BuildSetting{Key: "vcs.revision", Value: "0123456789abcdef"}
	for want, settings := range map[string][]debug.BuildSetting{
		"":                   {{Key: "vcs.modified", Value: "true"}},
		"0123456789ab":       {revision, {Key: "vcs.modified", Value: "false"}},
		"0123456789ab-dirty": {revision, {Key: "vcs.modified", Value: "true"}},
	} {
		if got := commitFrom(settings); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// fakeDNSSD records its process ID and arguments, then runs until it is stopped.
func fakeDNSSD(t *testing.T, ending string) (command, record string) {
	t.Helper()
	directory := t.TempDir()
	command, record = filepath.Join(directory, "dns-sd"), filepath.Join(directory, "record")
	script := "#!/bin/sh\nprintf '%s\\n' $$ \"$@\" > '" + record + ".new'\nmv '" + record + ".new' '" + record + "'\n" + ending + "\n"
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return command, record
}

func readRecord(t *testing.T, record string) (pid int, arguments []string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if data, err := os.ReadFile(record); err == nil {
			lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			pid, err := strconv.Atoi(lines[0])
			if err != nil {
				t.Fatal(err)
			}
			return pid, lines[1:]
		}
	}
	t.Fatal("the command did not start")
	return 0, nil
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return
		}
	}
	t.Fatal("the command is still running")
}

func TestAdvertiseStopsWithServer(t *testing.T) {
	command, record := fakeDNSSD(t, "exec sleep 60")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	want := []string{"-R", "", "a b", "path=/$HOME"}
	done := advertise(ctx, command, want)
	pid, got := readRecord(t, record)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	stop()
	await(t, done)
	waitGone(t, pid)
}

func TestAdvertiseNoticesFailure(t *testing.T) {
	command, _ := fakeDNSSD(t, "exit 3")
	await(t, advertise(context.Background(), command, nil))
	await(t, advertise(context.Background(), filepath.Join(t.TempDir(), "missing"), nil))
}

// The test runs itself as a server, then kills it without any warning.
func TestAdvertiseStopsWhenServerIsKilled(t *testing.T) {
	if command := os.Getenv("MOUTHPIECE_TEST_ADVERTISE"); command != "" {
		<-advertise(context.Background(), command, nil)
		return
	}
	command, record := fakeDNSSD(t, "exec sleep 60")
	server := exec.Command(os.Args[0], "-test.run=^TestAdvertiseStopsWhenServerIsKilled$")
	server.Env = append(os.Environ(), "MOUTHPIECE_TEST_ADVERTISE="+command)
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	pid, _ := readRecord(t, record)
	_ = server.Process.Kill()
	_ = server.Wait()
	waitGone(t, pid)
}
