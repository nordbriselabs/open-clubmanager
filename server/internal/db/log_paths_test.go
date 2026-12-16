package db

import (
	"bytes"
	"context"
	"database/sql"
	"log"
	"path/filepath"
	"strings"
	"testing"
)

// Log lines may be passed on with a support request, and a user's home
// directory usually holds their name: the legacy backup is logged by its
// file name only.
func TestLegacyBackupLogsNoDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range legacySchema {
		if _, err := legacy.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	backups, _ := filepath.Glob(filepath.Join(dir, "club.pre-uuid-*.db"))
	if len(backups) != 1 {
		t.Fatalf("backups = %v, want exactly one", backups)
	}
	if !strings.Contains(logs.String(), "backup written to "+filepath.Base(backups[0])) {
		t.Errorf("log does not name the backup: %s", logs.String())
	}
	for _, d := range []string{dir, filepath.ToSlash(dir)} {
		if strings.Contains(logs.String(), d) {
			t.Errorf("log names the directory %s:\n%s", d, logs.String())
		}
	}
}
