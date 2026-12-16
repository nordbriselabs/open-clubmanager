package db

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// captureLog collects the standard logger's output until the test ends.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	out, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	t.Cleanup(func() {
		log.SetOutput(out)
		log.SetFlags(flags)
	})
	return &buf
}

// rejectDirSync makes the backup directory's flush fail with cause, as
// File.Sync reports it, and passes the result through the real check.
func rejectDirSync(t *testing.T, cause error) {
	t.Helper()
	replaceHook(t, &syncBackupDir, func(dir string) error {
		return checkDirSync(&os.PathError{Op: "sync", Path: dir, Err: cause})
	})
}

func TestOpenMigratesWhenFileSystemRejectsDirFlush(t *testing.T) {
	for _, cause := range []error{
		errors.ErrUnsupported, syscall.EINVAL, syscall.EPERM, syscall.EACCES, syscall.EBADF,
	} {
		t.Run(fmt.Sprint(cause), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "club.db")
			prev := previousVersion(t)
			writeDBAtVersion(t, path, prev)
			fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
			rejectDirSync(t, cause)
			logs := captureLog(t)

			conn, err := Open(context.Background(), path)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			conn.Close()

			want := backupName(prev, "20261215-101500.000")
			if got := preMigrationBackups(t, dir); !slices.Equal(got, []string{want}) {
				t.Fatalf("backups = %v, want [%s]", got, want)
			}
			if v := schemaVersion(t, filepath.Join(dir, want)); v != prev {
				t.Errorf("backup schema version = %d, want %d", v, prev)
			}
			latest, _ := LatestVersion()
			if v := schemaVersion(t, path); v != latest {
				t.Errorf("database schema version = %d, want %d", v, latest)
			}
			out := logs.String()
			if n := strings.Count(out, "flush of the backup directory skipped"); n != 1 {
				t.Errorf("log has %d lines about the skipped flush, want 1:\n%s", n, out)
			}
			if !strings.Contains(out, cause.Error()) {
				t.Errorf("log does not name the error %q:\n%s", cause, out)
			}
			if strings.Contains(out, dir) {
				t.Errorf("log names the directory:\n%s", out)
			}
		})
	}
}

func TestOpenDoesNotMigrateWhenDirFlushFailsWithIOError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	rejectDirSync(t, syscall.EIO)

	conn, err := Open(context.Background(), path)
	if conn != nil {
		conn.Close()
	}
	assertNotMigrated(t, path, prev, err)
	if !errors.Is(err, syscall.EIO) {
		t.Errorf("error %v does not carry the cause", err)
	}
	// Neither the backup nor its .tmp name is left.
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("files left after a failed flush: %v", got)
	}
}

func TestCheckDirSync(t *testing.T) {
	captureLog(t)
	for _, tc := range []struct {
		err  error
		skip bool
	}{
		{nil, true},
		{errors.ErrUnsupported, true},
		{syscall.EINVAL, true},
		{syscall.EPERM, true},
		{syscall.EACCES, true},
		{syscall.EBADF, true},
		{syscall.EIO, false},
		{syscall.ENOSPC, false},
		{errors.New("other"), false},
	} {
		in := tc.err
		if in != nil {
			in = &os.PathError{Op: "sync", Path: "/club", Err: tc.err}
		}
		got := checkDirSync(in)
		switch {
		case tc.skip && got != nil:
			t.Errorf("checkDirSync(%v) = %v, want nil", tc.err, got)
		case !tc.skip && !errors.Is(got, tc.err):
			t.Errorf("checkDirSync(%v) = %v, want the error", tc.err, got)
		}
	}
}
