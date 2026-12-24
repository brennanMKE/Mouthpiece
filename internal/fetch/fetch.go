// Package fetch downloads files with a known size and SHA-256, and goes on
// where an earlier download stopped.
package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

var (
	ErrChecksum = errors.New("the download does not match the expected size and SHA-256")
	ErrOffline  = errors.New("the download server can't be reached")
)

// File is something to download.
type File struct {
	URL  string
	Path string
	Size int64
	Hash string // SHA-256, in lower case
}

// Client can be replaced by a test.
type Client struct {
	HTTP  *http.Client
	Stall time.Duration // how long a server may send nothing
	Pause time.Duration // before the first new attempt; doubles each time
}

func New() *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	return &Client{HTTP: &http.Client{Transport: transport}, Stall: 30 * time.Second, Pause: time.Second}
}

func (f File) partial() string { return f.Path + ".part" }

// Present says whether the complete, right file is there.
func (f File) Present() bool {
	info, err := os.Stat(f.Path)
	if err != nil || info.Size() != f.Size {
		return false
	}
	file, err := os.Open(f.Path)
	if err != nil {
		return false
	}
	defer file.Close()
	sum := sha256.New()
	_, err = io.Copy(sum, file)
	return err == nil && hex.EncodeToString(sum.Sum(nil)) == f.Hash
}

// Missing is how many bytes are still to be downloaded.
func (f File) Missing() int64 {
	if f.Present() {
		return 0
	}
	if info, err := os.Stat(f.partial()); err == nil && info.Size() <= f.Size {
		return f.Size - info.Size()
	}
	return f.Size
}

// Get makes sure that the file is there. It calls progress, if there is one,
// with the bytes that arrived; the number is negative when it has to start over.
func (c *Client) Get(ctx context.Context, f File, progress func(int64)) error {
	if progress == nil {
		progress = func(int64) {}
	}
	if f.Present() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0700); err != nil {
		return err
	}
	pause, failures, restarted := c.Pause, 0, false
	for {
		got, err := c.attempt(ctx, f, progress)
		var status statusError
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, ErrChecksum):
			// The part from an earlier time may have been bad. Try once from the start.
			if restarted {
				return err
			}
			restarted = true
			continue
		case errors.As(err, &status) && status < 500 && status != http.StatusTooManyRequests && status != http.StatusRequestTimeout:
			return err
		case !errors.Is(err, ErrOffline) && !errors.As(err, &status):
			return err // the disk, for example
		}
		if got > 0 {
			pause, failures = c.Pause, 0
		}
		if failures++; failures == 5 {
			return err
		}
		select {
		case <-time.After(pause):
			pause *= 2
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type statusError int

func (s statusError) Error() string {
	return fmt.Sprintf("the download server returned HTTP %d", int(s))
}

func (c *Client) attempt(ctx context.Context, f File, progress func(int64)) (got int64, err error) {
	file, err := os.OpenFile(f.partial(), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	sum := sha256.New()
	have, err := io.Copy(sum, file)
	if err != nil {
		return 0, err
	}
	restart := func() error {
		progress(-have)
		have = 0
		sum.Reset()
		if err := file.Truncate(0); err != nil {
			return err
		}
		_, err := file.Seek(0, io.SeekStart)
		return err
	}
	if have > f.Size {
		have = 0 // it was never counted as progress
		if err := restart(); err != nil {
			return 0, err
		}
	}
	if have < f.Size {
		got, err = c.download(ctx, f, file, sum, have, restart, progress)
		if err != nil {
			return got, err
		}
	}
	if hex.EncodeToString(sum.Sum(nil)) != f.Hash {
		have = f.Size
		if err := restart(); err != nil {
			return got, err
		}
		return got, ErrChecksum
	}
	if err := file.Sync(); err != nil {
		return got, err
	}
	return got, os.Rename(f.partial(), f.Path)
}

func (c *Client) download(ctx context.Context, f File, file *os.File, sum hash.Hash, have int64, restart func() error, progress func(int64)) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	watchdog := time.AfterFunc(c.Stall, cancel)
	defer watchdog.Stop()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Accept-Encoding", "identity")
	if have > 0 {
		request.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	response, err := c.HTTP.Do(request)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrOffline, err)
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusPartialContent && have > 0 &&
		response.Header.Get("Content-Range") == fmt.Sprintf("bytes %d-%d/%d", have, f.Size-1, f.Size):
	case response.StatusCode == http.StatusOK:
		if have > 0 { // it doesn't know ranges
			if err := restart(); err != nil {
				return 0, err
			}
			have = 0
		}
	case response.StatusCode == http.StatusPartialContent, response.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		if err := restart(); err != nil {
			return 0, err
		}
		return 0, ErrChecksum
	default:
		return 0, statusError(response.StatusCode)
	}
	var got int64
	buffer := make([]byte, 128<<10)
	body := io.LimitReader(response.Body, f.Size-have+1)
	for {
		n, err := body.Read(buffer)
		if n > 0 {
			watchdog.Reset(c.Stall)
			if have+got+int64(n) > f.Size {
				if err := restart(); err != nil {
					return got, err
				}
				progress(-got)
				return got, ErrChecksum
			}
			if _, err := file.Write(buffer[:n]); err != nil {
				return got, err
			}
			sum.Write(buffer[:n])
			got += int64(n)
			progress(int64(n))
		}
		if err == io.EOF {
			if have+got < f.Size {
				return got, fmt.Errorf("%w: the connection ended early", ErrOffline)
			}
			return got, nil
		}
		if err != nil {
			return got, fmt.Errorf("%w: %v", ErrOffline, err)
		}
	}
}
