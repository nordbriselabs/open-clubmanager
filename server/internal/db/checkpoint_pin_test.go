package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestCheckpointPinMigration checks migration 34: an existing sync_club row
// keeps all its values (including the fixed checkpoint of migration 33),
// no code attempt is counted, nothing is pinned, and the down migration
// restores the row.
func TestCheckpointPinMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 33); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, acl_version, acl_hash, status, transport, join_invite_id, restore_blocked, created_at, join_request_hash,
		join_active_seen_at, checkpoint_path, checkpoint_file_hash, checkpoint_plaintext, checkpoint_receipt, checkpoint_fixed_at)
		VALUES (1, '0193f6a0-0000-7000-8000-000000000201', 'TSV Beispiel', 'c3ludGhldGljLXJvb3Q', 'age1syntheticroot', X'67656e65736973', X'736967', 3, 'aclhash3', 'joining', '{"kind":"folder"}', 'aW52aXRl', NULL, '2025-03-01T08:15:00.000Z', X'ab01',
		'2025-03-01T08:20:00.000Z', 'checkpoints/x/0123456789abcdef0123456789abcdef.ckp', X'cc', X'4f434b31', '0731', '2025-03-01T08:25:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	const cols = `club_id || '|' || name || '|' || root_sign_pub || '|' || root_age_recipient || '|' || hex(genesis) || '|' || hex(genesis_sig) || '|' ||
		acl_version || '|' || acl_hash || '|' || status || '|' || transport || '|' || join_invite_id || '|' || ifnull(restore_blocked, 'NULL') || '|' || created_at || '|' ||
		hex(join_request_hash) || '|' || join_active_seen_at || '|' || checkpoint_path || '|' || hex(checkpoint_file_hash) || '|' || hex(checkpoint_plaintext) || '|' ||
		checkpoint_receipt || '|' || checkpoint_fixed_at`
	var before string
	if err := conn.QueryRow(`SELECT ` + cols + ` FROM sync_club`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	if _, err := provider.UpTo(ctx, 34); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var after string
	var attempts int
	var okAt, pinnedAt, author sql.NullString
	var body []byte
	if err := conn.QueryRow(`SELECT `+cols+`, checkpoint_code_attempts, checkpoint_code_ok_at, checkpoint_pinned_at, checkpoint_body, checkpoint_author FROM sync_club`).
		Scan(&after, &attempts, &okAt, &pinnedAt, &body, &author); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("row after migration: %s; before: %s", after, before)
	}
	if attempts != 0 || okAt.Valid || pinnedAt.Valid || body != nil || author.Valid {
		t.Errorf("new columns not empty: %d %v %v %x %v", attempts, okAt, pinnedAt, body, author)
	}
	// The device still waits for approval (joining with an invite, no keys,
	// no streams): it has to pin a checkpoint.
	if got := checkpointRequired(t, conn); got != 1 {
		t.Errorf("checkpoint_required of a joining device: %d", got)
	}

	if _, err := provider.DownTo(ctx, 33); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if err := conn.QueryRow(`SELECT ` + cols + ` FROM sync_club`).Scan(&after); err != nil || after != before {
		t.Fatalf("row after down migration: %s, %v", after, err)
	}

	// A device that holds scope keys was a member before (an older app set
	// it back to "joining"): it gets no duty, so no join step can remove its
	// data. Neither does a member.
	if _, err := conn.Exec(`INSERT INTO sync_keys (scope, epoch, wrapped) VALUES ('members.core', 1, X'00')`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 34); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if got := checkpointRequired(t, conn); got != 0 {
		t.Errorf("checkpoint_required of a former member: %d", got)
	}
	if _, err := provider.DownTo(ctx, 33); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`DELETE FROM sync_keys; UPDATE sync_club SET status = 'member'`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 34); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if got := checkpointRequired(t, conn); got != 0 {
		t.Errorf("checkpoint_required of a member: %d", got)
	}
}

func checkpointRequired(t *testing.T, conn *sql.DB) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT checkpoint_required FROM sync_club`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
