package setup

import (
	"io"
	"os"
	"path/filepath"
)

// replacement changes a file in one step, and can take that back.
type replacement struct {
	path   string
	mode   os.FileMode
	staged string // the new file, before it is applied
	old    string // the file that was there, if any
	done   bool
}

func (r *replacement) stage(content io.Reader) error {
	file, err := os.CreateTemp(filepath.Dir(r.path), ".setup-*")
	if err != nil {
		return err
	}
	r.staged = file.Name()
	_, err = io.Copy(file, content)
	if err == nil {
		err = file.Chmod(r.mode)
	}
	if err == nil {
		err = file.Sync()
	}
	if closed := file.Close(); err == nil {
		err = closed
	}
	return err
}

func (r *replacement) apply() error {
	if exists(r.path) {
		old := r.staged + ".old"
		if err := os.Link(r.path, old); err != nil {
			return err
		}
		r.old = old
	}
	if err := os.Rename(r.staged, r.path); err != nil {
		return err
	}
	r.done = true
	return nil
}

func (r *replacement) revert() error {
	if !r.done {
		return nil
	}
	r.done = false
	if r.old == "" {
		return os.Remove(r.path)
	}
	old := r.old
	r.old = "" // whatever happens, discard must not remove the only copy
	return os.Rename(old, r.path)
}

func (r *replacement) discard() {
	for _, path := range []string{r.staged, r.old} {
		if path != "" {
			_ = os.Remove(path)
		}
	}
}
