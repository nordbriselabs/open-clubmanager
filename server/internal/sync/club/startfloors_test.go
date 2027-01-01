package club

import (
	"database/sql"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The floors a device named in its approvals (sync_start_floors, §8.4).

func setStartFloor(t *testing.T, conn *sql.DB, device, author string, seq int, hash string) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO sync_start_floors (scope, device_id, author, seq, hash) VALUES ('finance', ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET seq = excluded.seq, hash = excluded.hash`, device, author, seq, hash); err != nil {
		t.Fatal(err)
	}
}

const listStartFloors = `SELECT COALESCE(group_concat(device_id || ' ' || author || ' ' || seq || ' ' || hash, '; '), '')
	FROM (SELECT * FROM sync_start_floors ORDER BY device_id, author)`

// A restore keeps the higher floor of both databases, per stream and author.
func TestRestoreKeepsStartFloors(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	setStartFloor(t, a.conn, "b", "x", 3, "h3")
	setStartFloor(t, a.conn, "c", "x", 7, "h7")
	setStartFloor(t, a.conn, "d", "x", 2, "only the backup")
	backup := backupOf(t, a.conn)
	if _, err := a.conn.Exec(`DELETE FROM sync_start_floors WHERE device_id = 'd'`); err != nil {
		t.Fatal(err)
	}
	setStartFloor(t, a.conn, "b", "x", 5, "h5")
	setStartFloor(t, a.conn, "b", "y", 4, "other author")
	setStartFloor(t, a.conn, "c", "x", 6, "h6")
	eachRestore(t, a, backup, func(t *testing.T, restored *sql.DB) {
		want := "b x 5 h5; b y 4 other author; c x 7 h7; d x 2 only the backup"
		if got := queryString(t, restored, listStartFloors); got != want {
			t.Errorf("floors %q, want %q", got, want)
		}
	})
}

// They belong to the club: nothing is left for the next one.
func TestLeavingForgetsStartFloors(t *testing.T) {
	wantNone := func(t *testing.T, n *node) {
		t.Helper()
		if got := queryString(t, n.conn, listStartFloors); got != "" {
			t.Errorf("floors %q are left", got)
		}
	}
	t.Run("leave", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		b.join(a.invite(acl.RoleCoach))
		setStartFloor(t, b.conn, "a", "a", 1, "h")
		if err := b.club.CancelJoin(ctx); err != nil {
			t.Fatal(err)
		}
		wantNone(t, b)
	})
	t.Run("clear", func(t *testing.T) {
		b := newNode(t, "b", transport.NewMemory())
		setStartFloor(t, b.conn, "a", "a", 1, "h")
		mark, err := LocalChangeMark(ctx, b.conn)
		if err != nil {
			t.Fatal(err)
		}
		if err := ClearSyncedData(ctx, b.conn, mark); err != nil {
			t.Fatal(err)
		}
		wantNone(t, b)
	})
	t.Run("create", func(t *testing.T) {
		n := newNode(t, "n", transport.NewMemory())
		setStartFloor(t, n.conn, "a", "a", 1, "h")
		n.create("TSV").Wipe()
		wantNone(t, n)
		setStartFloor(t, n.conn, "a", "a", 1, "h")
		if err := UndoCreate(ctx, n.conn); err != nil {
			t.Fatal(err)
		}
		wantNone(t, n)
	})
}
