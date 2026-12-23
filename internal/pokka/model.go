package pokka

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultModel = "pokka-mini"
	modelSource  = "https://huggingface.co/bgub/pokka/resolve/b446ce463298e0b45565b8885c6ab5d74b5e141e/pokka-mini-q8/"
)

type modelFile struct {
	name string
	size int64
	hash string
}

// fileList has the SHA-256, size and path of every file in the pinned model.
//
//go:embed files.txt
var fileList string

func modelFiles() ([]modelFile, error) {
	var files []modelFile
	for _, line := range strings.Split(strings.TrimSpace(fileList), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		var f modelFile
		if _, err := fmt.Sscanf(line, "%64s %d %s", &f.hash, &f.size, &f.name); err != nil {
			return nil, fmt.Errorf("bad line in the model file list: %q", line)
		}
		files = append(files, f)
	}
	return files, nil
}

// Fetch ensures the pinned model is present and returns its local directory.
func Fetch(ctx context.Context, root, model string) (string, error) {
	if model != DefaultModel {
		return "", fmt.Errorf("unsupported model %q (available: %s)", model, DefaultModel)
	}
	dir, err := filepath.Abs(filepath.Join(root, model))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 20 * time.Minute}
	files, err := modelFiles()
	if err != nil {
		return "", err
	}
	for _, asset := range files {
		if err := ensureFile(ctx, client, modelSource, dir, asset); err != nil {
			return "", fmt.Errorf("%s: %w", asset.name, err)
		}
	}
	return dir, nil
}

func ensureFile(ctx context.Context, client *http.Client, source, dir string, asset modelFile) error {
	path := filepath.Join(dir, filepath.FromSlash(asset.name))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	existing, err := os.Open(path)
	if err == nil {
		verifyErr := verifyFile(io.Discard, existing, asset)
		existing.Close()
		if verifyErr == nil {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// A fresh query avoids cached redirects to expired signed download URLs.
	url := source + asset.name + "?download=true&mouthpiece=" + strconv.FormatInt(time.Now().UnixNano(), 10)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("model server returned HTTP %d", response.StatusCode)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	verifyErr := verifyFile(file, response.Body, asset)
	closeErr := file.Close()
	if verifyErr != nil {
		return verifyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func verifyFile(dst io.Writer, src io.Reader, asset modelFile) error {
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(src, asset.size+1))
	if err != nil {
		return err
	}
	if size != asset.size || hex.EncodeToString(hash.Sum(nil)) != asset.hash {
		return errors.New("model file does not match the pinned size and SHA-256")
	}
	return nil
}
