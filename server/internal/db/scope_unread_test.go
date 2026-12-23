package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestScopeUnreadMigration checks migration 48: a scope from before it stays
// as it is and counts as read, both ways.
func TestScopeUnreadMigration(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "club.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	migrations, _ := fs.Sub(embedMigrations, "migrations")
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 47); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_scopes (scope, snapshot, hash, loaded_at, accepted, assumed) VALUES ('finance', 'a.snap', 'h', '2026-12-01', 'own', '{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_streams (device_id, scope, seq, hash, status, failures) VALUES ('dev-b', 'finance', 2, 'sha256:x', 'quarantined', 3)`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 48); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	const stream = `SELECT device_id || seq || hash || status || failures FROM sync_streams`
	const wantStream = "dev-b2sha256:xquarantined3"
	var fault int
	if err := conn.QueryRow(`SELECT signed_fault FROM sync_streams`).Scan(&fault); err != nil || fault != 0 {
		t.Errorf("signed_fault %d, %v", fault, err)
	}
	if _, err := conn.Exec(`UPDATE sync_streams SET signed_fault = 2`); err == nil {
		t.Error("accepted an unknown fault")
	}
	const row = `SELECT scope || snapshot || hash || loaded_at || accepted || assumed FROM sync_scopes`
	const want = "financea.snaph2026-12-01own{}"
	var got string
	var unread int
	if err := conn.QueryRow(row).Scan(&got); err != nil || got != want {
		t.Errorf("after the migration: %q, %v", got, err)
	}
	if err := conn.QueryRow(`SELECT unread FROM sync_scopes`).Scan(&unread); err != nil || unread != 0 {
		t.Errorf("unread %d, %v", unread, err)
	}
	if _, err := conn.Exec(`UPDATE sync_scopes SET unread = 2`); err == nil {
		t.Error("accepted an unknown value")
	}
	if _, err := conn.Exec(`UPDATE sync_scopes SET unread = 1`); err != nil {
		t.Error(err)
	}
	if _, err := provider.DownTo(ctx, 47); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if err := conn.QueryRow(row).Scan(&got); err != nil || got != want {
		t.Errorf("after down: %q, %v", got, err)
	}
	if err := conn.QueryRow(stream).Scan(&got); err != nil || got != wantStream {
		t.Errorf("stream after down: %q, %v", got, err)
	}
}
