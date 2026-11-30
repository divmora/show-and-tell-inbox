package blob

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalPutOpenDelete(t *testing.T) {
	ctx := context.Background()
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := "projects/p1/r1/recording.webm"
	n, err := l.Put(ctx, key, strings.NewReader("hello"), 100)
	if err != nil || n != 5 {
		t.Fatalf("Put = %d, %v", n, err)
	}
	f, err := l.Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	_ = f.Close()
	if string(b) != "hello" {
		t.Errorf("read %q", b)
	}
	if err := l.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Open(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open after delete = %v, want ErrNotFound", err)
	}
	if err := l.Delete(ctx, key); err != nil {
		t.Errorf("deleting a missing file should succeed, got %v", err)
	}
}

func TestLocalRejectsOversizedFiles(t *testing.T) {
	dir := t.TempDir()
	l, _ := NewLocal(dir)
	key := "projects/p1/r1/recording.webm"
	if _, err := l.Put(context.Background(), key, strings.NewReader("123456"), 5); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Put = %v, want ErrTooLarge", err)
	}
	// Neither the file nor a temp file is left behind.
	entries, _ := os.ReadDir(filepath.Join(dir, "projects/p1/r1"))
	if len(entries) != 0 {
		t.Errorf("left files behind: %v", entries)
	}
}

func TestLocalRejectsUnsafeKeys(t *testing.T) {
	dir := t.TempDir()
	l, _ := NewLocal(filepath.Join(dir, "root"))
	for _, key := range []string{"../escape", "a/../../escape", "/abs", ".hidden", "a//b", "a\\b", "", "a/.."} {
		if _, err := l.Put(context.Background(), key, strings.NewReader("x"), 10); err == nil {
			t.Errorf("Put(%q) succeeded", key)
		}
		if _, err := l.Open(context.Background(), key); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("Open(%q) = %v, want an invalid-key error", key, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "escape")); err == nil {
		t.Error("a file was written outside the root")
	}
}

func TestLocalStopsOnCancelledContext(t *testing.T) {
	l, _ := NewLocal(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := l.Put(ctx, "a/b", strings.NewReader("data"), 10); !errors.Is(err, context.Canceled) {
		t.Errorf("Put = %v, want context.Canceled", err)
	}
}
