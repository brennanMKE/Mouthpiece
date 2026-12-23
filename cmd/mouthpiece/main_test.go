package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadTokens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens")
	hash := strings.Repeat("ab", 32)
	for content, want := range map[string]int{
		"# clients\n\n" + hash + " website\n": 1,
		"":                                    -1,
		hash + "\n":                           -1,
		"abc website\n":                       -1,
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		tokens, err := readTokens(path)
		if want < 0 && err == nil || want >= 0 && (err != nil || len(tokens) != want) {
			t.Errorf("%q: %d tokens, %v", content, len(tokens), err)
		}
	}
}
