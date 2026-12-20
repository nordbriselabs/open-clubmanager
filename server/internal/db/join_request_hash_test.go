package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestJoinRequestHashMigration checks migration 32: an existing sync_club
// row keeps all its values and gets no request hash; the column takes the
// 32 bytes of a hash.
func TestJoinRequestHashMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 31); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, acl_version, acl_hash, status, transport, join_invite_id, restore_blocked, created_at)
		VALUES (1, '0193f6a0-0000-7000-8000-000000000201', 'TSV Beispiel', 'c3ludGhldGljLXJvb3Q', 'age1syntheticroot', X'67656e65736973', X'736967', 3, 'aclhash3', 'joining', '{"kind":"folder"}', 'aW52aXRl', NULL, '2025-03-01T08:15:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	const cols = `club_id || '|' || name || '|' || root_sign_pub || '|' || root_age_recipient || '|' || hex(genesis) || '|' || hex(genesis_sig) || '|' ||
		acl_version || '|' || acl_hash || '|' || status || '|' || transport || '|' || join_invite_id || '|' || ifnull(restore_blocked, 'NULL') || '|' || created_at`
	var before string
	if err := conn.QueryRow(`SELECT ` + cols + ` FROM sync_club`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	if _, err := provider.UpTo(ctx, 32); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var after string
	var hash []byte
	if err := conn.QueryRow(`SELECT `+cols+`, join_request_hash FROM sync_club`).Scan(&after, &hash); err != nil {
		t.Fatal(err)
	}
	if after != before || hash != nil {
		t.Errorf("row after migration: %s, hash %x; before: %s", after, hash, before)
	}
	want := make([]byte, 32)
	want[0], want[31] = 0xab, 0x01
	if _, err := conn.Exec(`UPDATE sync_club SET join_request_hash = ? WHERE id = 1`, want); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT join_request_hash FROM sync_club`).Scan(&hash); err != nil || string(hash) != string(want) {
		t.Fatalf("stored hash %x, %v", hash, err)
	}

	if _, err := provider.DownTo(ctx, 31); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if err := conn.QueryRow(`SELECT ` + cols + ` FROM sync_club`).Scan(&after); err != nil || after != before {
		t.Fatalf("row after down migration: %s, %v", after, err)
	}
}
