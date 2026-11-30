// Package blob stores recording files.
package blob

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrNotFound is returned when a key has no stored file.
var ErrNotFound = errors.New("blob: not found")

// ErrTooLarge is returned when a file exceeds the size limit passed to Put.
var ErrTooLarge = errors.New("blob: file too large")

// Storage stores files under server-generated keys.
type Storage interface {
	// Put writes r under key, failing with ErrTooLarge past maxBytes, and
	// returns the number of bytes written.
	Put(ctx context.Context, key string, r io.Reader, maxBytes int64) (int64, error)
	// Open returns the file stored under key.
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	// Delete removes the file stored under key. Missing files are not an error.
	Delete(ctx context.Context, key string) error
}

// keyPattern accepts the keys the Inbox generates: slash-separated segments of
// letters, digits, '-', '_' and '.', never starting with '.'.
var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*$`)

// ValidKey reports whether key is a well-formed storage key.
func ValidKey(key string) bool {
	return len(key) <= 512 && keyPattern.MatchString(key)
}

// Local stores files on the local filesystem under a root directory.
type Local struct {
	root string
}

// NewLocal returns a Local rooted at dir, creating it if needed.
func NewLocal(dir string) (*Local, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("blob: create %s: %w", abs, err)
	}
	return &Local{root: abs}, nil
}

// path maps key to a file path, refusing anything outside the root.
func (l *Local) path(key string) (string, error) {
	if !ValidKey(key) {
		return "", fmt.Errorf("blob: invalid key %q", key)
	}
	p := filepath.Join(l.root, filepath.FromSlash(key))
	if !strings.HasPrefix(p, l.root+string(os.PathSeparator)) {
		return "", fmt.Errorf("blob: key %q escapes the storage root", key)
	}
	return p, nil
}

// Put implements Storage. The file appears under key only once fully written.
func (l *Local) Put(ctx context.Context, key string, r io.Reader, maxBytes int64) (int64, error) {
	p, err := l.path(key)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".upload-*")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // no-op after a successful rename

	// Read one byte past the limit to detect oversized uploads.
	n, err := io.Copy(tmp, io.LimitReader(contextReader{ctx, r}, maxBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	if n > maxBytes {
		return 0, ErrTooLarge
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return 0, err
	}
	return n, nil
}

// Open implements Storage.
func (l *Local) Open(_ context.Context, key string) (io.ReadSeekCloser, error) {
	p, err := l.path(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return f, err
}

// Delete implements Storage.
func (l *Local) Delete(_ context.Context, key string) error {
	p, err := l.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// contextReader stops reading once ctx is done, so abandoned uploads end.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
