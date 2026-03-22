package storage

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// setupLocal creates a Local storage instance backed by a temporary directory
// that is automatically cleaned up when the test ends.
func setupLocal(t *testing.T) *Local {
	t.Helper()
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatalf("failed to create Local storage: %v", err)
	}
	return l
}

// TestNewLocal_ValidPath verifies that NewLocal stores the provided path as basePath
// and returns no error when the directory already exists.
func TestNewLocal_ValidPath(t *testing.T) {
	dir := t.TempDir()
	l, err := NewLocal(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if l.basePath != dir {
		t.Errorf("expected basePath %q, got %q", dir, l.basePath)
	}
}

// TestNewLocal_EmptyPath_UsesDefault verifies that passing an empty string falls back
// to the default path ("./data/storage") rather than erroring or leaving basePath empty.
func TestNewLocal_EmptyPath_UsesDefault(t *testing.T) {
	l, err := NewLocal("")
	if err != nil {
		t.Fatalf("unexpected error with empty path: %v", err)
	}
	if l.basePath == "" {
		t.Error("basePath should not be empty after defaulting")
	}
	// cleanup the created directory
	t.Cleanup(func() {
		if err := os.RemoveAll("./data/"); err != nil {
			t.Errorf("failed to clean up default storage dir: %v", err)
		}
	})
}

// TestPut_And_Get_RoundTrip verifies that data written via Put can be retrieved
// verbatim via Get using the same key.
func TestPut_And_Get_RoundTrip(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()
	data := []byte("hello world")

	if err := l.Put(ctx, "blobs/sha256/abc123", data); err != nil {
		t.Fatalf("Put failed: %v", err)
	}

	got, err := l.Get(ctx, "blobs/sha256/abc123")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}

	if !bytes.Equal(got, data) {
		t.Errorf("expected %q, got %q", data, got)
	}
}

// TestPut_CreatesNestedDirectories verifies that Put creates all intermediate
// directories in the key path rather than failing when they do not exist.
func TestPut_CreatesNestedDirectories(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	if err := l.Put(ctx, "a/b/c/d/file.bin", []byte("deep")); err != nil {
		t.Fatalf("Put with deep path failed: %v", err)
	}

	got, err := l.Get(ctx, "a/b/c/d/file.bin")
	if err != nil {
		t.Fatalf("Get after deep Put failed: %v", err)
	}
	if string(got) != "deep" {
		t.Errorf("expected %q, got %q", "deep", got)
	}
}

// TestPut_Overwrites verifies that calling Put on an existing key replaces the
// stored data rather than appending or erroring.
func TestPut_Overwrites(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	if err := l.Put(ctx, "file", []byte("original")); err != nil {
		t.Fatalf("first Put failed: %v", err)
	}
	if err := l.Put(ctx, "file", []byte("updated")); err != nil {
		t.Fatalf("second Put failed: %v", err)
	}

	got, err := l.Get(ctx, "file")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if string(got) != "updated" {
		t.Errorf("expected %q, got %q", "updated", got)
	}
}

// TestGet_NotFound verifies that Get returns a "key not found" error when the
// requested key does not exist in storage.
func TestGet_NotFound(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	_, err := l.Get(ctx, "does/not/exist")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "key not found") {
		t.Errorf("expected 'key not found' in error, got: %v", err)
	}
}

// TestDelete_RemovesFile verifies that after a successful Delete the key is no
// longer present in storage (Exists returns false).
func TestDelete_RemovesFile(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	if err := l.Put(ctx, "todelete", []byte("bye")); err != nil {
		t.Fatalf("Put failed: %v", err)
	}
	if err := l.Delete(ctx, "todelete"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	exists, err := l.Exists(ctx, "todelete")
	if err != nil {
		t.Fatalf("Exists failed: %v", err)
	}
	if exists {
		t.Error("file should not exist after delete")
	}
}

// TestDelete_NotFound verifies that Delete returns a "key not found" error when
// the key does not exist rather than silently succeeding.
func TestDelete_NotFound(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	err := l.Delete(ctx, "nonexistent/file")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "key not found") {
		t.Errorf("expected 'key not found' in error, got: %v", err)
	}
}

// TestExists_True verifies that Exists returns true for a key that has been
// previously stored via Put.
func TestExists_True(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	if err := l.Put(ctx, "exists", []byte("yes")); err != nil {
		t.Fatalf("Put failed: %v", err)
	}

	ok, err := l.Exists(ctx, "exists")
	if err != nil {
		t.Fatalf("Exists failed: %v", err)
	}
	if !ok {
		t.Error("expected file to exist")
	}
}

// TestExists_False verifies that Exists returns false (not an error) for a key
// that has never been stored.
func TestExists_False(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	ok, err := l.Exists(ctx, "ghost")
	if err != nil {
		t.Fatalf("Exists failed: %v", err)
	}
	if ok {
		t.Error("expected file to not exist")
	}
}

// TestList_ReturnsAllKeys verifies that List returns only the keys that match the
// given prefix, excluding keys stored under a different prefix.
func TestList_ReturnsAllKeys(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	files := []string{"a/1", "a/2", "b/1"}
	for _, f := range files {
		if err := l.Put(ctx, f, []byte("data")); err != nil {
			t.Fatalf("Put %q failed: %v", f, err)
		}
	}

	keys, err := l.List(ctx, "a")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(keys) != 2 {
		t.Fatalf("expected 2 keys under prefix 'a', got %d: %v", len(keys), keys)
	}
	for _, k := range keys {
		if !strings.HasPrefix(k, "a/") {
			t.Errorf("key %q does not start with 'a/'", k)
		}
	}
}

// TestList_NonexistentPrefix verifies that List returns an empty slice (not an
// error) when no keys match the given prefix.
func TestList_NonexistentPrefix(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	keys, err := l.List(ctx, "nosuchprefix")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("expected empty slice, got %v", keys)
	}
}

// TestList_EmptyStorage verifies that List returns an empty slice when storage
// contains no keys at all.
func TestList_EmptyStorage(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	keys, err := l.List(ctx, "")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("expected empty slice from empty storage, got %v", keys)
	}
}

// TestGetReader_ReturnsData verifies that GetReader returns an io.ReadCloser whose
// contents match the data previously stored at that key.
func TestGetReader_ReturnsData(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	data := []byte("stream me")
	if err := l.Put(ctx, "streamfile", data); err != nil {
		t.Fatalf("Put failed: %v", err)
	}

	rc, err := l.GetReader(ctx, "streamfile")
	if err != nil {
		t.Fatalf("GetReader failed: %v", err)
	}
	defer func() {
		if err := rc.Close(); err != nil {
			t.Errorf("failed to close reader: %v", err)
		}
	}()

	var buf bytes.Buffer
	if _, err := buf.ReadFrom(rc); err != nil {
		t.Fatalf("reading from reader failed: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), data) {
		t.Errorf("expected %q, got %q", data, buf.Bytes())
	}
}

// TestGetReader_NotFound verifies that GetReader returns a "key not found" error
// when the requested key does not exist.
func TestGetReader_NotFound(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	_, err := l.GetReader(ctx, "missing")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "key not found") {
		t.Errorf("expected 'key not found' in error, got: %v", err)
	}
}

// TestPutReader_StoresData verifies that PutReader reads all bytes from the
// provided reader and stores them such that Get returns identical data.
func TestPutReader_StoresData(t *testing.T) {
	l := setupLocal(t)
	ctx := context.Background()

	data := []byte("reader data")
	if err := l.PutReader(ctx, "fromreader", bytes.NewReader(data)); err != nil {
		t.Fatalf("PutReader failed: %v", err)
	}

	got, err := l.Get(ctx, "fromreader")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Errorf("expected %q, got %q", data, got)
	}
}

// TestClose_NoError verifies that Close is a no-op for local storage and returns
// no error (the local backend holds no open connections to release).
func TestClose_NoError(t *testing.T) {
	l := setupLocal(t)
	if err := l.Close(); err != nil {
		t.Errorf("Close() returned unexpected error: %v", err)
	}
}
