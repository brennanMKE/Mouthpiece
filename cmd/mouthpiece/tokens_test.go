package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseTokens(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	for content, want := range map[string]string{
		"# clients\n\n" + hash + " website\n":                      "|website",
		hash + " Shotcaller on the MacBook # created 2026-12-24\n": "2026-12-24|Shotcaller on the MacBook",
		hash + " old style\n":                                      "|old style",
		hash + " a#b # my note\n":                                  "|a#b",
		"":                                                         "",
	} {
		entries, err := parseTokens(strings.NewReader(content))
		got := ""
		for _, entry := range entries {
			got += entry.Created + "|" + entry.Name
		}
		if err != nil || got != want {
			t.Errorf("%q: %q, %v", content, got, err)
		}
	}
	for _, content := range []string{hash + "\n", hash + " # created 2026-12-24\n", "abc website\n", strings.Repeat("zz", 32) + " website\n"} {
		if _, err := parseTokens(strings.NewReader(content)); err == nil || strings.Contains(err.Error(), hash) {
			t.Errorf("%q: %v", content, err)
		}
	}
}

func TestTokenCommands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new folder", "tokens.txt")
	command := func(args ...string) (string, string, error) {
		var stdout, stderr bytes.Buffer
		err := tokenCommand(slices.Insert(args, 1, "--tokens-file", path), &stdout, &stderr)
		return stdout.String(), stderr.String(), err
	}
	out, notes, err := command("create", "Shotcaller on the MacBook")
	token := strings.TrimSpace(out)
	if err != nil || !regexp.MustCompile(`^[0-9a-f]{64}\n$`).MatchString(out) || strings.Contains(notes, token) {
		t.Fatalf("create printed %d bytes, %v", len(out), err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), token) || !strings.HasPrefix(string(data), fmt.Sprintf("%x ", sha256.Sum256([]byte(token)))) {
		t.Error("the file must hold the hash, and never the token")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0600 {
		t.Errorf("mode %v", info.Mode())
	}
	if _, _, err := command("create", "shotcaller", "on  the", "macbook"); err == nil {
		t.Error("the same name was accepted twice")
	}
	if _, _, err := command("create", "Website"); err != nil {
		t.Error(err)
	}
	today := time.Now().Format(time.DateOnly)
	if out, _, err := command("list"); err != nil || out != today+"\tShotcaller on the MacBook\n"+today+"\tWebsite\n" {
		t.Errorf("list: %q, %v", out, err)
	}
	if _, _, err := command("revoke", "Shotcaller"); err == nil {
		t.Error("part of a name was enough")
	}
	for _, name := range []string{"Shotcaller on the MacBook", "Website"} {
		if _, _, err := command("revoke", name); err != nil {
			t.Error(err)
		}
	}
	if out, _, err := command("list"); err != nil || out != "" {
		t.Errorf("list: %q, %v", out, err)
	}
	for _, args := range [][]string{{"create"}, {"revoke"}, {"list", "x"}, {"create", "x # y"}, {"create", "x", "--hash", strings.Repeat("ab", 32)}, {"add", "x"}, {"add", "x", "--hash", "abc"},
		{"add", "x", "--hash", strings.Repeat("ab", 33)}, {"add", "x", "--hash", strings.Repeat("zz", 32)}, {"create", "a\x07b"},
		{"create", strings.Repeat("a", 65)}, {"remove", "x"}} {
		if _, _, err := command(args...); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}

func TestChangeKeepsOtherLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens")
	hash := strings.Repeat("ab", 32)
	before := "# mine\n" + hash + " a\n\n" + hash + " b\n"
	if err := os.WriteFile(path, []byte(before), 0644); err != nil {
		t.Fatal(err)
	}
	if err := revokeToken(path, "a"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "# mine\n\n"+hash+" b\n" {
		t.Errorf("got %q", data)
	}
	if err := os.WriteFile(path, []byte("broken\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := addToken(path, "c", [32]byte{1}); err == nil {
		t.Error("changed a broken file")
	}
}

func TestCreateAtTheSameTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens")
	var group sync.WaitGroup
	for i := range 20 {
		group.Add(1)
		go func() {
			defer group.Done()
			if err := addToken(path, fmt.Sprint("client ", i), [32]byte{byte(i)}); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	data, _ := os.ReadFile(path)
	if entries, err := parseTokens(bytes.NewReader(data)); err != nil || len(entries) != 20 {
		t.Errorf("%d entries, %v", len(entries), err)
	}
}

func TestStoreFollowsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens")
	if _, err := openTokens(path); err == nil {
		t.Error("a missing file was accepted")
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := openTokens(path)
	if err != nil {
		t.Fatal(err)
	}
	expect := func(what string, want int) {
		t.Helper()
		if got := len(store.Hashes()); got != want {
			t.Errorf("%s: %d tokens, want %d", what, got, want)
		}
	}
	expect("empty", 0)
	if err := addToken(path, "a", [32]byte{7}); err != nil {
		t.Fatal(err)
	}
	if hashes := store.Hashes(); len(hashes) != 1 || hashes[0] != [32]byte{7} {
		t.Error("the new token doesn't work")
	}
	good, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte("broken\n"), 0600); err != nil {
		t.Fatal(err)
	}
	expect("broken", 1)
	_ = os.Remove(path)
	expect("missing", 1)
	if err := os.WriteFile(path, good, 0600); err != nil {
		t.Fatal(err)
	}
	expect("back", 1)
	if err := revokeToken(path, "a"); err != nil {
		t.Fatal(err)
	}
	expect("revoked", 0)
}

// One token has to work on several servers.
func TestTokenOnSecondServer(t *testing.T) {
	directory := t.TempDir()
	first, second, output := filepath.Join(directory, "1"), filepath.Join(directory, "2"), filepath.Join(directory, "token")
	name := "Brennan's $HOME 맥"
	var stdout, stderr bytes.Buffer
	if err := tokenCommand([]string{"create", name, "--tokens-file", first, "--output", output}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	token, _ := os.ReadFile(output)
	info, _ := os.Stat(output)
	if len(token) != 65 || info.Mode().Perm() != 0600 || stdout.Len() != 0 || strings.Contains(stderr.String(), strings.TrimSpace(string(token))) {
		t.Errorf("%d bytes, mode %v, printed %q", len(token), info.Mode(), stdout.String())
	}
	// Run the command as it was printed, through a shell.
	line := regexp.MustCompile(`(?m)^  mouthpiece (token add .*)$`).FindStringSubmatch(stderr.String())
	if line == nil {
		t.Fatalf("no command in %q", stderr.String())
	}
	words, err := exec.Command("/bin/sh", "-c", `printf '%s\n' `+line[1]).Output()
	if err != nil {
		t.Fatal(err)
	}
	add := append(strings.Split(strings.TrimSpace(string(words)), "\n")[1:], "--tokens-file", second)
	if err := tokenCommand(add, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(first)
	b, _ := os.ReadFile(second)
	if len(a) == 0 || !bytes.Equal(a, b) {
		t.Errorf("the servers differ: %q, %q", a, b)
	}
	add[1] = "Another name"
	if err := tokenCommand(add, &stdout, &stderr); err == nil {
		t.Error("the same token was accepted under two names")
	}
	if err := tokenCommand([]string{"create", "x", "--tokens-file", first, "--output", output}, &stdout, &stderr); err == nil {
		t.Error("replaced a file")
	}
	unused := filepath.Join(directory, "unused")
	if err := tokenCommand([]string{"create", name, "--tokens-file", first, "--output", unused}, &stdout, &stderr); err == nil {
		t.Error("the same name was accepted twice")
	}
	if _, err := os.Stat(unused); err == nil {
		t.Error("a token that doesn't work was left behind")
	}
}
