package collab

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests interrupt a recovery on a new device (§17.5) and go on with it
// (issue #544).

var errGone = errors.New("folder gone")

// crash is what a test panics with where the app ends. Nothing of the code
// under test handles it, so only deferred functions still run.
type crash struct{}

// stopFolder is a folder that fails, or ends the app, at one point.
type stopFolder struct {
	transport.Transport
	before func(op, path string) bool // stops without doing op
	after  func(op, path string) bool // stops once op was done
	crash  bool
	hit    bool
	gone   bool
}

func (f *stopFolder) stop() error {
	f.hit = true
	if f.crash {
		panic(crash{})
	}
	f.gone = true
	return errGone
}

func (f *stopFolder) run(op, path string, do func() error) error {
	if f.gone {
		return errGone
	}
	if f.before != nil && f.before(op, path) {
		return f.stop()
	}
	if err := do(); err != nil {
		return err
	}
	if f.after != nil && f.after(op, path) {
		return f.stop()
	}
	return nil
}

func (f *stopFolder) List(ctx context.Context, prefix string) (out []transport.FileInfo, err error) {
	err = f.run("list", prefix, func() error { out, err = f.Transport.List(ctx, prefix); return err })
	return out, err
}

func (f *stopFolder) Create(ctx context.Context, path string, data []byte) error {
	return f.run("create", path, func() error { return f.Transport.Create(ctx, path, data) })
}

// interruption is a point at which a recovery stops.
type interruption struct {
	name    string
	set     func(f *stopFolder)
	adopt   bool // stops when the storage location is stored
	cleared bool // the local data is gone by then
	written bool // the folder holds the new version
}

func nth(n int, is func(op, path string) bool) func(op, path string) bool {
	return func(op, path string) bool {
		if is(op, path) {
			n--
			return n == 0
		}
		return false
	}
}

func created(prefix, suffix string) func(op, path string) bool {
	return func(op, path string) bool {
		return op == "create" && strings.HasPrefix(path, prefix) && strings.HasSuffix(path, suffix)
	}
}

func listed(op, path string) bool { return op == "list" && path == layout.ACLDir }

var interruptions = []interruption{
	{name: "after the row", set: func(f *stopFolder) { f.before = nth(1, listed) }},
	{name: "after clearing", cleared: true, set: func(f *stopFolder) { f.before = nth(1, created("keys/", "")) }},
	{name: "between the key files", cleared: true, set: func(f *stopFolder) { f.after = nth(3, created("keys/", "")) }},
	{name: "after the key files", cleared: true, set: func(f *stopFolder) { f.before = nth(1, created(layout.ACLDir, layout.SigSuffix)) }},
	{name: "after the signature", cleared: true, set: func(f *stopFolder) { f.after = nth(1, created(layout.ACLDir, layout.SigSuffix)) }},
	{name: "after the access list", cleared: true, written: true, set: func(f *stopFolder) { f.after = nth(1, created(layout.ACLDir, ".json")) }},
	{name: "before the storage location", cleared: true, written: true, adopt: true},
}

// interrupt runs recoverClub, which may also create a club, until it stops at p,
// by an error or by a crash.
func (n *node) interrupt(t *testing.T, p interruption, crashes bool, recoverClub func() error) {
	t.Helper()
	var f *stopFolder
	if p.adopt {
		if _, err := n.conn.Exec(`CREATE TRIGGER stop_here BEFORE UPDATE OF transport ON sync_club BEGIN SELECT RAISE(ABORT, 'stopped'); END`); err != nil {
			t.Fatal(err)
		}
	} else {
		n.svc.recoverFolder = func(tr transport.Transport) transport.Transport {
			f = &stopFolder{Transport: tr, crash: crashes}
			p.set(f)
			return f
		}
		n.svc.createFolder = n.svc.recoverFolder
	}
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(crash); !ok {
					panic(r)
				}
				err = errors.New("crashed")
			}
		}()
		return recoverClub()
	}()
	if err == nil {
		t.Fatal("the recovery was not interrupted")
	}
	if p.adopt {
		if !strings.Contains(err.Error(), "stopped") {
			t.Fatal(err)
		}
		if _, err := n.conn.Exec(`DROP TRIGGER stop_here`); err != nil {
			t.Fatal(err)
		}
	} else if f == nil || !f.hit {
		t.Fatalf("the recovery failed elsewhere: %v", err)
	}
	n.svc.recoverFolder, n.svc.createFolder = nil, nil
}

// restart ends the app and logs in again.
func (n *node) restart(t *testing.T, password string) {
	t.Helper()
	if err := n.conn.Close(); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(context.Background(), n.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	n.conn = conn
	n.svc = New(func() *sql.DB { return n.conn }, func() string { return n.path })
	n.svc.WorkFactor = 10
	if err := n.svc.Unlock(context.Background(), password); err != nil {
		t.Fatal(err)
	}
}

func (n *node) member(t *testing.T, number int, name string) {
	t.Helper()
	if _, err := store.New(n.conn).CreateMember(context.Background(), store.MemberInput{Number: number, FirstName: name, LastName: "Muster"}); err != nil {
		t.Fatal(err)
	}
}

// files returns the content of every file below dir/sub.
func files(t *testing.T, dir, sub string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for p := range tree(t, filepath.Join(dir, sub)) {
		if b, err := os.ReadFile(p); err == nil {
			out[p] = string(b)
		}
	}
	return out
}

// mustBeRecovering checks that n reports the interrupted recovery, that
// everything but the recovery is refused with its own error, and that this
// changes nothing.
func (n *node) mustBeRecovering(t *testing.T, folder string) {
	t.Helper()
	ctx := context.Background()
	members, before := n.count(t, `SELECT COUNT(*) FROM members`), files(t, folder, "")
	for _, st := range []*Status{n.status(t), n.sync(t)} {
		if st.Mode != ModeRecovering || st.StorageError || st.LastError != "" || st.Locked || st.IsAdmin || st.Permissions[db.ScopeMembersCore] != PermNone {
			t.Fatalf("status %+v", st)
		}
	}
	if _, err := n.svc.Devices(ctx); !errors.Is(err, club.ErrRecoveryPending) {
		t.Errorf("devices: %v", err)
	}
	if _, err := n.svc.Create(ctx, t.TempDir(), "TSV 2", "Erika", "PC", "pw-b"); !errors.Is(err, club.ErrRecoveryPending) {
		t.Errorf("create: %v", err)
	}
	if _, err := n.svc.Join(ctx, folder, "", "Erika", "PC", "pw-b", true); !errors.Is(err, club.ErrRecoveryPending) {
		t.Errorf("join: %v", err)
	}
	if err := n.svc.CancelJoin(ctx); !errors.Is(err, club.ErrNotJoining) {
		t.Errorf("cancel: %v", err)
	}
	if n.count(t, `SELECT COUNT(*) FROM members`) != members || n.count(t, `SELECT COUNT(*) FROM sync_club`) != 1 || !maps.Equal(before, files(t, folder, "")) {
		t.Fatal("a refused action changed something")
	}
}

func (n *node) preview(t *testing.T, folder, kit string) *RecoveryPreview {
	t.Helper()
	p, err := n.svc.PreviewRecovery(context.Background(), folder, kit)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// backupCounts returns how many members and clubs the backup at path holds.
func backupCounts(t *testing.T, path string) (members, clubs int) {
	t.Helper()
	conn, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	b := &node{conn: conn}
	return b.count(t, `SELECT COUNT(*) FROM members`), b.count(t, `SELECT COUNT(*) FROM sync_club`)
}

// Wherever a recovery on a new device stops, by an error or a crash, the kit
// and the folder finish it, also after a restart: with the same device keys,
// one entry in the access list, no key file changed and no local data lost.
func TestResumeRecovery(t *testing.T) {
	for _, p := range interruptions {
		for _, crashes := range []bool{false, true} {
			name := p.name + ", error"
			if crashes {
				if p.adopt {
					continue // leaves the same database as the error
				}
				name = p.name + ", crash"
			}
			t.Run(name, func(t *testing.T) { testResume(t, p, crashes) })
		}
	}
}

func testResume(t *testing.T, p interruption, crashes bool) {
	ctx := context.Background()
	a, b := newNode(t), newNode(t)
	made, err := a.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	dir, kit := made.Path, made.RecoveryKit
	b.member(t, 1, "Erika")
	first := b.preview(t, dir, kit)
	b.interrupt(t, p, crashes, func() error {
		return b.svc.Recover(ctx, dir, kit, "Erika", "PC", "pw-b", true, "", &first.StateID)
	})
	if !p.cleared && !crashes {
		// Nothing was signed: the device is as before.
		if st := b.status(t); st.Mode != "local" || b.count(t, `SELECT COUNT(*) FROM members`) != 1 || len(b.backups(t)) != 0 {
			t.Fatalf("status %+v, backups %v", st, b.backups(t))
		}
		return
	}
	b.mustBeRecovering(t, dir)
	id := b.svc.dev.ID
	b.restart(t, "pw-b")
	b.mustBeRecovering(t, dir)
	b.svc.Now = func() time.Time { return time.Now().Add(time.Minute) } // the name of the second backup
	if b.svc.dev.ID != id {
		t.Fatal("another identity after the restart")
	}
	firstBackups := b.backups(t)
	if p.cleared {
		if len(firstBackups) != 1 {
			t.Fatalf("backups %v", firstBackups)
		}
		if m, _ := backupCounts(t, firstBackups[0]); m != 1 {
			t.Fatalf("%d members in the first backup", m)
		}
	}

	// New data since then.
	b.member(t, 2, "Max")
	members := b.count(t, `SELECT COUNT(*) FROM members`)
	unchanged := func(what string) {
		t.Helper()
		if st := b.status(t); st.Mode != ModeRecovering || b.count(t, `SELECT COUNT(*) FROM members`) != members || !slices.Equal(b.backups(t), firstBackups) {
			t.Fatalf("%s: status %+v, backups %v", what, st, b.backups(t))
		}
	}
	next := b.preview(t, dir, kit)
	if p.written {
		if next.StateID == first.StateID || len(next.Devices) != 2 || !slices.ContainsFunc(next.Devices, func(d DeviceInfo) bool { return d.Me && d.DeviceID == id }) {
			t.Fatalf("preview of the written version %+v", next)
		}
		if err := b.svc.Recover(ctx, dir, kit, "Erika", "PC", "pw-b", true, "", &first.StateID); !errors.Is(err, club.ErrStateChanged) {
			t.Fatalf("with the earlier state: %v", err)
		}
		unchanged("with the earlier state")
	} else if len(next.Devices) != 1 {
		t.Fatalf("preview %+v", next)
	}
	if err := b.svc.Recover(ctx, dir, kit, "Erika", "PC", "pw-b", false, "", &next.StateID); !errors.Is(err, club.ErrLocalData) {
		t.Fatalf("without consent: %v", err)
	}
	unchanged("without consent")

	keys := files(t, dir, "keys")
	if err := b.svc.Recover(ctx, dir, kit, "Erika", "PC", "pw-b", true, "", &next.StateID); err != nil {
		t.Fatal(err)
	}
	for path, data := range files(t, dir, "keys") {
		if old, ok := keys[path]; ok && old != data {
			t.Errorf("%s was overwritten", path)
		}
		delete(keys, path)
	}
	if len(keys) != 0 {
		t.Errorf("key files gone: %v", slices.Collect(maps.Keys(keys)))
	}
	backups := b.backups(t)
	if len(backups) != len(firstBackups)+1 {
		t.Fatalf("backups %v", backups)
	}
	for _, path := range backups {
		want := 1
		if !slices.Contains(firstBackups, path) {
			want = members
		}
		if m, clubs := backupCounts(t, path); m != want || clubs != 0 {
			t.Errorf("%s: %d members, %d clubs", filepath.Base(path), m, clubs)
		}
	}

	// The club is usable, also after another restart.
	b.restart(t, "pw-b")
	st := b.sync(t)
	if st.Mode != club.StatusMember || !st.IsAdmin || st.LastError != "" || st.DeviceID != id {
		t.Fatalf("after the recovery: %+v", st)
	}
	devs, err := b.svc.Devices(ctx)
	if err != nil || len(devs) != 2 {
		t.Fatalf("devices %+v, %v", devs, err)
	}
	b.member(t, 3, "Kim")
	if st := b.sync(t); st.PendingChanges != 0 || st.LastError != "" {
		t.Fatalf("sync %+v", st)
	}
	a.sync(t)
	if a.count(t, `SELECT COUNT(*) FROM members WHERE first_name = 'Kim'`) != 1 {
		t.Error("the change did not reach the other device")
	}
}

// Going on works with a reset of the roles, and names the devices that lost
// write access, also if the first attempt had reset them already.
func TestResumeRecoveryWithRoleReset(t *testing.T) {
	ctx := context.Background()
	for _, p := range interruptions[1:] {
		t.Run(p.name, func(t *testing.T) {
			a, b := newNode(t), newNode(t)
			made, err := a.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
			if err != nil {
				t.Fatal(err)
			}
			dir, kit := made.Path, made.RecoveryKit
			// a gives itself a role that is not a default one.
			base := a.svc.club.Head()
			next := base.Next(a.svc.dev.ID, hlc.Timestamp{MS: 1 << 41})
			next.Roles["chief"] = maps.Clone(next.Roles[acl.RoleBoard])
			next.Device(a.svc.dev.ID).Role = "chief"
			raw, sig, err := acl.Sign(next, a.svc.dev.Sign)
			if err != nil {
				t.Fatal(err)
			}
			v, err := acl.Verify(a.svc.club.Genesis(), base, raw, sig)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range []struct {
				path string
				data []byte
			}{{layout.SigPath(v.Path()), v.Sig}, {v.Path(), v.Raw}} {
				if err := a.svc.tr.Create(ctx, f.path, f.data); err != nil {
					t.Fatal(err)
				}
			}
			roles := map[string]string{a.svc.dev.ID: acl.RoleCoach}
			reset := func(roles map[string]string) ([]club.WriteLoss, error) {
				var losses []club.WriteLoss
				err := b.svc.Recover(ctx, dir, kit, "Erika", "PC", "pw-b", false, "", &b.preview(t, dir, kit).StateID, club.ResetRoles(roles, &losses))
				return losses, err
			}
			b.interrupt(t, p, true, func() error { _, err := reset(roles); return err })
			b.restart(t, "pw-b")
			b.mustBeRecovering(t, dir)

			pv := b.preview(t, dir, kit)
			if p.written != (len(pv.NonDefaultRoles) == 0) {
				t.Fatalf("roles that differ: %+v", pv.NonDefaultRoles)
			}
			if p.written {
				roles = nil // a has a default role by now
			} else if _, err := reset(nil); !errors.Is(err, club.ErrRolesNeeded) {
				t.Fatalf("without a role for a: %v", err)
			}
			keys := files(t, dir, "keys")
			losses, err := reset(roles)
			if err != nil {
				t.Fatal(err)
			}
			if len(losses) != 1 || losses[0].Device.DeviceID != a.svc.dev.ID || !slices.Contains(losses[0].Scopes, db.ScopeFinance) {
				t.Fatalf("losses %+v", losses)
			}
			now := files(t, dir, "keys")
			for path, data := range keys {
				if now[path] != data {
					t.Errorf("%s was changed", path)
				}
			}
			if st := b.sync(t); st.Mode != club.StatusMember || !st.IsAdmin || st.LastError != "" || st.BadKeys != 0 {
				t.Fatalf("after the recovery: %+v", st)
			}
			if d := b.svc.club.Head().Devices; len(d) != 2 || b.svc.club.Head().Device(a.svc.dev.ID).Role != acl.RoleCoach {
				t.Fatalf("devices %+v", d)
			}
			a.sync(t)
			if st := a.sync(t); st.Role != acl.RoleCoach || st.BadKeys != 0 {
				t.Fatalf("the other device: %+v", st)
			}
		})
	}
}

// Only the same club, its own kit and a folder that can be read go on;
// anything else changes nothing.
func TestResumeRecoveryRefused(t *testing.T) {
	ctx := context.Background()
	a, b, x := newNode(t), newNode(t), newNode(t)
	made, err := a.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	other, err := x.svc.Create(ctx, t.TempDir(), "TSV", "Max", "PC", "pw-x")
	if err != nil {
		t.Fatal(err)
	}
	b.interrupt(t, interruptions[2], true, func() error {
		return b.svc.Recover(ctx, made.Path, made.RecoveryKit, "Erika", "PC", "pw-b", false, "", nil)
	})
	b.restart(t, "pw-b")
	b.member(t, 2, "Max")
	before, otherBefore, changes := files(t, made.Path, ""), files(t, other.Path, ""), b.count(t, `SELECT total_changes()`)
	for _, tc := range []struct {
		name, folder, kit string
		want              error
	}{
		{"folder and kit of another club", other.Path, other.RecoveryKit, club.ErrOtherClub},
		{"folder of another club", other.Path, made.RecoveryKit, club.ErrOtherClub},
		{"kit of another club", made.Path, other.RecoveryKit, club.ErrKitMismatch},
		{"no kit", made.Path, "", identity.ErrBadRecoveryKit},
		{"folder without a club", t.TempDir(), made.RecoveryKit, ErrNoClubInFolder},
		{"folder gone", filepath.Join(made.Path, "gone"), made.RecoveryKit, ErrFolderMissing},
	} {
		if _, err := b.svc.PreviewRecovery(ctx, tc.folder, tc.kit); !errors.Is(err, tc.want) {
			t.Errorf("%s: preview: %v", tc.name, err)
		}
		if err := b.svc.Recover(ctx, tc.folder, tc.kit, "Erika", "PC", "pw-b", true, "", nil); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if !maps.Equal(before, files(t, made.Path, "")) || !maps.Equal(otherBefore, files(t, other.Path, "")) ||
		b.count(t, `SELECT total_changes()`) != changes || len(b.backups(t)) != 0 {
		t.Fatal("a refused attempt changed something")
	}
	b.mustBeRecovering(t, made.Path)
}

// A member whose folder cannot be reached is no interrupted recovery: neither
// the recovery nor a join resets it.
func TestUnreachableMemberIsNotResumed(t *testing.T) {
	ctx := context.Background()
	a, b := newNode(t), newNode(t)
	made, err := a.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.svc.Recover(ctx, made.Path, made.RecoveryKit, "Erika", "PC", "pw-b", false, "", nil); err != nil {
		t.Fatal(err)
	}
	b.sync(t)
	b.member(t, 1, "Erika")
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(made.Path, moved); err != nil {
		t.Fatal(err)
	}
	for _, n := range []*node{a, b} {
		password := "pw-a"
		if n == b {
			password = "pw-b"
		}
		n.restart(t, password)
		changes, before := n.count(t, `SELECT total_changes()`), files(t, moved, "")
		if st := n.status(t); st.Mode != club.StatusMember || !st.StorageError {
			t.Fatalf("status %+v", st)
		}
		if err := n.svc.Recover(ctx, moved, made.RecoveryKit, "Erika", "PC", password, true, "", nil); !errors.Is(err, club.ErrAlreadyInClub) {
			t.Fatalf("recover: %v", err)
		}
		if _, err := n.svc.PreviewRecovery(ctx, moved, made.RecoveryKit); !errors.Is(err, ErrStorageMissing) {
			t.Fatalf("preview: %v", err)
		}
		if n.count(t, `SELECT total_changes()`) != changes || !maps.Equal(before, files(t, moved, "")) || len(n.backups(t)) != 0 {
			t.Fatal("the member was changed")
		}
	}
}
