package collab

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

type node struct {
	svc  *Service
	conn *sql.DB
	path string
}

func newNode(t *testing.T) *node {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "clubmanager.db")
	conn, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	n := &node{conn: conn, path: path}
	n.svc = New(func() *sql.DB { return n.conn }, func() string { return n.path })
	n.svc.WorkFactor = 10
	return n
}

// newClub creates a club and confirms that the recovery kit is kept, so that the
// club is in use.
func (n *node) newClub(ctx context.Context, folder, clubName, person, deviceName, password string) (*CreateResult, error) {
	made, err := n.svc.Create(ctx, folder, clubName, person, deviceName, password)
	if err != nil {
		return nil, err
	}
	return made, n.svc.ConfirmCreate(ctx, made.ClubID)
}

func (n *node) status(t *testing.T) *Status {
	t.Helper()
	st, err := n.svc.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (n *node) sync(t *testing.T) *Status {
	t.Helper()
	st, err := n.svc.Sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// exchange runs the safety code exchange of ADR 0006 through the service:
// admin a pins and challenges on sync, joining b fixes the challenge and
// reveals, a verifies the reveal. It returns the code b shows.
func exchange(t *testing.T, a, b *node) string {
	t.Helper()
	ctx := context.Background()
	st, err := b.svc.JoinState(ctx)
	if err != nil || st.Code != "" || !st.Waiting {
		t.Fatalf("b before the challenge: %+v, %v", st, err)
	}
	a.sync(t)
	b.sync(t)
	a.sync(t)
	st, err = b.svc.JoinState(ctx)
	if err != nil || len(st.Code) != 6 {
		t.Fatalf("b after the challenge: %+v, %v", st, err)
	}
	return st.Code
}

// approve approves the request of deviceID on admin a with the safety code,
// which writes the enrollment checkpoint, and releases its confirmation code
// with the receipt of the one checkpoint file in the folder. It returns the
// code.
func (a *node) approve(t *testing.T, deviceID, safety string) string {
	t.Helper()
	ctx := context.Background()
	if err := a.svc.Approve(ctx, deviceID, safety); err != nil {
		t.Fatal(err)
	}
	return a.release(t, deviceID)
}

// release releases the confirmation code of deviceID's checkpoint on admin a
// with the receipt of the one checkpoint file in the folder.
func (a *node) release(t *testing.T, deviceID string) string {
	t.Helper()
	ctx := context.Background()
	files, err := a.svc.tr.List(ctx, layout.CheckpointDir(deviceID))
	if err != nil || len(files) != 1 {
		t.Fatalf("checkpoint files %v, %v", files, err)
	}
	raw, err := a.svc.tr.Get(ctx, files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	code, err := a.svc.ReleaseCheckpointCode(ctx, deviceID, checkpoint.Receipt(raw))
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// confirm lets the approved device n fix its checkpoint, types the code and
// syncs again. It returns the status after that sync.
func (n *node) confirm(t *testing.T, code string) *Status {
	t.Helper()
	st := n.sync(t)
	if st.Mode != "joining" || st.Checkpoint == nil || st.Checkpoint.State != club.CheckpointFixed || st.Checkpoint.Receipt == "" ||
		st.Permissions[db.ScopeMembersCore] != PermNone {
		t.Fatalf("approved device before the code: %+v (checkpoint %+v)", st, st.Checkpoint)
	}
	cs, err := n.svc.EnterCheckpointCode(context.Background(), code)
	if err != nil || cs.State != club.CheckpointPinned {
		t.Fatalf("code: %+v, %v", cs, err)
	}
	return n.sync(t)
}

func TestCreateInviteJoinApprove(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)

	if st := a.status(t); st.Mode != "local" || st.Permissions[db.ScopeMembersBank] != PermWrite {
		t.Fatalf("local status = %+v", st)
	}

	res, err := a.newClub(ctx, shared, "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.RecoveryKit, "OPEN CLUBMANAGER RECOVERY KIT") {
		t.Fatalf("kit = %q", res.RecoveryKit)
	}
	if want := filepath.Join(shared, "Open ClubManager – TSV Beispielstadt e.V"); res.Path != want {
		t.Fatalf("path = %q, want %q", res.Path, want)
	}
	st := a.status(t)
	if st.Mode != "member" || !st.IsAdmin || st.Role != acl.RoleBoard || st.DeviceName != "Laptop" || st.ClubName != "TSV Beispielstadt e.V." {
		t.Fatalf("creator status = %+v", st)
	}
	if _, err := a.newClub(ctx, shared, "TSV Beispielstadt e.V.", "x", "y", "pw-a"); err == nil {
		t.Fatal("second create on the same device succeeded")
	}

	// The shared folder is offered when joining, with the club inside.
	info, err := CheckFolder(shared)
	if err != nil || len(info.ClubsInside) != 1 || info.ClubsInside[0].Name != "TSV Beispielstadt e.V." || !info.Writable {
		t.Fatalf("CheckFolder = %+v, %v", info, err)
	}

	inv, err := a.svc.CreateInvite(ctx, acl.RoleTreasurer, "Erika Mustermann")
	if err != nil {
		t.Fatal(err)
	}
	js, err := b.svc.Join(ctx, shared, strings.ToLower(inv.Code), "Erika Mustermann", "Laptop", "pw-b", false)
	if err != nil {
		t.Fatal(err)
	}
	if !js.Waiting || js.Code != "" {
		t.Fatalf("join state = %+v", js)
	}
	if st := b.status(t); st.Mode != "joining" || st.Permissions[db.ScopeMembersCore] != PermNone {
		t.Fatalf("joining status = %+v", st)
	}
	safety := exchange(t, a, b)

	if st := a.sync(t); st.PendingRequests != 1 {
		t.Fatalf("pending requests = %d", st.PendingRequests)
	}
	reqs := a.svc.Requests()
	if len(reqs) != 1 || reqs[0].SafetyCode != "" || !reqs[0].Ready || reqs[0].Person != "Erika Mustermann" || reqs[0].DeviceName != "Laptop" || reqs[0].Role != acl.RoleTreasurer {
		t.Fatalf("requests = %+v", reqs)
	}
	wrong := "000000"
	if safety == wrong {
		wrong = "111111"
	}
	if err := a.svc.Approve(ctx, reqs[0].DeviceID, wrong); !errors.Is(err, ErrWrongSafetyCode) {
		t.Fatalf("wrong code: %v", err)
	}
	code := a.approve(t, reqs[0].DeviceID, safety[:3]+" "+safety[3:])

	st = b.confirm(t, code)
	if st.Mode != "member" || st.Role != acl.RoleTreasurer || st.IsAdmin ||
		st.Permissions[db.ScopeMembersBank] != PermWrite || st.Permissions[db.ScopeMembersCore] != PermRead ||
		st.Permissions[db.ScopeAdmin] != PermNone {
		t.Fatalf("member status = %+v", st)
	}
	if b.svc.CanWrite(ctx, db.ScopeMembersCore) || !b.svc.CanWrite(ctx, db.ScopeFinance) {
		t.Fatal("CanWrite does not follow the role")
	}
	if _, err := b.svc.CreateInvite(ctx, acl.RoleCoach, "x"); !errors.Is(err, club.ErrNotAdmin) {
		t.Fatalf("invite by non-admin: %v", err)
	}

	devs, err := a.svc.Devices(ctx)
	if err != nil || len(devs) != 2 {
		t.Fatalf("devices = %+v, %v", devs, err)
	}
	if err := a.svc.Revoke(ctx, st.DeviceID); err != nil {
		t.Fatal(err)
	}
	if err := a.svc.Revoke(ctx, a.status(t).DeviceID); !errors.Is(err, ErrOwnDevice) {
		t.Fatalf("revoke own device: %v", err)
	}
	if st := b.sync(t); st.Mode != "revoked" {
		t.Fatalf("revoked status = %+v", st)
	}
}

func TestTooManyWrongCodesRejects(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	if _, err := a.newClub(ctx, shared, "Club", "A", "PC", "pw"); err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "B")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Join(ctx, shared, inv.Code, "B", "PC", "pw", false); err != nil {
		t.Fatal(err)
	}
	safety := exchange(t, a, b)
	id := a.svc.Requests()[0].DeviceID
	wrong := "123456"
	if wrong == safety {
		wrong = "654321"
	}
	for i := 1; i < MaxApproveAttempts; i++ {
		if err := a.svc.Approve(ctx, id, wrong); !errors.Is(err, ErrWrongSafetyCode) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if err := a.svc.Approve(ctx, id, wrong); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("last attempt: %v", err)
	}
	if st := a.sync(t); st.PendingRequests != 0 {
		t.Fatalf("request still pending after rejection: %+v", st)
	}
	if err := a.svc.Approve(ctx, id, safety); !errors.Is(err, club.ErrNoRequest) {
		t.Fatalf("approve after rejection: %v", err)
	}
}

// A scope whose rebuild after a revocation is pending counts as incomplete
// from the stored state, also after a restart, when no sync report is held
// (§17.4).
func TestIncompleteAreasFromPendingRebuilds(t *testing.T) {
	ctx := context.Background()
	a := newNode(t)
	if _, err := a.newClub(ctx, t.TempDir(), "Club", "A", "PC", "secret"); err != nil {
		t.Fatal(err)
	}
	if st := a.status(t); st.IncompleteAreas != 0 {
		t.Fatalf("incomplete areas before any pending rebuild: %d", st.IncompleteAreas)
	}
	for _, sc := range []db.Scope{db.ScopeMembersCore, db.ScopeFinance} {
		if _, err := a.conn.Exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES (?, 'dev-x', 'members.core', 'no_base')`, sc); err != nil {
			t.Fatal(err)
		}
	}
	restarted := New(func() *sql.DB { return a.conn }, func() string { return a.path })
	restarted.WorkFactor = 10
	if err := restarted.Unlock(ctx, "secret"); err != nil {
		t.Fatal(err)
	}
	st, err := restarted.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.IncompleteAreas != 2 {
		t.Fatalf("incomplete areas after restart = %d, want 2", st.IncompleteAreas)
	}
	// The same scope reported by the last sync is counted once.
	restarted.mu.Lock()
	restarted.incomplete = []db.Scope{db.ScopeFinance, db.ScopeInventory}
	restarted.mu.Unlock()
	if st, err := restarted.Status(ctx); err != nil || st.IncompleteAreas != 3 {
		t.Fatalf("incomplete areas with a report = %+v, %v, want 3", st, err)
	}
}

// A scope with a floor of the pinned enrollment checkpoint not reached
// counts as incomplete from the stored state, also after a restart; a
// reached floor does not, and a scope also pending a rebuild counts once
// (ADR 0005, section 6).
func TestIncompleteAreasFromUnreachedFloors(t *testing.T) {
	ctx := context.Background()
	a := newNode(t)
	if _, err := a.newClub(ctx, t.TempDir(), "Club", "A", "PC", "secret"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		scope   db.Scope
		reached any
	}{{db.ScopeMembersCore, nil}, {db.ScopeFinance, nil}, {db.ScopeInventory, "2025-03-01T08:15:00.000Z"}} {
		if _, err := a.conn.Exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, reached_at) VALUES (?, 'dev-x', 2, 'sha256:floor', ?)`,
			f.scope, f.reached); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.conn.Exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES (?, 'dev-x', 'members.core', 'no_base')`, db.ScopeMembersCore); err != nil {
		t.Fatal(err)
	}
	restarted := New(func() *sql.DB { return a.conn }, func() string { return a.path })
	restarted.WorkFactor = 10
	if err := restarted.Unlock(ctx, "secret"); err != nil {
		t.Fatal(err)
	}
	st, err := restarted.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.IncompleteAreas != 2 {
		t.Fatalf("incomplete areas after restart = %d, want 2", st.IncompleteAreas)
	}
}

// A scope that lacks changes this device sent before its database was
// restored counts as incomplete from the stored state, also after a restart
// (§8.4).
func TestIncompleteAreasFromMissingOwnChanges(t *testing.T) {
	ctx := context.Background()
	a := newNode(t)
	if _, err := a.newClub(ctx, t.TempDir(), "Club", "A", "PC", "secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.conn.Exec(`INSERT INTO sync_streams (device_id, scope, seq, hash) SELECT device_id, 'finance', 1, 'sha256:x' FROM sync_device`); err != nil {
		t.Fatal(err)
	}
	restarted := New(func() *sql.DB { return a.conn }, func() string { return a.path })
	restarted.WorkFactor = 10
	if err := restarted.Unlock(ctx, "secret"); err != nil {
		t.Fatal(err)
	}
	if st, err := restarted.Status(ctx); err != nil || st.IncompleteAreas != 1 {
		t.Fatalf("status %+v, %v, want 1 incomplete area", st, err)
	}
}

// A scope whose base is due to be checked counts as incomplete from the stored state,
// also after a restart, and only once if something else is missing too (§8.3).
func TestIncompleteAreasFromDueBases(t *testing.T) {
	ctx := context.Background()
	a := newNode(t)
	if _, err := a.newClub(ctx, t.TempDir(), "Club", "A", "PC", "secret"); err != nil {
		t.Fatal(err)
	}
	for _, sc := range []db.Scope{db.ScopeMembersCore, db.ScopeFinance} {
		if res, err := a.conn.Exec(`UPDATE sync_scopes SET base_due = 1 WHERE scope = ?`, sc); err != nil {
			t.Fatal(err)
		} else if n, err := res.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("%s has no base: %d, %v", sc, n, err)
		}
	}
	if _, err := a.conn.Exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES (?, 'dev-x', 'members.core', 'no_base')`, db.ScopeMembersCore); err != nil {
		t.Fatal(err)
	}
	restarted := New(func() *sql.DB { return a.conn }, func() string { return a.path })
	restarted.WorkFactor = 10
	if err := restarted.Unlock(ctx, "secret"); err != nil {
		t.Fatal(err)
	}
	restarted.mu.Lock()
	restarted.incomplete = []db.Scope{db.ScopeFinance}
	restarted.mu.Unlock()
	for _, want := range []int{2, 1} {
		if st, err := restarted.Status(ctx); err != nil || st.IncompleteAreas != want {
			t.Fatalf("status %+v, %v, want %d incomplete areas", st, err, want)
		}
		restarted.mu.Lock()
		restarted.incomplete = nil
		restarted.mu.Unlock()
		if _, err := a.conn.Exec(`UPDATE sync_scopes SET base_due = 0 WHERE scope = ?`, db.ScopeFinance); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnlockAfterRestart(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a := newNode(t)
	if _, err := a.newClub(ctx, shared, "Club", "A", "PC", "secret"); err != nil {
		t.Fatal(err)
	}

	// A new service on the same database, as after an app restart.
	restarted := New(func() *sql.DB { return a.conn }, func() string { return a.path })
	restarted.WorkFactor = 10
	st, err := restarted.Status(ctx)
	if err != nil || !st.Locked || st.Mode != "member" {
		t.Fatalf("status before unlock = %+v, %v", st, err)
	}
	if err := restarted.Unlock(ctx, "wrong"); err != nil {
		t.Fatal(err)
	}
	if st, _ := restarted.Status(ctx); !st.Locked {
		t.Fatal("unlocked with a wrong password")
	}
	if _, err := restarted.CreateInvite(ctx, acl.RoleCoach, "x"); !errors.Is(err, ErrLocked) {
		t.Fatalf("invite while locked: %v", err)
	}
	if err := restarted.Unlock(ctx, "secret"); err != nil {
		t.Fatal(err)
	}
	st, err = restarted.Status(ctx)
	if err != nil || st.Locked || !st.IsAdmin || st.StoragePath == "" {
		t.Fatalf("status after unlock = %+v, %v", st, err)
	}
	if _, err := restarted.CreateInvite(ctx, acl.RoleCoach, "x"); err != nil {
		t.Fatal(err)
	}
}

func TestInviteWithdraw(t *testing.T) {
	ctx := context.Background()
	a, b := newNode(t), newNode(t)
	shared := t.TempDir()
	if _, err := a.newClub(ctx, shared, "Club", "A", "PC", "pw"); err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "B")
	if err != nil {
		t.Fatal(err)
	}
	invs, _ := a.svc.Invites(ctx)
	if len(invs) != 1 {
		t.Fatalf("invites = %d", len(invs))
	}
	if err := a.svc.WithdrawInvite(ctx, encodeID(invs[0].ID)); err != nil {
		t.Fatal(err)
	}
	if err := a.svc.WithdrawInvite(ctx, encodeID(invs[0].ID)); !errors.Is(err, club.ErrNoInvite) {
		t.Fatalf("second withdraw: %v", err)
	}
	// The withdrawn code is refused at once; the device stays without a club.
	if _, err := b.svc.Join(ctx, shared, inv.Code, "B", "PC", "pw", false); !errors.Is(err, club.ErrInviteUnknown) {
		t.Fatalf("join with withdrawn invite: %v", err)
	}
	if st := b.status(t); st.Mode != "local" {
		t.Fatalf("status after refused join = %+v", st)
	}
	if st := a.sync(t); st.PendingRequests != 0 || len(a.svc.Requests()) != 0 {
		t.Fatalf("refused join left a request: %+v", st)
	}
}

func TestJoinWithLocalData(t *testing.T) {
	ctx := context.Background()
	a, b := newNode(t), newNode(t)
	shared := t.TempDir()
	if _, err := a.newClub(ctx, shared, "Club", "A", "PC", "pw"); err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "B")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.conn.Exec(`INSERT INTO groups (id, name, created_at, updated_at) VALUES ('g1', 'Jugend', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if has, err := b.svc.HasLocalData(ctx); err != nil || !has {
		t.Fatalf("HasLocalData = %v, %v", has, err)
	}
	if _, err := b.svc.Join(ctx, shared, inv.Code, "B", "PC", "pw", false); !errors.Is(err, club.ErrLocalData) {
		t.Fatalf("join with local data: %v", err)
	}
	if _, err := b.svc.Join(ctx, shared, inv.Code, "B", "PC", "pw", true); err != nil {
		t.Fatal(err)
	}
	backups, _ := filepath.Glob(filepath.Join(filepath.Dir(b.path), "clubmanager-vor-beitritt-*.db"))
	if len(backups) != 1 {
		t.Fatalf("backups = %v", backups)
	}
	if has, _ := b.svc.HasLocalData(ctx); has {
		t.Fatal("local data not cleared")
	}
}

// The copy made before a join is not encrypted. If the database path is a link,
// it goes next to the database, which may be on an encrypted drive (#595).
func TestJoinThroughLinkKeepsCopyAtTarget(t *testing.T) {
	ctx := context.Background()
	n := newNode(t)
	if _, err := n.conn.Exec(`INSERT INTO groups (id, name, created_at, updated_at) VALUES ('g1', 'Jugend', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	target := n.path
	n.path = filepath.Join(t.TempDir(), "link.db")
	if err := os.Symlink(target, n.path); err != nil {
		t.Fatal(err)
	}
	if has, err := n.svc.HasLocalData(ctx); err != nil || !has { // uses the database
		t.Fatalf("HasLocalData = %v, %v", has, err)
	}
	copyPath, _, err := n.svc.backupLocalData(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	atTarget, err := filepath.Glob(filepath.Join(filepath.Dir(target), "clubmanager-vor-beitritt-*.db"))
	if err != nil || len(atTarget) != 1 || !db.SameFile(atTarget[0], copyPath) {
		t.Errorf("copies next to the database: %v, %v; want %s", atTarget, err, copyPath)
	}
}

func TestCheckFolderKinds(t *testing.T) {
	dir := t.TempDir()
	nc := filepath.Join(dir, "Nextcloud", "Verein")
	if err := os.MkdirAll(nc, 0o700); err != nil {
		t.Fatal(err)
	}
	info, err := CheckFolder(nc)
	if err != nil || info.Kind != KindSync || info.Provider != "Nextcloud" || !info.Writable || info.Club != nil {
		t.Fatalf("nextcloud = %+v, %v", info, err)
	}
	info, err = CheckFolder(dir)
	if err != nil || info.Kind != KindLocal {
		t.Fatalf("local = %+v, %v", info, err)
	}
	if _, err := CheckFolder(filepath.Join(dir, "missing")); !errors.Is(err, ErrFolderMissing) {
		t.Fatalf("missing: %v", err)
	}
	if got := ClubFolderName(` TSV "Nord"/Süd. `); got != "Open ClubManager – TSV -Nord--Süd" {
		t.Fatalf("ClubFolderName = %q", got)
	}
}

func encodeID(b []byte) string { return wire.EncodeB64(b) }

// Sync exchanges data between the devices of a club: local data of the
// creator arrives through the initial snapshot, later changes in both
// directions through segments (spec §13, §15.4).
func TestSyncExchangesData(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	sa := store.New(a.conn)
	pre, err := sa.CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Erika", LastName: "Mustermann"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.newClub(ctx, shared, "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleBoard, "Max")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Join(ctx, shared, inv.Code, "Max", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	safety := exchange(t, a, b)
	st := b.confirm(t, a.approve(t, a.svc.Requests()[0].DeviceID, safety))
	if st.Mode != "member" || st.IncompleteAreas != 0 || st.LastError != "" {
		t.Fatalf("b status %+v", st)
	}
	sb := store.New(b.conn)
	if m, err := sb.GetMember(ctx, pre.ID); err != nil || m.LastName != "Mustermann" {
		t.Fatalf("pre-club member on b: %+v, %v", m, err)
	}
	created, err := sb.CreateMember(ctx, store.MemberInput{Number: 2, FirstName: "Max", LastName: "Muster"})
	if err != nil {
		t.Fatal(err)
	}
	if st := b.sync(t); st.PendingChanges != 0 {
		t.Fatalf("outbox not flushed: %+v", st)
	}
	st = a.sync(t)
	if m, err := sa.GetMember(ctx, created.ID); err != nil || m.FirstName != "Max" {
		t.Fatalf("b's member on a: %+v, %v", m, err)
	}
	if st.WaitingStreams != 0 || st.QuarantinedStreams != 0 || st.WaitingChanges != 0 {
		t.Fatalf("a status %+v", st)
	}
}

// TestJoinOutcomes covers issue #194: a joining device must never get stuck.
func TestJoinOutcomes(t *testing.T) {
	ctx := context.Background()
	a, b := newNode(t), newNode(t)
	shared := t.TempDir()
	if _, err := a.newClub(ctx, shared, "Club", "A", "PC", "pw-a"); err != nil {
		t.Fatal(err)
	}
	invite := func() string {
		inv, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "B")
		if err != nil {
			t.Fatal(err)
		}
		return inv.Code
	}

	// Unknown code: refused at once, nothing to clean up.
	unknown := club.FormatInviteCode([]byte("12345"), []byte("0123456789"))
	if _, err := b.svc.Join(ctx, shared, unknown, "B", "PC", "pw-b", false); !errors.Is(err, club.ErrInviteUnknown) {
		t.Fatalf("unknown code: %v", err)
	}
	if st := b.status(t); st.Mode != "local" {
		t.Fatalf("after unknown code: %+v", st)
	}
	// A 24-character code of an older admin app: refused with the update
	// message before anything is written.
	if _, err := b.svc.Join(ctx, shared, "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF", "B", "PC", "pw-b", false); !errors.Is(err, club.ErrOutdatedInviteCode) {
		t.Fatalf("v1 code: %v", err)
	}
	if st := b.status(t); st.Mode != "local" {
		t.Fatalf("after v1 code: %+v", st)
	}

	// Rejected: the device learns it with its next sync and is free again.
	if _, err := b.svc.Join(ctx, shared, invite(), "B", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	a.sync(t)
	reqs := a.svc.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	if err := a.svc.Reject(ctx, reqs[0].DeviceID); err != nil {
		t.Fatal(err)
	}
	if st := b.sync(t); st.Mode != "local" || !st.JoinRejected || st.ClubName != "" {
		t.Fatalf("after rejection: %+v", st)
	}

	// Cancel: possible while waiting, then a new attempt works.
	if _, err := b.svc.Join(ctx, shared, invite(), "B", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	if st := b.status(t); st.Mode != "joining" || st.JoinRejected {
		t.Fatalf("joining again: %+v", st)
	}
	if err := b.svc.CancelJoin(ctx); err != nil {
		t.Fatal(err)
	}
	if st := b.status(t); st.Mode != "local" {
		t.Fatalf("after cancel: %+v", st)
	}
	if st := a.sync(t); st.PendingRequests != 0 {
		t.Fatalf("cancelled request still pending: %+v", st)
	}
	if err := b.svc.CancelJoin(ctx); !errors.Is(err, club.ErrNotJoining) {
		t.Fatalf("cancel without request: %v", err)
	}
	if _, err := b.svc.Join(ctx, shared, invite(), "B", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	safety := exchange(t, a, b)
	if st := b.confirm(t, a.approve(t, a.svc.Requests()[0].DeviceID, safety)); st.Mode != "member" || st.Role != acl.RoleCoach {
		t.Fatalf("after approval: %+v", st)
	}

	// A foreign challenge in the folder ends the join; the device is free
	// again and says why.
	c := newNode(t)
	if _, err := c.svc.Join(ctx, shared, invite(), "C", "PC", "pw-c", false); err != nil {
		t.Fatal(err)
	}
	cid := c.status(t).DeviceID
	dir := filepath.Join(shared, ClubFolderName("Club"))
	if err := os.WriteFile(filepath.Join(dir, "requests", cid+".challenge.json"), []byte(`{"type":"ocm.join.challenge"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := c.sync(t); st.Mode != "local" || st.JoinFailed != JoinFailedForeignChallenge || !st.JoinFailedWarning || st.JoinRejected {
		t.Fatalf("after a foreign challenge: %+v", st)
	}
}

// An approval whose checkpoint file cannot be written is reported with an
// error, but the device is admitted: the request is no longer offered, and
// the next sync writes the checkpoint.
func TestApproveFinishedByNextSync(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	if _, err := a.newClub(ctx, shared, "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "B")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Join(ctx, shared, inv.Code, "B", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	safety := exchange(t, a, b)
	id := a.svc.Requests()[0].DeviceID

	// A file where the folder checkpoints/ has to go.
	blocker := filepath.Join(shared, ClubFolderName("TSV"), "checkpoints")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ap, err := a.svc.approve(ctx, id, safety); err == nil || ap == nil {
		t.Fatalf("approve: %+v, %v", ap, err)
	}
	if reqs := a.svc.Requests(); len(reqs) != 0 {
		t.Fatalf("handled request still offered: %+v", reqs)
	}
	if _, err := a.svc.ReleaseCheckpointCode(ctx, id, "1234"); !errors.Is(err, club.ErrCheckpointPending) {
		t.Fatalf("release: %v", err)
	}
	if st := a.sync(t); st.LastError == "" {
		t.Fatal("open approval not shown")
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if st := a.sync(t); st.LastError != "" {
		t.Fatalf("sync: %s", st.LastError)
	}
	code := a.release(t, id)
	if again, err := a.svc.ShowCheckpointCode(ctx, id); err != nil || again != code {
		t.Fatalf("shown again: %q, %v", again, err)
	}
	if st := b.confirm(t, code); st.Mode != "member" || st.IncompleteAreas != 0 {
		t.Fatalf("after the code: %+v", st)
	}
}

func TestJoinFailsAtTheCheckpoint(t *testing.T) {
	// Three wrong confirmation codes: the device leaves the club, and the
	// status names the reason with a security warning until the next join.
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	if _, err := a.newClub(ctx, shared, "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "B")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Join(ctx, shared, inv.Code, "B", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	safety := exchange(t, a, b)
	code := a.approve(t, a.svc.Requests()[0].DeviceID, safety)
	if _, err := b.svc.EnterCheckpointCode(ctx, code); !errors.Is(err, club.ErrNoCheckpointFixed) {
		t.Fatalf("code before the file is fixed: %v", err)
	}
	if st := b.sync(t); st.Checkpoint == nil || st.Checkpoint.State != club.CheckpointFixed {
		t.Fatalf("not fixed: %+v", st)
	}
	wrong := []byte(code)
	wrong[0] = '0' + (wrong[0]-'0'+1)%10
	for i := 1; i < club.MaxCodeAttempts; i++ {
		if cs, err := b.svc.EnterCheckpointCode(ctx, string(wrong)); err != nil || !cs.WrongCode {
			t.Fatalf("wrong code %d: %+v, %v", i, cs, err)
		}
	}
	if _, err := b.svc.EnterCheckpointCode(ctx, string(wrong)); !errors.Is(err, club.ErrJoinFailed) {
		t.Fatalf("third wrong code: %v", err)
	}
	st := b.status(t)
	if st.Mode != "local" || st.JoinFailed != club.JoinFailedWrongCode || !st.JoinFailedWarning || st.ClubName != "" || st.Checkpoint != nil {
		t.Fatalf("after the failed join: %+v", st)
	}
	if st := b.sync(t); st.JoinFailed != club.JoinFailedWrongCode {
		t.Fatalf("reason lost after sync: %+v", st)
	}
	// A new join clears it.
	inv, err = a.svc.CreateInvite(ctx, acl.RoleCoach, "B")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Join(ctx, shared, inv.Code, "B", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	if st := b.status(t); st.JoinFailed != "" || st.Mode != "joining" {
		t.Fatalf("joining again: %+v", st)
	}
}
