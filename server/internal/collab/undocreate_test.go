package collab

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// These tests stop creating a club before it was confirmed (§17.1) and undo it
// (issue #620).

// creations are the points at which creating a club stops once it is stored. At
// the last one the recovery kit was returned already.
var creations = []interruption{
	{name: "upload", set: func(f *stopFolder) { f.before = nth(1, created("snapshots/", "")) }},
	{name: "between the uploads", set: func(f *stopFolder) { f.after = nth(2, created("snapshots/", "")) }},
	{name: "refresh", set: func(f *stopFolder) { f.before = nth(1, listed) }},
	{name: "storage location", adopt: true},
}

// synced returns the rows of every synced table, in a fixed order.
func (n *node) synced(t *testing.T) map[string]string {
	t.Helper()
	all, out := n.tables(t), map[string]string{}
	for _, table := range db.SyncedTables {
		rows, ok := all[table.Name]
		if !ok {
			t.Fatalf("no table %s", table.Name)
		}
		lines := strings.Split(rows, "\n")
		slices.Sort(lines)
		out[table.Name] = strings.Join(lines, "\n")
	}
	return out
}

func mustEqual(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	for name := range want {
		if got[name] != want[name] {
			t.Errorf("%s: %s differs:\n%s\nwant:\n%s", what, name, got[name], want[name])
		}
	}
	if len(got) != len(want) {
		t.Errorf("%s: %d entries, want %d", what, len(got), len(want))
	}
}

func (n *node) undoBackups(t *testing.T) []string {
	t.Helper()
	out, err := filepath.Glob(filepath.Join(filepath.Dir(n.path), "clubmanager-vor-neuanlegen-*.db"))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// change writes to several data areas: it changes the member with number 1, adds
// one with contact and bank data and a booking, and deletes another member.
func (n *node) change(t *testing.T) {
	t.Helper()
	ctx, st := context.Background(), store.New(n.conn)
	id := n.column(t, `SELECT id FROM members WHERE number = 1`)[0]
	number := 100 + n.count(t, `SELECT COUNT(*) FROM members`)
	mail, iban := fmt.Sprintf("kim%d@example.org", number), "DE02120300000000202051"
	if _, err := st.UpdateMember(ctx, id, store.MemberInput{Number: 1, FirstName: "Erika", LastName: fmt.Sprintf("Muster-%d", number)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMember(ctx, store.MemberInput{Number: number, FirstName: "Kim", LastName: "Muster",
		Contact: store.MemberContact{Email: &mail}, Bank: store.MemberBank{IBAN: &iban}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTransaction(ctx, store.TransactionInput{Date: time.Now(), Description: "Kasse", Amount: 12.5, Type: "income"}); err != nil {
		t.Fatal(err)
	}
	gone, err := st.CreateMember(ctx, store.MemberInput{Number: number + 500, FirstName: "Paul", LastName: "Muster"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteMember(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
}

func (n *node) create(shared string) (*CreateResult, error) {
	return n.newClub(context.Background(), shared, "TSV", "Erika", "PC", "pw-b")
}

// halfCreated is a device with data on which creating a club in shared stopped at
// p. left is the folder of that club.
func halfCreated(t *testing.T, shared string, p interruption, crashes bool) (n *node, left string) {
	t.Helper()
	n = newNode(t)
	n.member(t, 1, "Erika")
	n.change(t)
	n.interrupt(t, p, crashes, func() error { _, err := n.create(shared); return err })
	return n, filepath.Join(shared, ClubFolderName("TSV"))
}

// mustBeCreating checks that n reports the interrupted creation with its folder,
// and that everything but undoing it is refused with its own error and changes
// nothing.
func (n *node) mustBeCreating(t *testing.T, folder string) {
	t.Helper()
	ctx := context.Background()
	before := n.tables(t)
	for _, st := range []*Status{n.status(t), n.sync(t)} {
		if st.Mode != ModeCreating || st.StoragePath != folder || st.ClubName != "TSV" || st.StorageError || st.LastError != "" ||
			st.Locked || st.IsAdmin || st.Permissions[db.ScopeMembersCore] != PermNone {
			t.Fatalf("status %+v", st)
		}
	}
	if _, err := n.create(t.TempDir()); !errors.Is(err, club.ErrCreationPending) {
		t.Errorf("create: %v", err)
	}
	if _, err := n.svc.Join(ctx, t.TempDir(), "", "Erika", "PC", "pw-b", true); !errors.Is(err, club.ErrCreationPending) {
		t.Errorf("join: %v", err)
	}
	if err := n.svc.CancelJoin(ctx); err == nil {
		t.Error("cancelled a join")
	}
	mustEqual(t, "a refused action", n.tables(t), before)
}

// Wherever creating a club stops, by an error or a crash, undoing it gives back
// all data, with changes made since, and leaves the folder alone. A new club of
// the same name in the same place then holds everything for a second device.
func TestUndoCreate(t *testing.T) {
	ctx := context.Background()
	for _, p := range creations {
		for _, crashes := range []bool{false, true} {
			name := p.name + ", error"
			if crashes {
				if p.adopt {
					continue // leaves the same database as the error
				}
				name = p.name + ", crash"
			}
			t.Run(name, func(t *testing.T) {
				shared := t.TempDir()
				n, left := halfCreated(t, shared, p, crashes)
				if n.numbered(t, 1) != 1 {
					t.Fatal("the member is gone")
				}
				n.mustBeCreating(t, left)
				n.restart(t, "pw-b")
				n.mustBeCreating(t, left)
				id := n.deviceID(t)

				n.member(t, 2, "Max")
				n.change(t)
				data, folder := n.synced(t), files(t, shared, "")
				local := map[string]string{}
				for _, table := range []string{"sync_outbox", "sync_field_clock"} {
					if local[table] = n.tables(t)[table]; local[table] == "" {
						t.Fatalf("%s is empty", table)
					}
				}
				if err := n.svc.UndoCreate(ctx, false); err != nil {
					t.Fatal(err)
				}
				mustEqual(t, "undone", n.synced(t), data)
				mustEqual(t, "folder", files(t, shared, ""), folder)
				for table, rows := range local {
					if n.tables(t)[table] != rows {
						t.Errorf("%s changed", table)
					}
				}
				for _, table := range []string{"sync_club", "sync_acl", "sync_keys", "sync_scopes", "sync_uploads", "sync_own_snapshots"} {
					if c := n.count(t, `SELECT COUNT(*) FROM `+table); c != 0 {
						t.Errorf("%d rows left in %s", c, table)
					}
				}
				if st := n.status(t); st.Mode != "local" || st.Permissions[db.ScopeMembersCore] != PermWrite || st.StoragePath != "" {
					t.Errorf("status %+v", st)
				}
				// The backup has the same data, on a device without a club.
				backups := n.undoBackups(t)
				if len(backups) != 1 {
					t.Fatalf("backups %v", backups)
				}
				b := open(t, backups[0], "pw-b")
				mustEqual(t, "backup", b.synced(t), data)
				if st := b.status(t); st.Mode != "local" {
					t.Errorf("mode of the backup %s", st.Mode)
				}
				if err := n.svc.UndoCreate(ctx, false); !errors.Is(err, club.ErrNoClub) {
					t.Errorf("again: %v", err)
				}

				made, err := n.create(shared)
				if err != nil {
					t.Fatal(err)
				}
				if made.Path != left+" (2)" || made.RecoveryKit == "" || n.deviceID(t) == id {
					t.Errorf("new club in %s, device %s, before %s", made.Path, n.deviceID(t), id)
				}
				mustEqual(t, "left folder", files(t, left, ""), folder)
				if st := n.sync(t); st.Mode != club.StatusMember || !st.IsAdmin || st.LastError != "" {
					t.Fatalf("status %+v", st)
				}
				mustEqual(t, "new club", n.synced(t), data)
				if p.name != "upload" && !p.adopt {
					return // the database is the same for all points
				}
				c := newNode(t)
				c.join(t, made.Path, n.invite(t))
				admitted(t, n, c)
				mustEqual(t, "second device", c.synced(t), n.synced(t))
			})
		}
	}
}

// A device that got stuck before the app noted the folder is recognized as well,
// also with locked keys and with the folder gone.
func TestUndoCreateOfAnOlderApp(t *testing.T) {
	shared := t.TempDir()
	n, left := halfCreated(t, shared, creations[0], false)
	if _, err := n.conn.Exec(`DELETE FROM sync_unfinished_clubs`); err != nil {
		t.Fatal(err)
	}
	n.restart(t, "another user")
	if n.svc.dev != nil {
		t.Fatal("unlocked")
	}
	if st := n.status(t); st.Mode != ModeCreating || st.StoragePath != "" || st.Locked {
		t.Fatalf("status %+v", st)
	}
	data := n.synced(t)
	n.mustNotUndo(t, left, club.ErrUnfinishedUnchecked)
	if err := n.svc.UndoCreate(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, "undone", n.synced(t), data)
	if made, err := n.create(shared); err != nil || made.Path != left+" (2)" {
		t.Fatalf("create: %+v, %v", made, err)
	}
}

func TestUndoCreateWithFolderGone(t *testing.T) {
	shared := t.TempDir()
	n, left := halfCreated(t, shared, creations[0], false)
	if err := os.RemoveAll(left); err != nil {
		t.Fatal(err)
	}
	n.restart(t, "pw-b")
	n.mustBeCreating(t, left)
	n.mustNotUndo(t, shared, club.ErrUnfinishedUnchecked)
	if err := n.svc.UndoCreate(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	// Nothing is left there, so the first name is free again.
	if made, err := n.create(shared); err != nil || made.Path != left {
		t.Fatalf("create: %+v, %v", made, err)
	}
}

// mustNotUndo checks that UndoCreate fails with want (nil: any error) and changes
// neither the database nor the folder. Only for club.ErrUnfinishedUnchecked the
// person's agreement would make a difference.
func (n *node) mustNotUndo(t *testing.T, folder string, want error) {
	t.Helper()
	tables, before, backups := n.tables(t), files(t, folder, ""), n.undoBackups(t)
	for _, accept := range []bool{false, true} {
		if accept && want == club.ErrUnfinishedUnchecked {
			continue
		}
		if err := n.svc.UndoCreate(context.Background(), accept); err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("undo, agreed %v: %v, want %v", accept, err, want)
		}
	}
	mustEqual(t, "database", n.tables(t), tables)
	if !maps.Equal(before, files(t, folder, "")) || !slices.Equal(backups, n.undoBackups(t)) {
		t.Error("files changed")
	}
}

// Once another device has to do with the club it stays.
func TestUndoCreateRefusedForUsedClub(t *testing.T) {
	const other = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	n, left := halfCreated(t, t.TempDir(), creations[2], false)
	for _, path := range []string{
		layout.RequestPath(other),
		layout.InvitePath(strings.Repeat("a", 64)),
		layout.ACLPath(2, [32]byte{1}),
		layout.ACLPath(1, [32]byte{1}),
		layout.KeyPath(db.ScopeFinance, 1, other),
		layout.KeyPath(db.ScopeFinance, 2, n.deviceID(t)),
		layout.SegmentPath(other, db.ScopeFinance, 1),
		layout.SegmentPath(n.deviceID(t), db.ScopeFinance, 1),
		layout.SnapshotPath(db.ScopeFinance, 1, "0123456789ab-0000", other),
	} {
		file := filepath.Join(left, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		n.mustNotUndo(t, left, club.ErrUnfinishedClubInUse)
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	// Files that are none of the club do not matter.
	if err := os.WriteFile(filepath.Join(left, "desktop.ini"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := n.svc.UndoCreate(context.Background(), false); err != nil {
		t.Fatal(err)
	}
}

// Nothing but an interrupted creation is undone.
func TestUndoCreateRefusedElsewhere(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	member := newNode(t)
	made, err := member.create(shared)
	if err != nil {
		t.Fatal(err)
	}
	code := member.invite(t)
	member.mustNotUndo(t, shared, club.ErrAlreadyInClub)

	joining := newNode(t)
	joining.join(t, made.Path, code)
	joining.mustNotUndo(t, shared, club.ErrAlreadyInClub)

	recovering := newNode(t)
	recovering.interrupt(t, interruptions[2], true, func() error {
		return recovering.svc.Recover(ctx, made.Path, made.RecoveryKit, "Max", "PC", "pw-b", false, "", nil)
	})
	recovering.mustNotUndo(t, shared, club.ErrRecoveryPending)

	newNode(t).mustNotUndo(t, shared, club.ErrNoClub)

	// A member whose folder is gone.
	if err := os.Rename(made.Path, made.Path+" moved"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []*node{member, joining} {
		n.restart(t, "pw-b")
		n.mustNotUndo(t, shared, club.ErrAlreadyInClub)
		if st := n.status(t); st.Mode == ModeCreating || !st.StorageError {
			t.Errorf("status %+v", st)
		}
	}
}

// Without a backup nothing is undone, and neither if the club cannot be removed.
func TestUndoCreateFails(t *testing.T) {
	n, left := halfCreated(t, t.TempDir(), creations[0], false)
	n.svc.Now = func() time.Time { return time.Unix(1<<30, 0) }
	taken := filepath.Join(filepath.Dir(n.path), "clubmanager-vor-neuanlegen-"+n.svc.Now().Format("20060102-150405")+".db")
	if err := os.WriteFile(taken, []byte("something else"), 0o600); err != nil {
		t.Fatal(err)
	}
	n.mustNotUndo(t, left, nil)
	if b, err := os.ReadFile(taken); err != nil || string(b) != "something else" {
		t.Errorf("the file was changed: %v", err)
	}
	if err := os.Remove(taken); err != nil {
		t.Fatal(err)
	}
	if _, err := n.conn.Exec(`CREATE TRIGGER stop_here BEFORE DELETE ON sync_club BEGIN SELECT RAISE(ABORT, 'stopped'); END`); err != nil {
		t.Fatal(err)
	}
	n.mustNotUndo(t, left, nil)
	if _, err := n.conn.Exec(`DROP TRIGGER stop_here`); err != nil {
		t.Fatal(err)
	}
	if err := n.svc.UndoCreate(context.Background(), false); err != nil {
		t.Fatal(err)
	}
}

// Creating a club that stops before it is stored leaves the device without a
// club. What it wrote to the folder is not in the way of the next attempt, but
// the club of someone else is.
func TestCreateNextToUnfinishedClub(t *testing.T) {
	for _, stop := range []func(op, path string) bool{created(layout.GenesisSig, ""), created(layout.Genesis, ".json"), created("keys/", "")} {
		shared := t.TempDir()
		n, left := halfCreated(t, shared, interruption{set: func(f *stopFolder) { f.after = nth(1, stop) }}, false)
		if st := n.status(t); st.Mode != "local" {
			t.Fatalf("status %+v", st)
		}
		before := files(t, left, "")
		if len(before) == 0 {
			t.Fatal("nothing was written")
		}
		made, err := n.create(shared)
		if err != nil || made.Path != left+" (2)" {
			t.Fatalf("create: %+v, %v", made, err)
		}
		mustEqual(t, "left folder", files(t, left, ""), before)
		if readClub(left) == nil {
			continue
		}
		if _, err := newNode(t).create(shared); !errors.Is(err, ErrClubExists) {
			t.Fatalf("another device: %v", err)
		}
	}

	shared := t.TempDir()
	if _, err := newNode(t).create(shared); err != nil {
		t.Fatal(err)
	}
	if _, err := newNode(t).create(shared); !errors.Is(err, ErrClubExists) {
		t.Fatalf("the club of another device: %v", err)
	}
}
