package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const tokenUsage = `usage: mouthpiece token create <name> [--output FILE]
       mouthpiece token add <name> --hash SHA256
       mouthpiece token list
       mouthpiece token revoke <name>
Each takes --tokens-file FILE. Put quotes around a name with spaces.`

const createdNote = "# created "

// tokenEntry is a line of the token file: "<hash> <name> # created <date>". The
// part from "#" is optional.
type tokenEntry struct {
	Hash    [sha256.Size]byte
	Created string // YYYY-MM-DD, or empty
	Name    string
}

// parseTokenLine returns nil for an empty line or a comment.
func parseTokenLine(line string) (*tokenEntry, error) {
	fields := strings.Fields(line)
	if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
		return nil, nil
	}
	if len(fields) < 2 {
		return nil, errors.New("invalid token entry")
	}
	var entry tokenEntry
	if len(fields[0]) != sha256.Size*2 {
		return nil, errors.New("invalid SHA-256 hash")
	}
	if _, err := hex.Decode(entry.Hash[:], []byte(fields[0])); err != nil {
		return nil, errors.New("invalid SHA-256 hash")
	}
	name := fields[1:]
	if i := slices.IndexFunc(name, func(word string) bool { return strings.HasPrefix(word, "#") }); i >= 0 {
		if date, ok := strings.CutPrefix(strings.Join(name[i:], " "), createdNote); ok {
			if _, err := time.Parse(time.DateOnly, date); err == nil {
				entry.Created = date
			}
		}
		name = name[:i]
	}
	if len(name) == 0 {
		return nil, errors.New("invalid token entry")
	}
	entry.Name = strings.Join(name, " ")
	return &entry, nil
}

func parseTokens(file io.Reader) ([]tokenEntry, error) {
	var entries []tokenEntry
	scanner := bufio.NewScanner(file)
	for line := 1; scanner.Scan(); line++ {
		entry, err := parseTokenLine(scanner.Text())
		if err != nil {
			return nil, fmt.Errorf("%w on line %d", err, line)
		}
		if entry != nil {
			entries = append(entries, *entry)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read token file: %w", err)
	}
	return entries, nil
}

// tokenStore holds the hashes of a token file, and reads it again when it changes.
type tokenStore struct {
	path   string
	mu     sync.Mutex
	seen   os.FileInfo // nil if the file was missing
	hashes [][sha256.Size]byte
}

func openTokens(path string) (*tokenStore, error) {
	if path == "" {
		return nil, errors.New("set MOUTHPIECE_TOKENS_FILE or pass --tokens-file")
	}
	store := &tokenStore{path: path}
	if err := store.read(); err != nil {
		return nil, err
	}
	if len(store.hashes) == 0 {
		logger.Warn("there are no tokens, so every request will be refused; use mouthpiece token create")
	}
	return store, nil
}

func (s *tokenStore) read() error {
	s.seen = nil
	file, err := os.Open(s.path)
	if err != nil {
		return fmt.Errorf("open token file: %w", err)
	}
	defer file.Close()
	if s.seen, err = file.Stat(); err != nil {
		return fmt.Errorf("open token file: %w", err)
	}
	entries, err := parseTokens(file)
	if err != nil {
		return err
	}
	s.hashes = nil
	for _, entry := range entries {
		s.hashes = append(s.hashes, entry.Hash)
	}
	return nil
}

// Hashes returns what is in the file now, so that a revoked token stops working
// at once. While the file can't be used, the last good content counts.
func (s *tokenStore) Hashes() [][sha256.Size]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, err := os.Stat(s.path)
	if err != nil {
		now = nil
	}
	same := now == nil && s.seen == nil ||
		now != nil && s.seen != nil && os.SameFile(now, s.seen) && now.ModTime().Equal(s.seen.ModTime()) && now.Size() == s.seen.Size()
	if !same {
		if err := s.read(); err != nil {
			logger.Error("token file changed but can't be used; keeping the previous tokens", "error", err)
		} else {
			logger.Info("token file changed", "tokens", len(s.hashes))
		}
	}
	return s.hashes
}

func installedTokens() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support", "Mouthpiece", "tokens.txt"), nil
}

func tokenCommand(args []string, stdout, stderr io.Writer) error {
	usage := errors.New(tokenUsage)
	if len(args) == 0 {
		return usage
	}
	action := args[0]
	if action == "-h" || action == "--help" {
		fmt.Fprintln(stdout, tokenUsage)
		return nil
	}
	flags := flag.NewFlagSet("token "+action, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprintln(stderr, tokenUsage) }
	path := flags.String("tokens-file", os.Getenv("MOUTHPIECE_TOKENS_FILE"), "token file (default: the installed server's)")
	var output, hash string
	switch action {
	case "create":
		flags.StringVar(&output, "output", "", "new file for the token, instead of showing it")
	case "add":
		flags.StringVar(&hash, "hash", "", "SHA-256 of a token that another server created")
	case "list", "revoke":
	default:
		return usage
	}
	// Options may also come after the name.
	var words []string
	for rest := args[1:]; ; {
		if err := flags.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if flags.NArg() == 0 {
			break
		}
		words, rest = append(words, flags.Arg(0)), flags.Args()[1:]
	}
	if *path == "" {
		installed, err := installedTokens()
		if err != nil {
			return err
		}
		*path = installed
	}
	name := strings.Join(strings.Fields(strings.Join(words, " ")), " ")
	if (name == "") != (action == "list") || (hash == "") == (action == "add") {
		return usage
	}
	switch action {
	case "create":
		return createToken(*path, name, output, stdout, stderr)
	case "add":
		var sum [sha256.Size]byte
		if n, err := hex.Decode(sum[:], []byte(hash[:min(len(hash), 2*len(sum))])); err != nil || n != len(sum) || len(hash) != 2*len(sum) {
			return errors.New("--hash must be the 64 digits that token create showed, and not the token itself")
		}
		if err := addToken(*path, name, sum); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "Added %q to %s. A running server accepts its token now.\n", name, *path)
	case "revoke":
		if err := revokeToken(*path, name); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "Revoked %q in %s. A running server refuses it from now on.\nIf you added it to other servers, revoke it there too.\n", name, *path)
	case "list":
		return listTokens(*path, stdout, stderr)
	}
	return nil
}

func listTokens(path string, stdout, stderr io.Writer) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	entries, err := parseTokens(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		fmt.Fprintf(stderr, "There are no tokens in %s.\n", path)
	}
	for _, entry := range entries {
		created := entry.Created
		if created == "" {
			created = "-"
		}
		fmt.Fprintf(stdout, "%s\t%s\n", created, entry.Name)
	}
	return nil
}

func createToken(path, name, output string, stdout, stderr io.Writer) (err error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	token := hex.EncodeToString(random)
	hash := sha256.Sum256([]byte(token))
	if output != "" {
		file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(file, token)
		if closed := file.Close(); err == nil {
			err = closed
		}
		if err == nil {
			err = addToken(path, name, hash)
		}
		if err != nil {
			_ = os.Remove(output)
			return err
		}
	} else if err := addToken(path, name, hash); err != nil {
		return err
	}
	fmt.Fprintf(stderr, "Created a token for %q in %s. A running server accepts it now.\n", name, path)
	fmt.Fprintf(stderr, "To use the same token with another server, run this there:\n  mouthpiece token add %s --hash %x\n", shellQuote(name), hash)
	if output != "" {
		fmt.Fprintf(stderr, "The token is in %s.\n", output)
		return nil
	}
	fmt.Fprintln(stderr, "Copy the token, because it can't be shown again:")
	_, err = fmt.Fprintln(stdout, token)
	return err
}

func shellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

func addToken(path, name string, hash [sha256.Size]byte) error {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || strings.HasPrefix(name, "-") || strings.Contains(name, "#") ||
		strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return errors.New("use a name of up to 64 printable characters, without # and not starting with -")
	}
	return changeTokens(path, func(lines []string) ([]string, error) {
		for _, line := range lines {
			entry, _ := parseTokenLine(line)
			if entry != nil && strings.EqualFold(entry.Name, name) {
				return nil, fmt.Errorf("there is already a token named %q; revoke it first, or use another name", entry.Name)
			}
			if entry != nil && entry.Hash == hash { // revoking one name would leave the other
				return nil, fmt.Errorf("this token is already there, named %q", entry.Name)
			}
		}
		return append(lines, fmt.Sprintf("%x %s %s%s", hash, name, createdNote, time.Now().Format(time.DateOnly))), nil
	})
}

func revokeToken(path, name string) error {
	return changeTokens(path, func(lines []string) ([]string, error) {
		var kept []string
		for _, line := range lines {
			if entry, _ := parseTokenLine(line); entry == nil || entry.Name != name {
				kept = append(kept, line)
			}
		}
		if len(kept) == len(lines) {
			return nil, fmt.Errorf("there is no token named %q; see mouthpiece token list", name)
		}
		return kept, nil
	})
}

// changeTokens replaces the file in one step, so that a server never reads half
// of it. Two commands at the same time wait for each other.
func changeTokens(path string, change func(lines []string) ([]string, error)) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := parseTokens(bytes.NewReader(data)); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	var lines []string
	if text := strings.TrimRight(string(data), "\n"); text != "" {
		lines = strings.Split(text, "\n")
	}
	if lines, err = change(lines); err != nil {
		return err
	}
	content := ""
	if len(lines) > 0 {
		content = strings.Join(lines, "\n") + "\n"
	}
	// CreateTemp makes the file readable by its owner only.
	temporary, err := os.CreateTemp(directory, ".tokens-")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	_, err = temporary.WriteString(content)
	if err == nil {
		err = temporary.Sync()
	}
	if closed := temporary.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Rename(temporary.Name(), path)
	}
	return err
}
