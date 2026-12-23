package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
)

// walValue is a synthetic value the tests search for in the files.
const walValue = "wal-trace-7f3a9c"

// walHolds reports whether the database or its WAL file still holds needle.
func walHolds(t *testing.T, path, needle string) []string {
	t.Helper()
	var out []string
	for _, name := range []string{path, path + "-wal"} {
		data, err := os.ReadFile(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(needle)) {
			out = append(out, name)
		}
	}
	return out
}

func walSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path + "-wal")
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// CheckpointWAL copies the WAL into the database file and truncates it: a
// value deleted before is neither in the WAL nor in the database file
// (secure_delete) afterwards (ADR 0004 section 2.2).
func TestCheckpointWALRemovesDeletedValues(t *testing.T) {
	conn, path := openTemp(t)
	if _, err := conn.Exec(`INSERT INTO roles (id, name) VALUES ('r1', ?)`, walValue); err != nil {
		t.Fatal(err)
	}
	if len(walHolds(t, path, walValue)) == 0 {
		t.Fatal("the value is not in the database files")
	}
	if _, err := conn.Exec(`DELETE FROM roles WHERE id = 'r1'`); err != nil {
		t.Fatal(err)
	}
	if err := CheckpointWAL(context.Background(), conn); err != nil {
		t.Fatalf("CheckpointWAL: %v", err)
	}
	if left := walHolds(t, path, walValue); len(left) > 0 {
		t.Errorf("deleted value still in %v", left)
	}
	if n := walSize(t, path); n != 0 {
		t.Errorf("WAL has %d bytes after the checkpoint, want 0", n)
	}
}

// CheckpointWALAfterCommit runs even when the caller's context is already
// cancelled (a cancelled sync or a closed request after a committed purge).
func TestCheckpointWALAfterCommitIgnoresCancel(t *testing.T) {
	conn, path := openTemp(t)
	if _, err := conn.Exec(`INSERT INTO roles (id, name) VALUES ('r1', ?)`, walValue); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`DELETE FROM roles WHERE id = 'r1'`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CheckpointWALAfterCommit(ctx, conn); err != nil {
		t.Fatalf("CheckpointWALAfterCommit with a cancelled context: %v", err)
	}
	if left := walHolds(t, path, walValue); len(left) > 0 {
		t.Errorf("deleted value still in %v", left)
	}
}

// A checkpoint that a reader blocks is reported as ErrCheckpointIncomplete,
// not as success.
func TestCheckpointWALReportsIncomplete(t *testing.T) {
	conn, path := openTemp(t)
	// A plain connection, as a backup tool would open it: its transactions
	// are deferred, so it only reads.
	reader, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	reader.SetMaxOpenConns(1)
	// The reader's open transaction pins the current end of the WAL.
	rtx, err := reader.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer rtx.Rollback()
	var n int
	if err := rtx.QueryRow(`SELECT COUNT(*) FROM roles`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO roles (id, name) VALUES ('r1', ?)`, walValue); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`PRAGMA busy_timeout = 0`); err != nil {
		t.Fatal(err)
	}
	if err := CheckpointWAL(context.Background(), conn); !errors.Is(err, ErrCheckpointIncomplete) {
		t.Errorf("CheckpointWAL with an open reader: %v, want ErrCheckpointIncomplete", err)
	}
}

// After CloseFlushed the database file alone holds everything committed.
func TestCloseFlushedLeavesEverythingInTheFile(t *testing.T) {
	conn, path := openTemp(t)
	if _, err := conn.Exec(`INSERT INTO roles (id, name) VALUES ('r1', ?)`, walValue); err != nil {
		t.Fatal(err)
	}
	if walSize(t, path) == 0 {
		t.Fatal("setup: nothing in the WAL")
	}
	if err := CloseFlushed(context.Background(), conn, path); err != nil {
		t.Fatalf("CloseFlushed: %v", err)
	}
	if err := conn.Ping(); err == nil {
		t.Error("the connection is still open")
	}
	if n := walSize(t, path); n != 0 {
		t.Errorf("WAL has %d bytes, want 0", n)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(walValue)) {
		t.Error("the committed value is not in the database file")
	}
}

// If the WAL cannot be written into the file completely, that is an error, and
// the connection is closed all the same.
func TestCloseFlushedReportsIncomplete(t *testing.T) {
	conn, path := openTemp(t)
	reader, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	rtx, err := reader.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer rtx.Rollback()
	var n int
	if err := rtx.QueryRow(`SELECT COUNT(*) FROM roles`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO roles (id, name) VALUES ('r1', ?)`, walValue); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`PRAGMA busy_timeout = 0`); err != nil {
		t.Fatal(err)
	}
	if err := CloseFlushed(context.Background(), conn, path); !errors.Is(err, ErrCheckpointIncomplete) {
		t.Errorf("CloseFlushed with an open reader: %v, want ErrCheckpointIncomplete", err)
	}
	if err := conn.Ping(); err == nil {
		t.Error("the connection is still open")
	}
}

// Open truncates a WAL file left over from an earlier run, so a checkpoint
// that failed after an erasure is retried on the next start.
func TestOpenCheckpointsLeftoverWAL(t *testing.T) {
	conn, path := openTemp(t)
	if _, err := conn.Exec(`INSERT INTO roles (id, name) VALUES ('r1', ?)`, walValue); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`DELETE FROM roles WHERE id = 'r1'`); err != nil {
		t.Fatal(err)
	}
	// conn stays open, so its WAL is not checkpointed on close: the next
	// Open finds it as a crash would leave it.
	if walSize(t, path) == 0 {
		t.Fatal("no WAL to check")
	}
	again, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if n := walSize(t, path); n != 0 {
		t.Errorf("WAL has %d bytes after Open, want 0", n)
	}
	if left := walHolds(t, path, walValue); len(left) > 0 {
		t.Errorf("deleted value still in %v after Open", left)
	}
}
