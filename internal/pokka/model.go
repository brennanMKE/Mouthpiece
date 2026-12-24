package pokka

import (
	"context"
	_ "embed"
	"fmt"
	"path/filepath"
	"strings"

	"mouthpiece/internal/fetch"
)

const (
	DefaultModel = "pokka-mini"
	modelSource  = "https://huggingface.co/bgub/pokka/resolve/b446ce463298e0b45565b8885c6ab5d74b5e141e/pokka-mini-q8/"
)

// fileList has the SHA-256, size and path of every file in the pinned model.
//
//go:embed files.txt
var fileList string

// Files are the pinned model's files, as they are kept below root.
func Files(root string) ([]fetch.File, error) {
	var files []fetch.File
	for _, line := range strings.Split(strings.TrimSpace(fileList), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		var f fetch.File
		var name string
		if _, err := fmt.Sscanf(line, "%64s %d %s", &f.Hash, &f.Size, &name); err != nil {
			return nil, fmt.Errorf("bad line in the model file list: %q", line)
		}
		f.URL = modelSource + name + "?download=true"
		f.Path = filepath.Join(root, DefaultModel, filepath.FromSlash(name))
		files = append(files, f)
	}
	return files, nil
}

// Fetch ensures the pinned model is present and returns its local directory.
func Fetch(ctx context.Context, root, model string) (string, error) {
	if model != DefaultModel {
		return "", fmt.Errorf("unsupported model %q (available: %s)", model, DefaultModel)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	files, err := Files(root)
	if err != nil {
		return "", err
	}
	client := fetch.New()
	for _, file := range files {
		if err := client.Get(ctx, file, nil); err != nil {
			return "", fmt.Errorf("%s: %w", filepath.Base(file.Path), err)
		}
	}
	return filepath.Join(root, model), nil
}
