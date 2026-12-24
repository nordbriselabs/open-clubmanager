package collab

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// These tests join with replaceLocalData where the join cannot work, and check
// that local data is cleared only once it can (issue #619).

// tables returns the rows of every table of the database.
func (n *node) tables(t *testing.T) map[string]string {
	t.Helper()
	names := n.column(t, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	out := map[string]string{}
	for _, name := range names {
		rows, err := n.conn.Query(`SELECT * FROM "` + name + `"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for rows.Next() {
			vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&text, "%q\n", vals)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		out[name] = text.String()
	}
	return out
}

func (n *node) column(t *testing.T, query string) (out []string) {
	t.Helper()
	rows, err := n.conn.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// invitation creates a club on a new device and an invite for it.
func invitation(t *testing.T) (admin *node, dir string, inv *club.Invite) {
	t.Helper()
	ctx := context.Background()
	admin = newNode(t)
	made, err := admin.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	if inv, err = admin.svc.CreateInvite(ctx, acl.RoleCoach, "Erika"); err != nil {
		t.Fatal(err)
	}
	return admin, made.Path, inv
}

// mustRefuseJoin checks that joining the club in dir fails with want and
// leaves the database, the folder and the files next to the database alone.
func (n *node) mustRefuseJoin(t *testing.T, dir, code, password string, want error) {
	t.Helper()
	tables, folder, times := n.tables(t), files(t, dir, ""), tree(t, dir)
	_, err := n.svc.Join(context.Background(), dir, code, "Erika", "PC", password, true)
	if err == nil || (want != nil && !errors.Is(err, want)) {
		t.Errorf("join: %v, want %v", err, want)
	}
	for name, rows := range n.tables(t) {
		if rows != tables[name] {
			t.Errorf("%s changed:\n%s\nbefore:\n%s", name, rows, tables[name])
		}
	}
	if got := n.backups(t); len(got) != 0 {
		t.Errorf("backups %v", got)
	}
	if !maps.Equal(folder, files(t, dir, "")) || !maps.EqualFunc(times, tree(t, dir), time.Time.Equal) {
		t.Error("the folder changed")
	}
}

// A device that belongs to a club, or is joining one, is never cleared.
func TestJoinOnMemberChangesNothing(t *testing.T) {
	ctx := context.Background()
	_, other, inv := invitation(t)

	t.Run("member", func(t *testing.T) {
		n := newNode(t)
		n.member(t, 1, "Erika")
		if _, err := n.svc.Create(ctx, t.TempDir(), "SV", "Erika", "PC", "pw-b"); err != nil {
			t.Fatal(err)
		}
		n.member(t, 2, "Max")
		n.sync(t) // sync_streams
		n.member(t, 3, "Paul")
		if _, err := n.conn.Exec(`INSERT INTO sync_uploads (path, data) VALUES ('segments/x', x'01')`); err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"sync_outbox", "sync_uploads", "sync_streams", "sync_scopes"} {
			if n.count(t, `SELECT COUNT(*) FROM `+table) == 0 {
				t.Fatalf("%s is empty", table)
			}
		}
		n.mustRefuseJoin(t, other, inv.Code, "pw-b", club.ErrAlreadyInClub)
		// Also where the invite or the folder is wrong as well.
		n.mustRefuseJoin(t, other, "", "pw-b", club.ErrAlreadyInClub)
		n.mustRefuseJoin(t, t.TempDir(), inv.Code, "pw-b", club.ErrAlreadyInClub)
		if st := n.sync(t); st.Mode != club.StatusMember {
			t.Errorf("status %+v", st)
		}
	})

	t.Run("joining", func(t *testing.T) {
		n := newNode(t)
		if _, err := n.svc.Join(ctx, other, inv.Code, "Erika", "PC", "pw-b", false); err != nil {
			t.Fatal(err)
		}
		n.member(t, 1, "Erika")
		n.mustRefuseJoin(t, other, inv.Code, "pw-b", club.ErrAlreadyInClub)
	})

	// Create stopped before the storage location was stored. Without
	// sync_scopes and sync_streams this would look like an interrupted
	// recovery (club.RecoveryPending).
	t.Run("half created", func(t *testing.T) {
		n := newNode(t)
		n.member(t, 1, "Erika")
		if _, err := n.conn.Exec(`CREATE TRIGGER stop_here BEFORE UPDATE OF transport ON sync_club BEGIN SELECT RAISE(ABORT, 'stopped'); END`); err != nil {
			t.Fatal(err)
		}
		if _, err := n.svc.Create(ctx, t.TempDir(), "SV", "Erika", "PC", "pw-b"); err == nil || !strings.Contains(err.Error(), "stopped") {
			t.Fatalf("create: %v", err)
		}
		if _, err := n.conn.Exec(`DROP TRIGGER stop_here`); err != nil {
			t.Fatal(err)
		}
		mode := n.status(t).Mode
		n.mustRefuseJoin(t, other, inv.Code, "pw-b", club.ErrAlreadyInClub)
		if st := n.status(t); st.Mode != mode || st.Mode == ModeRecovering {
			t.Errorf("mode %s, before %s", st.Mode, mode)
		}
	})
}

// The password, the folder and the invite are checked before anything is
// cleared, and a join that cannot work creates no device keys.
func TestJoinChecksBeforeClearing(t *testing.T) {
	ctx := context.Background()
	newDevice := func(t *testing.T) *node {
		n := newNode(t)
		n.member(t, 1, "Erika")
		n.status(t) // opens the database for the service
		return n
	}
	noKeys := func(t *testing.T, n *node) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(filepath.Dir(n.path), "keys")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("device keys: %v", err)
		}
	}

	// Whether the password is the login password is checked by the caller. The
	// keys of the former identity need not open with it (issue #628, see
	// TestCopyWithoutUsableKeys), but the new ones have to be stored.
	t.Run("password", func(t *testing.T) {
		_, dir, inv := invitation(t)
		n := newDevice(t)
		if _, err := n.svc.newDevice(ctx, "pw-b"); err != nil {
			t.Fatal(err)
		}
		n.restart(t, "another password")
		n.mustRefuseJoin(t, dir, inv.Code, "", nil)
	})
	t.Run("password of a new device", func(t *testing.T) {
		_, dir, inv := invitation(t)
		n := newDevice(t)
		n.mustRefuseJoin(t, dir, inv.Code, "", nil) // keys cannot be stored without one
		noKeys(t, n)
	})
	t.Run("unknown invite", func(t *testing.T) {
		_, dir, _ := invitation(t)
		n := newDevice(t)
		n.mustRefuseJoin(t, dir, club.FormatInviteCode(make([]byte, 5), make([]byte, 10)), "pw-b", club.ErrInviteUnknown)
		noKeys(t, n)
	})
	t.Run("used invite", func(t *testing.T) {
		a, dir, inv := invitation(t)
		c := newNode(t)
		if _, err := c.svc.Join(ctx, dir, inv.Code, "Max", "PC", "pw-c", false); err != nil {
			t.Fatal(err)
		}
		safety := exchange(t, a, c)
		a.approve(t, a.svc.Requests()[0].DeviceID, safety)
		a.sync(t)
		n := newDevice(t)
		n.mustRefuseJoin(t, dir, inv.Code, "pw-b", club.ErrInviteUsed)
		noKeys(t, n)
	})
	t.Run("malformed invite", func(t *testing.T) {
		_, dir, _ := invitation(t)
		newDevice(t).mustRefuseJoin(t, dir, "ABC", "pw-b", club.ErrBadInviteCode)
	})
	t.Run("no club in the folder", func(t *testing.T) {
		_, _, inv := invitation(t)
		newDevice(t).mustRefuseJoin(t, t.TempDir(), inv.Code, "pw-b", ErrNoClubInFolder)
	})
	t.Run("unreadable folder", func(t *testing.T) {
		_, dir, inv := invitation(t)
		// Not a missing invite: reading below invites/ fails.
		if err := os.RemoveAll(filepath.Join(dir, "invites")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "invites"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		n := newDevice(t)
		n.mustRefuseJoin(t, dir, inv.Code, "pw-b", nil)
		noKeys(t, n)
	})
}

// What changes while the backup is written still keeps the local data, and
// the backup that nobody needs is removed.
func TestJoinRefusedAfterBackup(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name    string
		change  func(t *testing.T, a, b *node, inv *club.Invite)
		want    error
		members int
	}{
		{"local change", func(t *testing.T, _, b *node, _ *club.Invite) { b.member(t, 2, "Max") }, club.ErrLocalData, 2},
		{"invite withdrawn", func(t *testing.T, a, _ *node, inv *club.Invite) {
			if err := a.svc.WithdrawInvite(ctx, encodeID(inv.ID)); err != nil {
				t.Fatal(err)
			}
		}, club.ErrInviteUnknown, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, dir, inv := invitation(t)
			b := newNode(t)
			b.member(t, 1, "Erika")
			changed := false
			b.svc.Now = func() time.Time { // called for the name of the backup
				if !changed {
					changed = true
					c.change(t, a, b, inv)
				}
				return time.Now()
			}
			if _, err := b.svc.Join(ctx, dir, inv.Code, "Erika", "PC", "pw-b", true); !errors.Is(err, c.want) || !changed {
				t.Fatalf("join: %v", err)
			}
			if got := b.count(t, `SELECT COUNT(*) FROM members`); got != c.members || len(b.backups(t)) != 0 || b.status(t).Mode != "local" {
				t.Errorf("%d members, backups %v, status %+v", got, b.backups(t), b.status(t))
			}
			if _, err := os.Stat(filepath.Join(dir, "requests")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("requests: %v", err)
			}
		})
	}
}

// open starts the app on the database at path, for example a backup, and logs
// in.
func open(t *testing.T, path, password string) *node {
	t.Helper()
	conn, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	n := &node{conn: conn, path: path}
	n.restart(t, password)
	return n
}

// A backup made by the first join holds no device identity: the device that
// joined has one the club knows, and the backup lacks its streams. Whoever
// opens the backup gets a new device, which can join or recover the club.
func TestBackupOfFirstJoinIsANewDevice(t *testing.T) {
	ctx := context.Background()
	admin, b := newNode(t), newNode(t)
	made, err := admin.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	dir, kit := made.Path, made.RecoveryKit
	inv, err := admin.svc.CreateInvite(ctx, acl.RoleBoard, "Erika")
	if err != nil {
		t.Fatal(err)
	}
	b.member(t, 1, "Erika")
	if _, err := b.svc.Join(ctx, dir, inv.Code, "Erika", "PC", "pw-b", true); err != nil {
		t.Fatal(err)
	}
	joined := b.svc.dev.ID
	safety := exchange(t, admin, b)
	b.confirm(t, admin.approve(t, joined, safety))
	b.member(t, 50, "Kim") // the device has streams the backup lacks
	b.sync(t)
	admin.sync(t)
	if admin.count(t, `SELECT COUNT(*) FROM members WHERE number = 50`) != 1 {
		t.Fatal("the change of the device that joined did not arrive")
	}
	backups := b.backups(t)
	if len(backups) != 1 {
		t.Fatalf("backups %v", backups)
	}
	// The original stays as it is: each case opens its own copy, next to the
	// same device keys.
	data, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	reopen := func(t *testing.T, name string) *node {
		t.Helper()
		path := filepath.Join(filepath.Dir(b.path), name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		n := open(t, path, "pw-b")
		if n.count(t, `SELECT COUNT(*) FROM members`) != 1 {
			t.Error("the backup lacks the member")
		}
		return n
	}

	t.Run("no identity", func(t *testing.T) {
		n := reopen(t, "identity.db")
		if n.count(t, `SELECT COUNT(*) FROM sync_device WHERE device_id IS NULL AND sign_key_ref IS NULL`) != 1 ||
			n.count(t, `SELECT COUNT(*) FROM sync_field_clock WHERE device_id IS NOT NULL`) != 0 {
			t.Error("the backup holds the identity of the device that joined")
		}
	})
	t.Run("join again", func(t *testing.T) {
		next, err := admin.svc.CreateInvite(ctx, acl.RoleCoach, "Erika")
		if err != nil {
			t.Fatal(err)
		}
		n := reopen(t, "join.db")
		if _, err := n.svc.Join(ctx, dir, next.Code, "Erika", "PC", "pw-b", true); err != nil {
			t.Fatal(err)
		}
		admin.sync(t)
		if reqs := admin.svc.Requests(); len(reqs) != 1 || reqs[0].Err != nil {
			t.Fatalf("requests %+v", reqs)
		}
		n.sync(t)
		admin.sync(t)
		st, err := n.svc.JoinState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := n.confirm(t, admin.approve(t, n.svc.dev.ID, st.Code)); got.Mode != club.StatusMember || got.DeviceID == joined {
			t.Errorf("status %+v", got)
		}
	})
	t.Run("recover", func(t *testing.T) {
		n := reopen(t, "recover.db")
		if err := n.svc.Recover(ctx, dir, kit, "Erika", "PC", "pw-b", true, "", nil); err != nil {
			t.Fatal(err)
		}
		if n.svc.dev.ID == joined {
			t.Error("the recovery took over the device that joined")
		}
		n.sync(t)
		n.member(t, 77, "Max")
		n.sync(t)
		admin.sync(t)
		if got := admin.count(t, `SELECT COUNT(*) FROM members WHERE number = 77`); got != 1 {
			t.Errorf("the change did not arrive: %+v", admin.status(t))
		}
	})
}

// Creating the device identity is no local change: the mark of a backup made
// before it stays valid.
func TestDeviceIdentityKeepsLocalChangeMark(t *testing.T) {
	ctx := context.Background()
	n := newNode(t)
	n.member(t, 1, "Erika")
	n.status(t) // opens the database for the service
	before, err := club.LocalChangeMark(ctx, n.conn)
	if err != nil {
		t.Fatal(err)
	}
	outbox := n.tables(t)["sync_outbox"]
	if _, err := n.svc.newDevice(ctx, "pw-b"); err != nil {
		t.Fatal(err)
	}
	if after, err := club.LocalChangeMark(ctx, n.conn); err != nil || after != before || before == 0 {
		t.Errorf("mark %d, before %d, %v", after, before, err)
	}
	if n.tables(t)["sync_outbox"] != outbox {
		t.Error("the outbox changed")
	}
}

// If the request cannot be written after clearing, the backup holds the data,
// and the join works once the folder does.
func TestJoinFailedAfterClearingKeepsBackup(t *testing.T) {
	ctx := context.Background()
	_, dir, inv := invitation(t)
	b := newNode(t)
	b.member(t, 1, "Erika")
	blocked := filepath.Join(dir, filepath.Dir(layout.RequestPath("x")))
	if err := os.RemoveAll(blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Join(ctx, dir, inv.Code, "Erika", "PC", "pw-b", true); err == nil {
		t.Fatal("join without a place for the request")
	}
	backups := b.backups(t)
	if len(backups) != 1 || b.count(t, `SELECT COUNT(*) FROM members`) != 0 || b.status(t).Mode != "local" {
		t.Fatalf("backups %v, status %+v", backups, b.status(t))
	}
	if members, clubs := backupCounts(t, backups[0]); members != 1 || clubs != 0 {
		t.Errorf("the backup holds %d members and %d clubs", members, clubs)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Join(ctx, dir, inv.Code, "Erika", "PC", "pw-b", true); err != nil {
		t.Fatal(err)
	}
	if st := b.status(t); st.Mode != club.StatusJoining || len(b.backups(t)) != 1 {
		t.Errorf("status %+v, backups %v", st, b.backups(t))
	}
}
