package atomicfile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

var errInjected = errors.New("injected")

// faultyFile wraps a real temp file and fails the configured operation.
type faultyFile struct {
	*os.File
	failWrite, failSync, failClose bool
}

func (f *faultyFile) Write(p []byte) (int, error) {
	if f.failWrite {
		// Write part of the data, as a short write on a full disk would.
		n, _ := f.File.Write(p[:len(p)/2])
		return n, errInjected
	}
	return f.File.Write(p)
}

func (f *faultyFile) Sync() error {
	if f.failSync {
		return errInjected
	}
	return f.File.Sync()
}

func (f *faultyFile) Close() error {
	err := f.File.Close()
	if f.failClose {
		return errInjected
	}
	return err
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	names := make([]string, 0, len(list))
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func TestWriteFileCreatesAndReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	if err := WriteFile(path, []byte("first")); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := WriteFile(path, []byte("second")); err != nil {
		t.Fatalf("replace: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "second" {
		t.Fatalf("unexpected content %q", data)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected 0600 permissions, got %o", perm)
		}
	}
	if names := entries(t, dir); len(names) != 1 {
		t.Fatalf("expected only the target file, got %v", names)
	}
}

func TestWriteFileTightensPermissionsOfReplacedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := WriteFile(path, []byte("new")); err != nil {
		t.Fatalf("write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", perm)
	}
}

func TestWriteFileErrorsKeepOldFile(t *testing.T) {
	cases := []struct {
		name  string
		setup func()
	}{
		{"create", func() {
			createTemp = func(string, string) (tempFile, error) { return nil, errInjected }
		}},
		{"write", func() {
			createTemp = wrapTemp(func(f *faultyFile) { f.failWrite = true })
		}},
		{"sync", func() {
			createTemp = wrapTemp(func(f *faultyFile) { f.failSync = true })
		}},
		{"close", func() {
			createTemp = wrapTemp(func(f *faultyFile) { f.failClose = true })
		}},
		{"rename", func() {
			rename = func(string, string) error { return errInjected }
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restore(t)
			dir := t.TempDir()
			path := filepath.Join(dir, "config.json")
			old := []byte("{\"adminPasswordHash\": \"keep-me\"}\n")
			if err := os.WriteFile(path, old, 0o600); err != nil {
				t.Fatalf("seed: %v", err)
			}

			tc.setup()
			err := WriteFile(path, []byte("{\"adminPasswordHash\": \"new\"}\n"))
			if !errors.Is(err, errInjected) {
				t.Fatalf("expected injected error, got %v", err)
			}

			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if !bytes.Equal(data, old) {
				t.Fatalf("old file changed: %q", data)
			}
			if names := entries(t, dir); len(names) != 1 {
				t.Fatalf("temp file left behind: %v", names)
			}
		})
	}
}

func TestWriteFileReturnsDirSyncError(t *testing.T) {
	restore(t)
	syncDir = func(string) error { return errInjected }
	path := filepath.Join(t.TempDir(), "config.json")
	if err := WriteFile(path, []byte("data")); !errors.Is(err, errInjected) {
		t.Fatalf("expected injected error, got %v", err)
	}
}

func TestWriteFileMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "config.json")
	if err := WriteFile(path, []byte("data")); err == nil {
		t.Fatal("expected an error for a missing directory")
	}
}

func wrapTemp(configure func(*faultyFile)) func(string, string) (tempFile, error) {
	return func(dir, pattern string) (tempFile, error) {
		f, err := os.CreateTemp(dir, pattern)
		if err != nil {
			return nil, err
		}
		ff := &faultyFile{File: f}
		configure(ff)
		return ff, nil
	}
}

// restore resets the injection points after the test.
func restore(t *testing.T) {
	t.Helper()
	origCreate, origRename, origSyncDir := createTemp, rename, syncDir
	t.Cleanup(func() {
		createTemp, rename, syncDir = origCreate, origRename, origSyncDir
	})
}
