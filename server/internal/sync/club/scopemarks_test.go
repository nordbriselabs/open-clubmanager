package club

import (
	"database/sql"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// What a device keeps per scope about an unverified state (ADR 0014, section 5):
// sync_scope_marks and sync_pinned_types.

func setMark(t *testing.T, conn *sql.DB, scope string, mark any, floorsReached int) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO sync_scope_marks (scope, mark, floors_reached) VALUES (?, ?, ?)
		ON CONFLICT (scope) DO UPDATE SET mark = excluded.mark, floors_reached = excluded.floors_reached`, scope, mark, floorsReached); err != nil {
		t.Fatal(err)
	}
}

func setPinnedType(t *testing.T, conn *sql.DB, hash, typ string) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO sync_pinned_types (scope, hash, type) VALUES ('finance', ?, ?)`, hash, typ); err != nil {
		t.Fatal(err)
	}
}

const (
	listMarks = `SELECT COALESCE(group_concat(scope || ' ' || COALESCE(mark, '-') || ' ' || floors_reached, '; '), '') FROM (SELECT * FROM sync_scope_marks ORDER BY scope)`
	listTypes = `SELECT COALESCE(group_concat(hash || ' ' || type, '; '), '') FROM (SELECT * FROM sync_pinned_types ORDER BY hash)`
)

// eachRestore restores backup over the database of a, once directly and once by way of
// a database without a club that only remembers the state.
func eachRestore(t *testing.T, a *node, backup string, check func(t *testing.T, restored *sql.DB)) {
	t.Helper()
	plain := backupOf(t, newNode(t, "p", transport.NewMemory()).conn)
	t.Run("direct", func(t *testing.T) {
		restored, reason := restoreOver(t, a.conn, backup)
		if reason != "" {
			t.Fatalf("restore blocked: %s", reason)
		}
		check(t, restored)
	})
	t.Run("remembered", func(t *testing.T) {
		between, _ := restoreOver(t, a.conn, plain)
		restored, reason := restoreOver(t, between, backup)
		if reason != "" {
			t.Fatalf("restore blocked: %s", reason)
		}
		check(t, restored)
	})
}

// The mark belongs to the state and comes with that of the backup, also if the replaced
// database had another one, or the backup has no state of the scope.
func TestRestoreTakesMarkOfBackup(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	setMark(t, a.conn, "finance", "handover", 0)
	setMark(t, a.conn, "inventory", nil, 0)
	setMark(t, a.conn, "members.bank", "other_base", 0)
	backup := backupOf(t, a.conn)
	setMark(t, a.conn, "finance", nil, 0)
	setMark(t, a.conn, "inventory", "handover", 0)
	setMark(t, a.conn, "members.bank", "handover", 0)
	setMark(t, a.conn, "members.core", "handover", 0)
	eachRestore(t, a, backup, func(t *testing.T, restored *sql.DB) {
		if got, want := queryString(t, restored, listMarks), "finance handover 0; inventory - 0; members.bank other_base 0"; got != want {
			t.Errorf("marks %q, want %q", got, want)
		}
	})
}

// All floors count as reached once only if both databases say so.
func TestRestoreNeedsBothForFloorsReached(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	setMark(t, a.conn, "finance", nil, 1)
	setMark(t, a.conn, "inventory", "other_base", 1)
	setMark(t, a.conn, "members.bank", nil, 0)
	setMark(t, a.conn, "members.contact", nil, 1)
	backup := backupOf(t, a.conn)
	setMark(t, a.conn, "inventory", nil, 0)
	setMark(t, a.conn, "members.bank", nil, 1)
	setMark(t, a.conn, "members.core", nil, 1)
	if _, err := a.conn.Exec(`DELETE FROM sync_scope_marks WHERE scope = 'members.contact'`); err != nil {
		t.Fatal(err)
	}
	eachRestore(t, a, backup, func(t *testing.T, restored *sql.DB) {
		if got, want := queryString(t, restored, listMarks), "finance - 1; inventory other_base 0; members.bank - 0; members.contact - 0"; got != want {
			t.Errorf("marks %q, want %q", got, want)
		}
	})

	// Marks remembered by an app version from before migration 68 say nothing.
	t.Run("marks of an older app version", func(t *testing.T) {
		between, _ := restoreOver(t, a.conn, backupOf(t, newNode(t, "p", transport.NewMemory()).conn))
		if _, err := between.Exec(`UPDATE sync_restore_marks SET marks = json_remove(marks, '$.floors_reached', '$.pinned_types')`); err != nil {
			t.Fatal(err)
		}
		restored, reason := restoreOver(t, between, backup)
		if got := queryString(t, restored, `SELECT SUM(floors_reached) FROM sync_scope_marks`); reason != "" || got != "0" {
			t.Errorf("%q, %s scopes with all floors reached, want 0", reason, got)
		}
	})
}

// The type of a pinned file is taken over if either database knows it. Should the two
// contradict each other, it is not taken for an ordinary one.
func TestRestoreKeepsPinnedTypes(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	setPinnedType(t, a.conn, "a both", "ordinary")
	setPinnedType(t, a.conn, "b backup", "unverified")
	setPinnedType(t, a.conn, "d differ", "ordinary")
	setPinnedType(t, a.conn, "e differ", "unverified")
	backup := backupOf(t, a.conn)
	if _, err := a.conn.Exec(`DELETE FROM sync_pinned_types WHERE hash != 'a both'`); err != nil {
		t.Fatal(err)
	}
	setPinnedType(t, a.conn, "c replaced", "ordinary")
	setPinnedType(t, a.conn, "d differ", "unverified")
	setPinnedType(t, a.conn, "e differ", "ordinary")
	eachRestore(t, a, backup, func(t *testing.T, restored *sql.DB) {
		want := "a both ordinary; b backup unverified; c replaced ordinary; d differ unverified; e differ unverified"
		if got := queryString(t, restored, listTypes); got != want {
			t.Errorf("types %q, want %q", got, want)
		}
	})
}

// Nothing of it is left once the device leaves the club or clears its data, so it says
// nothing about the scopes of the next club.
func TestLeavingForgetsScopeMarks(t *testing.T) {
	fill := func(t *testing.T, n *node) {
		setMark(t, n.conn, "finance", "handover", 1)
		setPinnedType(t, n.conn, "h", "unverified")
	}
	wantNone := func(t *testing.T, n *node) {
		t.Helper()
		if marks, types := queryString(t, n.conn, listMarks), queryString(t, n.conn, listTypes); marks != "" || types != "" {
			t.Errorf("marks %q and types %q are left", marks, types)
		}
	}
	t.Run("leave and join again", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		b.join(a.invite(acl.RoleCoach))
		fill(t, b)
		if err := b.club.CancelJoin(ctx); err != nil {
			t.Fatal(err)
		}
		wantNone(t, b)
		a.admit(b, acl.RoleTreasurer)
		wantNone(t, b)
	})
	t.Run("clear and join", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		fill(t, b)
		mark, err := LocalChangeMark(ctx, b.conn)
		if err != nil {
			t.Fatal(err)
		}
		if err := ClearSyncedData(ctx, b.conn, mark); err != nil {
			t.Fatal(err)
		}
		wantNone(t, b)
		a.admit(b, acl.RoleCoach)
		wantNone(t, b)
	})
	t.Run("create", func(t *testing.T) {
		n := newNode(t, "n", transport.NewMemory())
		fill(t, n)
		n.create("TSV").Wipe()
		wantNone(t, n)

		fill(t, n)
		if err := UndoCreate(ctx, n.conn); err != nil {
			t.Fatal(err)
		}
		wantNone(t, n)
	})
}
