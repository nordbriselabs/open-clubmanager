package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestCheckpointReceiveMigration checks migration 33: an existing sync_club
// row keeps all its values, nothing is fixed or failed, and the down
// migration restores the row.
func TestCheckpointReceiveMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 32); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, acl_version, acl_hash, status, transport, join_invite_id, restore_blocked, created_at, join_request_hash)
		VALUES (1, '0193f6a0-0000-7000-8000-000000000201', 'TSV Beispiel', 'c3ludGhldGljLXJvb3Q', 'age1syntheticroot', X'67656e65736973', X'736967', 3, 'aclhash3', 'joining', '{"kind":"folder"}', 'aW52aXRl', NULL, '2025-03-01T08:15:00.000Z', X'ab01')`); err != nil {
		t.Fatal(err)
	}
	const cols = `club_id || '|' || name || '|' || root_sign_pub || '|' || root_age_recipient || '|' || hex(genesis) || '|' || hex(genesis_sig) || '|' ||
		acl_version || '|' || acl_hash || '|' || status || '|' || transport || '|' || join_invite_id || '|' || ifnull(restore_blocked, 'NULL') || '|' || created_at || '|' || hex(join_request_hash)`
	var before string
	if err := conn.QueryRow(`SELECT ` + cols + ` FROM sync_club`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	if _, err := provider.UpTo(ctx, 33); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var after string
	var seen, path, receipt, fixedAt, rereadPath, rereadAt, failed sql.NullString
	var hash, plain []byte
	var count int
	if err := conn.QueryRow(`SELECT `+cols+`, join_active_seen_at, checkpoint_path, checkpoint_file_hash, checkpoint_plaintext,
		checkpoint_receipt, checkpoint_fixed_at, checkpoint_reread_path, checkpoint_reread_count, checkpoint_reread_at, join_failed FROM sync_club`).
		Scan(&after, &seen, &path, &hash, &plain, &receipt, &fixedAt, &rereadPath, &count, &rereadAt, &failed); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("row after migration: %s; before: %s", after, before)
	}
	if seen.Valid || path.Valid || hash != nil || plain != nil || receipt.Valid || fixedAt.Valid ||
		rereadPath.Valid || count != 0 || rereadAt.Valid || failed.Valid {
		t.Errorf("new columns not empty: %v %v %x %x %v %v %v %d %v %v", seen, path, hash, plain, receipt, fixedAt, rereadPath, count, rereadAt, failed)
	}

	if _, err := provider.DownTo(ctx, 32); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if err := conn.QueryRow(`SELECT ` + cols + ` FROM sync_club`).Scan(&after); err != nil || after != before {
		t.Fatalf("row after down migration: %s, %v", after, err)
	}
}
