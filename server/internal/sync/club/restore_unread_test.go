package club

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

const (
	unreadScopes = `SELECT COUNT(*) FROM sync_scopes WHERE unread = 1`
	readScopes   = `SELECT COUNT(*) FROM sync_scopes WHERE unread = 0`
)

// downgrade returns a copy of the backup at path as an app from before
// migration 48 would have written it, without sync_scopes.unread.
func downgrade(t *testing.T, path string) string {
	t.Helper()
	src, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	older := filepath.Join(t.TempDir(), "older.db")
	if _, err := src.Exec(`VACUUM INTO ?`, older); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", older)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, os.DirFS("../../db/migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 47); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, conn, `SELECT COUNT(*) FROM pragma_table_info('sync_scopes') WHERE name = 'unread'`); n != 0 {
		t.Fatal("setup: the older backup has the column")
	}
	return older
}

// The positions of the other devices fall back to the backup, so no scope
// counts as read after a restore (§8.4, §17.4), whatever way the restore takes.
func TestRestoreMarksEveryScopeUnread(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	a.readAll()
	backup := backupOf(t, a.conn)
	check := func(t *testing.T, conn *sql.DB, reason, want string) {
		t.Helper()
		if reason != want {
			t.Fatalf("reason %q, want %q", reason, want)
		}
		if n := queryInt(t, conn, unreadScopes); n != len(db.Scopes) {
			t.Errorf("%d scopes unread, want %d", n, len(db.Scopes))
		}
	}

	t.Run("taken over", func(t *testing.T) {
		restored, reason := restoreOver(t, a.conn, backup)
		check(t, restored, reason, "")
	})
	t.Run("backup from before the column", func(t *testing.T) {
		restored, reason := restoreOver(t, a.conn, downgrade(t, backup))
		check(t, restored, reason, "")
	})
	t.Run("blocked, then lifted", func(t *testing.T) {
		blocked, reason := restoreOver(t, nil, backup)
		check(t, blocked, reason, BlockUnverified)

		other := newNode(t, "o", transport.NewMemory())
		other.create("FC")
		other.readAll()
		blocked, reason = restoreOver(t, a.conn, backupOf(t, other.conn))
		check(t, blocked, reason, BlockOtherClub)
		again, reason := restoreOver(t, blocked, backup)
		check(t, again, reason, "")
	})
	if n := queryInt(t, a.conn, readScopes); n != len(db.Scopes) {
		t.Errorf("the replaced database changed: %d scopes read", n)
	}
}

// Nor is what a database says about changes its state lacks (sync_scopes.filled_acl; ADR
// 0015, section 6) believed after a restore or a switch of the database, whatever way
// that takes.
func TestRestoreAndSwitchForgetFilledScopes(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	a.readAll()
	if _, err := a.conn.Exec(`UPDATE sync_scopes SET filled_acl = (SELECT acl_hash FROM sync_club)`); err != nil {
		t.Fatal(err)
	}
	other := newNode(t, "o", transport.NewMemory())
	other.create("FC")
	prevOf := func(n *node) *PreviousSyncState {
		prev, err := ReadPreviousSyncState(ctx, n.conn)
		if err != nil {
			t.Fatal(err)
		}
		return prev
	}
	same, foreign := prevOf(a), prevOf(other)
	const filled = `SELECT COUNT(*) FROM sync_scopes WHERE filled_acl != ''`
	for name, carry := range map[string]func(conn *sql.DB) (string, error){
		"restored":            func(conn *sql.DB) (string, error) { return CarryOverSyncState(ctx, conn, same) },
		"restored and barred": func(conn *sql.DB) (string, error) { return CarryOverSyncState(ctx, conn, nil) },
		"switched":            func(conn *sql.DB) (string, error) { return CarryOverSwitched(ctx, conn, same) },
		"from another club":   func(conn *sql.DB) (string, error) { return CarryOverSwitched(ctx, conn, foreign) },
		"from no database":    func(conn *sql.DB) (string, error) { return CarryOverSwitched(ctx, conn, nil) },
	} {
		conn, err := db.Open(ctx, backupOf(t, a.conn))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if queryInt(t, conn, filled) != len(db.Scopes) {
			t.Fatal("setup: the copy does not say that it was looked at")
		}
		if _, err := carry(conn); err != nil {
			t.Fatal(err)
		}
		if n := queryInt(t, conn, filled); n != 0 {
			t.Errorf("%s: %d scopes still count as looked at", name, n)
		}
	}
}

// A row of an own stream without a segment only says that a snapshot is owed: a database
// without it is not behind for that.
func TestOwnStreamWithoutSegmentIsNotAhead(t *testing.T) {
	cur := &RestoreMarks{ClubID: "c", RootSignPub: "r", DeviceID: "d"}
	old := *cur
	old.Streams = []markStream{{Scope: string(db.ScopeMembersCore), SnapshotOwed: true}}
	if !goesOnFrom(cur, &old) {
		t.Error("an empty own stream counts as ahead")
	}
	hash := "sha256:x"
	old.Streams[0].Seq, old.Streams[0].Hash = 1, &hash
	if goesOnFrom(cur, &old) {
		t.Error("an own segment does not count as ahead")
	}
}

// If the scopes cannot be marked, the carry-over fails as a whole, and the
// caller keeps the replaced database.
func TestRestoreFailsWhenScopesCannotBeMarked(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	prev, err := ReadPreviousSyncState(ctx, a.conn)
	if err != nil {
		t.Fatal(err)
	}
	restored, _ := restoreOver(t, nil, backupOf(t, a.conn))
	(&node{t: t, conn: restored}).readAll()
	if _, err := restored.Exec(`CREATE TRIGGER unread_fails BEFORE UPDATE OF unread ON sync_scopes BEGIN SELECT RAISE(ABORT, 'unread broken'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := CarryOverSyncState(ctx, restored, prev); err == nil {
		t.Fatal("carry-over succeeded although the scopes were not marked")
	}
	if r, _ := SyncBlocked(ctx, restored); r != BlockUnverified {
		t.Errorf("block reason changed: %q", r)
	}
	if n := queryInt(t, restored, readScopes); n != len(db.Scopes) {
		t.Errorf("%d scopes read, want all as before", n)
	}
}
