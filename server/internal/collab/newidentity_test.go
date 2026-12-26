package collab

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// A device without a club starts creating, joining or recovering one with a
// new identity (issue #628): its database may be a copy from before the device
// used the identity in the club, and lacks the streams written since.

// admitted lets admin approve the pending join of n and n type the code.
func admitted(t *testing.T, admin, n *node) {
	t.Helper()
	admin.sync(t)
	if reqs := admin.svc.Requests(); len(reqs) != 1 || reqs[0].Err != nil {
		for _, r := range reqs {
			t.Errorf("request of %s: %v", r.DeviceID, r.Err)
		}
		t.Fatalf("%d requests", len(reqs))
	}
	n.sync(t)
	admin.sync(t)
	js, err := n.svc.JoinState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st := n.confirm(t, admin.approve(t, n.svc.dev.ID, js.Code)); st.Mode != club.StatusMember || st.LastError != "" {
		t.Fatalf("status %+v", st)
	}
}

func (n *node) invite(t *testing.T) string {
	t.Helper()
	inv, err := n.svc.CreateInvite(context.Background(), acl.RoleBoard, "Erika")
	if err != nil {
		t.Fatal(err)
	}
	return inv.Code
}

func (n *node) join(t *testing.T, dir, code string) {
	t.Helper()
	if _, err := n.svc.Join(context.Background(), dir, code, "Erika", "PC", "pw-b", true); err != nil {
		t.Fatal(err)
	}
}

func (n *node) numbered(t *testing.T, number int) int {
	t.Helper()
	var c int
	if err := n.conn.QueryRow(`SELECT COUNT(*) FROM members WHERE number = ?`, number).Scan(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

func (n *node) deviceID(t *testing.T) string {
	t.Helper()
	return n.column(t, `SELECT COALESCE(device_id, '') FROM sync_device`)[0]
}

// abandoned gives n an identity as an abandoned join leaves it, and data.
func (n *node) abandoned(t *testing.T, admin *node, dir string) {
	t.Helper()
	n.join(t, dir, admin.invite(t))
	if err := n.svc.CancelJoin(context.Background()); err != nil {
		t.Fatal(err)
	}
	n.member(t, 1, "Erika")
}

// Whoever opens a copy from before a device used its identity in the club can
// join and recover the club, wherever the copy comes from, and also if the
// club removed the old entry or the folder misses its files.
func TestOldCopyIsANewDevice(t *testing.T) {
	ctx := context.Background()
	sources := []struct {
		name string
		// enter makes b a member and returns the copy.
		enter func(t *testing.T, admin, b *node, dir, kit string) string
	}{
		{"recovery", func(t *testing.T, _, b *node, dir, kit string) string {
			b.member(t, 1, "Erika")
			if err := b.svc.Recover(ctx, dir, kit, "Erika", "PC", "pw-b", true, "", nil); err != nil {
				t.Fatal(err)
			}
			return b.backups(t)[0]
		}},
		{"abandoned join", func(t *testing.T, admin, b *node, dir, _ string) string {
			b.abandoned(t, admin, dir)
			b.join(t, dir, admin.invite(t))
			admitted(t, admin, b)
			return b.backups(t)[0]
		}},
		{"plain backup", func(t *testing.T, admin, b *node, dir, _ string) string {
			b.abandoned(t, admin, dir)
			path := filepath.Join(filepath.Dir(b.path), "backup.db")
			if _, err := b.conn.Exec(`VACUUM INTO ?`, path); err != nil {
				t.Fatal(err)
			}
			b.join(t, dir, admin.invite(t))
			admitted(t, admin, b)
			return path
		}},
		// The invite is withdrawn while the first join makes its copy.
		{"failed join", func(t *testing.T, admin, b *node, dir, _ string) string {
			b.member(t, 1, "Erika")
			inv, err := admin.svc.CreateInvite(ctx, acl.RoleBoard, "Erika")
			if err != nil {
				t.Fatal(err)
			}
			b.svc.Now = func() time.Time {
				if err := admin.svc.WithdrawInvite(ctx, encodeID(inv.ID)); err != nil {
					t.Error(err)
				}
				b.svc.Now = time.Now
				return time.Now()
			}
			if _, err := b.svc.Join(ctx, dir, inv.Code, "Erika", "PC", "pw-b", true); !errors.Is(err, club.ErrInviteUnknown) {
				t.Fatalf("join with a withdrawn invite: %v", err)
			}
			if b.deviceID(t) == "" {
				t.Fatal("the failed join left no identity")
			}
			b.join(t, dir, admin.invite(t))
			admitted(t, admin, b)
			return b.backups(t)[0]
		}},
		// Earlier versions joined with the identity the device had already, so
		// a backup from before holds the one the club knows.
		{"backup of an earlier version", func(t *testing.T, admin, b *node, dir, _ string) string {
			b.member(t, 1, "Erika")
			path := filepath.Join(filepath.Dir(b.path), "backup.db")
			if _, err := b.conn.Exec(`VACUUM INTO ?`, path); err != nil {
				t.Fatal(err)
			}
			b.join(t, dir, admin.invite(t))
			admitted(t, admin, b)
			var id, ref, encRef, signPub, recipient string
			if err := b.conn.QueryRow(`SELECT device_id, sign_key_ref, enc_key_ref, sign_pub, age_recipient FROM sync_device`).
				Scan(&id, &ref, &encRef, &signPub, &recipient); err != nil {
				t.Fatal(err)
			}
			conn, err := db.Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := conn.Exec(`UPDATE sync_device SET device_id = ?, sign_key_ref = ?, enc_key_ref = ?, sign_pub = ?, age_recipient = ?`,
				id, ref, encRef, signPub, recipient); err != nil {
				t.Fatal(err)
			}
			return path
		}},
	}
	uses := []struct {
		name                       string
		recover, removed, noStream bool
	}{
		{name: "join"},
		{name: "join, removed", removed: true},
		{name: "recover", recover: true},
		{name: "recover, removed", recover: true, removed: true},
		{name: "recover, stream missing", recover: true, noStream: true},
	}
	for _, src := range sources {
		for _, use := range uses {
			t.Run(src.name+"/"+use.name, func(t *testing.T) {
				admin, b := newNode(t), newNode(t)
				made, err := admin.newClub(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
				if err != nil {
					t.Fatal(err)
				}
				dir := made.Path
				copied := src.enter(t, admin, b, dir, made.RecoveryKit)
				old := b.svc.dev.ID
				b.sync(t)
				b.member(t, 50, "Kim")
				b.sync(t)
				admin.sync(t)
				if admin.numbered(t, 50) != 1 {
					t.Fatal("the change of the first device did not arrive")
				}
				if use.removed {
					if err := admin.svc.Revoke(ctx, old); err != nil {
						t.Fatal(err)
					}
				}
				first := filepath.Join(dir, filepath.FromSlash(layout.SegmentPath(old, db.ScopeMembersCore, 1)))
				segments := files(t, dir, "segments")
				if segments[first] == "" {
					t.Fatalf("no segment %s", first)
				}
				if use.noStream {
					if err := os.Remove(first); err != nil {
						t.Fatal(err)
					}
				}

				n := open(t, copied, "pw-b")
				if use.recover {
					if err := n.svc.Recover(ctx, dir, made.RecoveryKit, "Erika", "PC", "pw-b", true, "", nil); err != nil {
						t.Fatal(err)
					}
				} else {
					n.join(t, dir, admin.invite(t))
					admitted(t, admin, n)
				}
				if n.svc.dev.ID == old {
					t.Error("the copy took over the device that is in the club")
				}
				n.sync(t)
				if !use.noStream && n.numbered(t, 50) != 1 {
					t.Error("the earlier change is missing on the new device")
				}
				n.member(t, 77, "Max")
				if st := n.sync(t); st.LastError != "" || st.PendingChanges != 0 {
					t.Errorf("status %+v", st)
				}
				admin.sync(t)
				if admin.numbered(t, 77) != 1 {
					t.Errorf("the new change did not arrive: %+v", admin.status(t))
				}
				if !use.removed {
					b.sync(t)
					if b.numbered(t, 77) != 1 {
						t.Errorf("the new change did not reach the first device: %+v", b.status(t))
					}
				}
				// No number of a stream is used twice.
				now := files(t, dir, "segments")
				for path, data := range segments {
					if got, ok := now[path]; ok && got != data {
						t.Errorf("%s was written twice", path)
					}
				}
				devs, err := admin.svc.Devices(ctx)
				if err != nil || len(devs) != 3 {
					t.Errorf("devices %+v, %v", devs, err)
				}
			})
		}
	}
}

// A join that ended after the admin device approved it works with a new
// invite, also while the club still lists the device of the first one.
func TestJoinAgainAfterApproval(t *testing.T) {
	ctx := context.Background()
	for _, failed := range []bool{false, true} {
		name := "cancelled"
		if failed {
			name = "failed"
		}
		t.Run(name, func(t *testing.T) {
			admin, dir, _ := invitation(t)
			b := newNode(t)
			b.join(t, dir, admin.invite(t))
			old := b.svc.dev.ID
			code := admin.approve(t, old, exchange(t, admin, b))
			b.sync(t)
			if failed {
				wrong := []byte(code)
				wrong[0] = '0' + (wrong[0]-'0'+1)%10
				var err error
				for range club.MaxCodeAttempts {
					_, err = b.svc.EnterCheckpointCode(ctx, string(wrong))
				}
				if !errors.Is(err, club.ErrJoinFailed) {
					t.Fatal(err)
				}
			} else if err := b.svc.CancelJoin(ctx); err != nil {
				t.Fatal(err)
			}
			if st := b.status(t); st.Mode != "local" || (st.JoinFailed != "") != failed {
				t.Fatalf("status %+v", st)
			}
			b.join(t, dir, admin.invite(t))
			admitted(t, admin, b)
			if b.svc.dev.ID == old {
				t.Error("the device kept its identity")
			}
			b.member(t, 5, "Kim")
			b.sync(t)
			admin.sync(t)
			if admin.numbered(t, 5) != 1 {
				t.Error("the change did not arrive")
			}
		})
	}
}

// Files of an earlier request stay in the folder if it could not be reached
// when the person cancelled. The next join, or a recovery, removes them, though
// it uses another identity.
func TestEarlierRequestIsRemoved(t *testing.T) {
	ctx := context.Background()
	for _, recovers := range []bool{false, true} {
		admin, b := newNode(t), newNode(t)
		made, err := admin.newClub(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
		if err != nil {
			t.Fatal(err)
		}
		dir := made.Path
		code := admin.invite(t)
		b.join(t, dir, code)
		old := b.svc.dev.ID
		if err := os.Rename(dir, dir+"-away"); err != nil {
			t.Fatal(err)
		}
		b.restart(t, "pw-b")
		if err := b.svc.CancelJoin(ctx); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir+"-away", dir); err != nil {
			t.Fatal(err)
		}
		request := filepath.Join(dir, filepath.FromSlash(layout.RequestPath(old)))
		if _, err := os.Stat(request); err != nil {
			t.Fatal(err)
		}
		if recovers {
			if err := b.svc.Recover(ctx, dir, made.RecoveryKit, "Erika", "PC", "pw-b", true, "", nil); err != nil {
				t.Fatal(err)
			}
		} else {
			b.join(t, dir, code) // nobody saw the first request
			admitted(t, admin, b)
		}
		for _, path := range []string{request, layout.SigPath(request)} {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("recovers %v: %s: %v", recovers, filepath.Base(path), err)
			}
		}
	}
}

// Creating a club from a database that has an identity gives the club a new
// one: the clocks move with it, the local clock and the data stay, and a
// second device reads the first snapshots.
func TestCreateWithNewIdentity(t *testing.T) {
	ctx := context.Background()
	other, dir, _ := invitation(t)
	n := newNode(t)
	n.abandoned(t, other, dir)
	old := n.deviceID(t)
	members, clock := n.tables(t)["members"], n.column(t, `SELECT hlc FROM sync_device`)[0]
	if old == "" || n.count(t, `SELECT COUNT(*) FROM sync_field_clock WHERE device_id = '`+old+`'`) == 0 {
		t.Fatal("no clocks of the first identity")
	}
	clocks := n.count(t, `SELECT COUNT(*) FROM sync_field_clock`)
	keys := keyFiles(t, n)

	made, err := n.newClub(ctx, t.TempDir(), "SV", "Erika", "PC", "pw-b")
	if err != nil {
		t.Fatal(err)
	}
	id := n.svc.dev.ID
	if id == old || n.deviceID(t) != id {
		t.Errorf("identity %s, stored %s, before %s", id, n.deviceID(t), old)
	}
	if n.count(t, `SELECT COUNT(*) FROM sync_field_clock WHERE device_id IS NOT '`+id+`'`) != 0 ||
		n.count(t, `SELECT COUNT(*) FROM sync_field_clock`) < clocks {
		t.Error("the clocks did not move to the new identity")
	}
	if n.tables(t)["members"] != members || n.column(t, `SELECT hlc FROM sync_device`)[0] < clock {
		t.Error("the data changed or the clock went back")
	}
	now := keyFiles(t, n)
	for name, data := range keys {
		if string(now[name]) != string(data) {
			t.Errorf("key file %s changed", name)
		}
	}
	if len(now) != len(keys)+1 {
		t.Errorf("%d key files, before %d", len(now), len(keys))
	}

	n.sync(t)
	c := newNode(t)
	c.join(t, made.Path, n.invite(t))
	admitted(t, n, c)
	if c.numbered(t, 1) != 1 {
		t.Errorf("the second device lacks the member: %+v", c.status(t))
	}
}

// Members and waiting joins keep their identity, whatever is tried on them.
func TestClubKeepsIdentity(t *testing.T) {
	ctx := context.Background()
	admin := newNode(t)
	made, err := admin.newClub(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-b")
	if err != nil {
		t.Fatal(err)
	}
	joining := newNode(t)
	joining.join(t, made.Path, admin.invite(t))
	code := admin.invite(t)
	for name, n := range map[string]*node{"member": admin, "joining": joining} {
		id, keys := n.svc.dev.ID, len(keyFiles(t, n))
		for _, restarted := range []bool{false, true} {
			if restarted {
				n.restart(t, "pw-b")
			}
			if _, err := n.newClub(ctx, t.TempDir(), "SV", "Erika", "PC", "pw-b"); !errors.Is(err, club.ErrAlreadyInClub) {
				t.Errorf("%s: create: %v", name, err)
			}
			if _, err := n.svc.Join(ctx, made.Path, code, "Erika", "PC", "pw-b", true); !errors.Is(err, club.ErrAlreadyInClub) {
				t.Errorf("%s: join: %v", name, err)
			}
			if err := n.svc.Recover(ctx, made.Path, "no kit", "Erika", "PC", "pw-b", true, "", nil); err == nil {
				t.Errorf("%s: recovered without a kit", name)
			}
			n.sync(t)
			if n.deviceID(t) != id || n.svc.dev.ID != id || len(keyFiles(t, n)) != keys {
				t.Errorf("%s: another identity", name)
			}
		}
	}
}

// Nothing changes the identity before the folder, the invite and the kit were
// checked and the new keys are stored.
func TestFailedStartKeepsIdentity(t *testing.T) {
	ctx := context.Background()
	admin, b, x := newNode(t), newNode(t), newNode(t)
	made, err := admin.newClub(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := x.newClub(ctx, t.TempDir(), "SV", "Max", "PC", "pw-x")
	if err != nil {
		t.Fatal(err)
	}
	dir := made.Path
	b.abandoned(t, admin, dir)
	code := admin.invite(t)
	tables, keys := b.tables(t), keyFiles(t, b)
	check := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: no error", name)
		}
		if !maps.Equal(tables, b.tables(t)) || !maps.EqualFunc(keys, keyFiles(t, b), func(a, b []byte) bool { return string(a) == string(b) }) || len(b.backups(t)) != 0 {
			t.Errorf("%s changed something", name)
		}
	}
	join := func(folder, code, password string) error {
		_, err := b.svc.Join(ctx, folder, code, "Erika", "PC", password, true)
		return err
	}
	create := func(folder, password string) error {
		_, err := b.newClub(ctx, folder, "SV", "Erika", "PC", password)
		return err
	}
	kit := func(folder, kit, password string) error {
		return b.svc.Recover(ctx, folder, kit, "Erika", "PC", password, true, "", nil)
	}
	check("join, unknown invite", join(dir, club.FormatInviteCode(make([]byte, 5), make([]byte, 10)), "pw-b"))
	check("join, no club", join(t.TempDir(), code, "pw-b"))
	check("recover, kit of another club", kit(dir, foreign.RecoveryKit, "pw-b"))
	check("recover, no club", kit(t.TempDir(), made.RecoveryKit, "pw-b"))
	check("create, club in the folder", create(dir, "pw-b"))
	check("create, no folder", create(filepath.Join(dir, "gone"), "pw-b"))

	_, err = b.svc.Join(ctx, dir, code, "Erika", "PC", "pw-b", false)
	check("join, local data", err)
	check("recover, local data", b.svc.Recover(ctx, dir, made.RecoveryKit, "Erika", "PC", "pw-b", false, "", nil))

	// Keys cannot be stored without a password.
	check("join, keys not stored", join(dir, code, ""))
	check("recover, keys not stored", kit(dir, made.RecoveryKit, ""))
	check("create, keys not stored", create(t.TempDir(), ""))
}

// A start that fails with the new identity keeps the marks remembered from the
// former club, so that a backup of that club can still be restored.
func TestFailedStartKeepsRestoreMarks(t *testing.T) {
	ctx := context.Background()
	former, n := newNode(t), newNode(t)
	if _, err := former.newClub(ctx, t.TempDir(), "SV", "Erika", "PC", "pw-b"); err != nil {
		t.Fatal(err)
	}
	former.member(t, 1, "Erika")
	former.sync(t)
	path := filepath.Join(t.TempDir(), "backup.db")
	if _, err := former.conn.Exec(`VACUUM INTO ?`, path); err != nil {
		t.Fatal(err)
	}
	// restore replaces the database from with to.
	restore := func(from, to *node) string {
		prev, err := club.ReadPreviousSyncState(ctx, from.conn)
		if err != nil {
			t.Fatal(err)
		}
		reason, err := club.CarryOverSyncState(ctx, to.conn, prev)
		if err != nil {
			t.Fatal(err)
		}
		return reason
	}
	if reason := restore(former, n); reason != "" {
		t.Fatal(reason)
	}

	_, dir, inv := invitation(t)
	requests := filepath.Join(dir, "requests")
	if err := os.RemoveAll(requests); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(requests, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := n.svc.Join(ctx, dir, inv.Code, "Erika", "PC", "pw-b", true); err == nil {
		t.Fatal("join without a place for the request")
	}
	if n.deviceID(t) == "" || n.count(t, `SELECT COUNT(*) FROM sync_restore_marks`) != 1 {
		t.Fatalf("identity %q, %d marks", n.deviceID(t), n.count(t, `SELECT COUNT(*) FROM sync_restore_marks`))
	}
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if reason := restore(n, &node{conn: conn}); reason != "" {
		t.Errorf("the backup of the former club is blocked: %s", reason)
	}
}

// A copy without the key file, as on another computer, or with keys an old
// password protects, is a device without a club like any other.
func TestCopyWithoutUsableKeys(t *testing.T) {
	ctx := context.Background()
	admin, b := newNode(t), newNode(t)
	made, err := admin.newClub(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	b.abandoned(t, admin, made.Path)
	if _, err := b.conn.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(b.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, password := range []string{"pw-b", "another password"} {
		elsewhere := func() *node {
			path := filepath.Join(t.TempDir(), "clubmanager.db")
			if password != "pw-b" { // the keys are there, but do not open
				if path = filepath.Join(t.TempDir(), "clubmanager.db"); os.CopyFS(filepath.Join(filepath.Dir(path), "keys"), os.DirFS(filepath.Join(filepath.Dir(b.path), "keys"))) != nil {
					t.Fatal("copy keys")
				}
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			n := open(t, path, password) // fails the test if the login does
			if st := n.status(t); st.Mode != "local" || st.Locked || st.LastError != "" {
				t.Fatalf("status %+v", st)
			}
			return n
		}
		n := elsewhere()
		if _, err := n.newClub(ctx, t.TempDir(), "SV", "Erika", "PC", password); err != nil {
			t.Errorf("create: %v", err)
		}
		n = elsewhere()
		if _, err := n.svc.Join(ctx, made.Path, admin.invite(t), "Erika", "PC", password, true); err != nil {
			t.Errorf("join: %v", err)
		} else if err := n.svc.CancelJoin(ctx); err != nil {
			t.Error(err)
		}
		n = elsewhere()
		if err := n.svc.Recover(ctx, made.Path, made.RecoveryKit, "Erika", "PC", password, true, "", nil); err != nil {
			t.Errorf("recover: %v", err)
		}
		n.restart(t, password)
		if st := n.sync(t); st.Mode != club.StatusMember || st.Locked || st.LastError != "" {
			t.Errorf("after the recovery: %+v", st)
		}
	}
}
