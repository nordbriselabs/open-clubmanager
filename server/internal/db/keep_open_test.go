package db

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The copy of an open database holds what is in its main file, never replaces a
// file, and leaves nothing behind if it fails (#695).
func TestKeepOpenDatabase(t *testing.T) {
	dir := t.TempDir()
	path, kept := filepath.Join(dir, "club.db"), filepath.Join(dir, "club.db.kept")
	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	release, err := KeepOpenDatabase(path, kept)
	defer func() {
		_ = conn.Close()
		release()
	}()
	if err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(kept)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || int64(len(copied)) != info.Size() || !bytes.HasPrefix(copied, []byte("SQLite format 3")) {
		t.Errorf("the copy has %d bytes, %v; want the %d of the database", len(copied), err, info.Size())
	}

	if err := os.WriteFile(kept, []byte("kept earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	releaseFailed, err := KeepOpenDatabase(path, kept)
	defer releaseFailed()
	if err == nil {
		t.Error("no error for a name in use")
	}
	if data, err := os.ReadFile(kept); err != nil || string(data) != "kept earlier" {
		t.Errorf("the file under the name in use: %q, %v", data, err)
	}
	if left, err := filepath.Glob(filepath.Join(dir, "club.db.restore-*")); err != nil || len(left) != 0 {
		t.Errorf("staging files left: %v, %v", left, err)
	}

	release2, err := KeepOpenDatabase(filepath.Join(dir, "missing.db"), kept)
	release2()
	if err == nil {
		t.Error("no error for a missing database")
	}
}
