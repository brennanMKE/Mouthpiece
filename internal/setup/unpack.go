package setup

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var errArchive = errors.New("the archive has an unsafe path")

// unpackTar unpacks a .tar.gz of files, folders and links that stay inside it.
func unpackTar(ctx context.Context, archive, to string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	reader := tar.NewReader(compressed)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name := filepath.Clean(header.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("%w: %q", errArchive, header.Name)
		}
		path := filepath.Join(to, name)
		switch header.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(path, 0755)
		case tar.TypeReg:
			err = writeFile(path, reader, header.FileInfo().Mode())
		case tar.TypeSymlink:
			if filepath.IsAbs(header.Linkname) || !filepath.IsLocal(filepath.Join(filepath.Dir(name), header.Linkname)) {
				return fmt.Errorf("%w: %q", errArchive, header.Name)
			}
			if err = os.MkdirAll(filepath.Dir(path), 0755); err == nil {
				err = os.Symlink(header.Linkname, path)
			}
		default:
			return fmt.Errorf("%w: %q", errArchive, header.Name)
		}
		if err != nil {
			return err
		}
	}
}

// unpackWheel unpacks a wheel that has only importable files. It runs nothing.
func unpackWheel(ctx context.Context, archive, to string) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer reader.Close()
	for _, entry := range reader.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := filepath.Clean(entry.Name)
		mode := entry.Mode()
		if !filepath.IsLocal(name) || !mode.IsRegular() && !mode.IsDir() {
			return fmt.Errorf("%w: %q", errArchive, entry.Name)
		}
		if first, _, _ := strings.Cut(entry.Name, "/"); strings.HasSuffix(first, ".data") {
			return fmt.Errorf("%s has files for other folders, which setup doesn't support", filepath.Base(archive))
		}
		path := filepath.Join(to, name)
		if mode.IsDir() {
			if err := os.MkdirAll(path, 0755); err != nil {
				return err
			}
			continue
		}
		content, err := entry.Open()
		if err != nil {
			return err
		}
		err = writeFile(path, content, mode)
		content.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func writeFile(path string, content io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	permission := os.FileMode(0644)
	if mode&0100 != 0 {
		permission = 0755
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, permission)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, content)
	if closed := file.Close(); err == nil {
		err = closed
	}
	return err
}
