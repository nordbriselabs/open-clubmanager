package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/fees"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover the periodic snapshots of admin devices
// (§15.1 "Periodic snapshots", ADR 0004 sections 6 and 7).

// snapshotsBy returns the snapshot files of scope s in the folder that
// device wrote, oldest first.
func (n *node) snapshotsBy(s db.Scope, device string) []string {
	n.t.Helper()
	files, err := n.eng.snapshotFiles(ctx, s)
	if err != nil {
		n.t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if f.en.DeviceID == device {
			out = append(out, f.path)
		}
	}
	return out
}

// periodicOf returns the periodic snapshots of scope s that device wrote:
// every snapshot of it except the initial one of the club.
func (n *node) periodicOf(s db.Scope, device string) []string {
	n.t.Helper()
	initial := n.initialSnapshot(s)
	var out []string
	for _, p := range n.snapshotsBy(s, device) {
		if p != initial {
			out = append(out, p)
		}
	}
	return out
}

// periodic runs only the periodic snapshot step of a sync on n with chain.
func (n *node) periodic(chain []*acl.Version) (*Report, error) {
	n.t.Helper()
	n.eng.keys = map[keyRef][]byte{}
	rep := &Report{}
	err := n.eng.periodicSnapshots(ctx, chain, rep)
	return rep, err
}

// validSnapshot reads the snapshot at path and returns it as n verifies it.
func (n *node) validSnapshot(path string) *base {
	n.t.Helper()
	raw, err := n.tr.Get(ctx, path)
	if err != nil {
		n.t.Fatal(err)
	}
	en, ok := layout.Parse(path)
	if !ok {
		n.t.Fatalf("unparsable snapshot path %s", path)
	}
	n.eng.keys = map[keyRef][]byte{}
	b, err := n.eng.verifySnapshot(ctx, n.club.Chain(), en, raw)
	if err != nil || b == nil {
		n.t.Fatalf("snapshot %s not valid: %v", path, err)
	}
	b.path = path
	return b
}

// An admin device writes a snapshot of a scope once more than
// SnapshotSegments segments were accepted since the newest valid snapshot,
// with the header of §15.1 (frontiers with hash, the latest ACL version,
// the current epoch), and only of the scopes that reached the threshold. A
// device without rw on admin never writes one.
func TestPeriodicSnapshotAfterSegments(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleSecretary)
	syncAll(a, b)
	a.eng.SnapshotSegments = 2
	b.eng.SnapshotAge = time.Nanosecond

	for i := range 2 {
		b.member(i+1, "Member", "B")
		b.sync()
	}
	if rep := a.sync(); len(rep.Snapshots) != 0 {
		t.Fatalf("snapshot after 2 segments: %v", rep.Snapshots)
	}
	b.member(3, "Member", "B")
	b.sync()
	rep := a.sync()
	if !slices.Equal(rep.Snapshots, []db.Scope{db.ScopeMembersCore}) {
		t.Fatalf("snapshots %v, want members.core", rep.Snapshots)
	}
	got := a.periodicOf(db.ScopeMembersCore, a.dev.ID)
	if len(got) != 1 {
		t.Fatalf("periodic snapshots of a: %v", got)
	}
	s := a.validSnapshot(got[0])
	head := a.club.Head()
	if s.hdr.ACLVersion != head.ACL.Version || s.hdr.Epoch != head.Epochs[db.ScopeMembersCore] {
		t.Errorf("header acl_version %d epoch %d, want %d and %d", s.hdr.ACLVersion, s.hdr.Epoch, head.ACL.Version, head.Epochs[db.ScopeMembersCore])
	}
	raw, err := mem.Get(ctx, layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 3))
	if err != nil {
		t.Fatal(err)
	}
	if fr, ok := s.hdr.Streams[b.dev.ID]; !ok || fr.Seq != 3 || fr.Hash == nil || *fr.Hash != wire.Hash(raw) {
		t.Errorf("frontier of b %+v, want segment 3", s.hdr.Streams)
	}
	if len(s.state.Rows) != 3 {
		t.Errorf("snapshot holds %d rows, want the 3 members", len(s.state.Rows))
	}
	// The periodic snapshot does not change the base a started from.
	if base := a.coreBase(); base != a.initialSnapshot(db.ScopeMembersCore) {
		t.Errorf("base of a moved to %s", base)
	}
	// Counted from the new snapshot, nothing is due.
	if rep := a.sync(); len(rep.Snapshots) != 0 {
		t.Errorf("second snapshot %v", rep.Snapshots)
	}
	for _, sc := range db.Scopes {
		if got := a.snapshotsBy(sc, b.dev.ID); len(got) != 0 {
			t.Errorf("non-admin b wrote snapshots of %s: %v", sc, got)
		}
		if sc != db.ScopeMembersCore {
			if got := a.periodicOf(sc, a.dev.ID); len(got) != 0 {
				t.Errorf("snapshot of %s without segments: %v", sc, got)
			}
		}
	}
}

// After SnapshotAge since the newest valid snapshot (by its HLC), one
// accepted segment is enough; without a segment since, age alone is not.
func TestPeriodicSnapshotAfterAge(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleSecretary)
	syncAll(a, b)
	b.member(1, "Member", "B")
	b.sync()

	start := time.Now()
	a.eng.Now = func() time.Time { return start.Add(29 * 24 * time.Hour) }
	if rep := a.sync(); len(rep.Snapshots) != 0 {
		t.Fatalf("snapshot after 29 days: %v", rep.Snapshots)
	}
	a.eng.Now = func() time.Time { return start.Add(DefaultSnapshotAge + time.Hour) }
	rep := a.sync()
	if !slices.Equal(rep.Snapshots, []db.Scope{db.ScopeMembersCore}) {
		t.Fatalf("snapshots %v, want members.core", rep.Snapshots)
	}
	// Another month later, without a segment since: nothing.
	a.eng.Now = func() time.Time { return start.Add(2 * (DefaultSnapshotAge + time.Hour)) }
	if rep := a.sync(); len(rep.Snapshots) != 0 {
		t.Errorf("snapshot without new segments: %v", rep.Snapshots)
	}
}

// A new device whose checkpoint pins a periodic snapshot starts from it, by
// the existing path of §15.1 (which also replays the retained segments from
// the initial snapshot and compares the result with it).
func TestJoinFromPeriodicSnapshot(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	a.eng.SnapshotSegments = 2
	rep := a.sync()
	if !slices.Equal(rep.Snapshots, []db.Scope{db.ScopeMembersCore}) {
		t.Fatalf("snapshots %v, want members.core", rep.Snapshots)
	}
	got := a.periodicOf(db.ScopeMembersCore, a.dev.ID)
	if len(got) != 1 {
		t.Fatalf("periodic snapshots: %v", got)
	}
	s := a.validSnapshot(got[0])
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, s, nil))
	jr := j.sync()
	wantStarted(t, j, jr, s.path)
	if len(jr.Starts) != 0 {
		t.Errorf("starts %+v", jr.Starts)
	}
	converged(t, []db.Scope{db.ScopeMembersCore}, a, j)
}

// Two admin devices that write a snapshot of the same scope at the same
// time both succeed; both files are valid, every device keeps syncing
// without errors, and neither writes another one right after (ADR 0004
// section 7, "Concurrent admins").
func TestConcurrentPeriodicSnapshots(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	a.member(1, "Member", "A")
	b.member(2, "Member", "B")
	syncAll(a, b)

	a.eng.SnapshotAge, b.eng.SnapshotAge = time.Nanosecond, time.Nanosecond
	// a writes its snapshot but has not uploaded it when b writes its own.
	rep, err := a.periodic(a.club.Chain())
	if err != nil || !slices.Contains(rep.Snapshots, db.ScopeMembersCore) {
		t.Fatalf("a: %v, %v", rep, err)
	}
	if rep := b.sync(); !slices.Contains(rep.Snapshots, db.ScopeMembersCore) {
		t.Fatalf("b: snapshots %v", rep.Snapshots)
	}
	a.sync() // uploads a's snapshot
	sa, sb := a.periodicOf(db.ScopeMembersCore, a.dev.ID), a.periodicOf(db.ScopeMembersCore, b.dev.ID)
	if len(sa) != 1 || len(sb) != 1 {
		t.Fatalf("snapshots of a %v, of b %v", sa, sb)
	}
	a.validSnapshot(sa[0])
	a.validSnapshot(sb[0])
	for _, n := range []*node{a, b} {
		if rep := n.sync(); len(rep.Snapshots) != 0 {
			t.Errorf("%s wrote another snapshot: %v", n.name, rep.Snapshots)
		}
	}
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	converged(t, []db.Scope{db.ScopeMembersCore}, a, b, c)
}

// The author rule of ADR 0004 section 6 on the writing side: an admin
// device with only read on a scope writes no snapshot of it, even when none
// is valid. On the reading side a snapshot of a device without rw on admin
// is ignored: an admin counts from the newest valid snapshot, not from it.
func TestPeriodicSnapshotAuthorRule(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleTreasurer)
	syncAll(a, b)

	// With only r on finance in the latest version, the initial finance
	// snapshot is invalid, so finance would be due; a still writes none.
	chain := a.club.Chain()
	head := chain[len(chain)-1]
	ro := append(slices.Clone(chain[:len(chain)-1]), withPerm(head, a.dev.ID, db.ScopeFinance, acl.Read))
	// The edited version keeps the hash of the real one, so what was seen
	// under the real one is forgotten before and after.
	a.eng.seen = nil
	a.eng.keys = map[keyRef][]byte{}
	if due, err := a.eng.snapshotDue(ctx, ro, db.ScopeFinance); err != nil || !due {
		t.Fatalf("finance due %v, %v; want due without a valid snapshot", due, err)
	}
	rep, err := a.periodic(ro)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Snapshots) != 0 || a.count(`SELECT COUNT(*) FROM sync_uploads`) != 0 {
		t.Errorf("admin with only r wrote snapshots %v", rep.Snapshots)
	}
	a.eng.seen = nil

	// b (treasurer, no rw on admin) writes finance segments and a snapshot
	// of its own; nobody uses it, and a counts from the initial snapshot.
	b.eng.SnapshotAge = time.Nanosecond
	if _, err := b.store.CreateFeeModel(ctx, fees.Model{Name: "Jahresbeitrag", AmountCents: 1200, Interval: fees.Yearly}); err != nil {
		t.Fatal(err)
	}
	b.sync()
	if _, seq := a.stream(b.dev.ID, db.ScopeFinance); seq != 0 {
		t.Fatalf("a already has b's finance segment %d", seq)
	}
	if got := a.snapshotsBy(db.ScopeFinance, b.dev.ID); len(got) != 0 {
		t.Fatalf("non-admin wrote %v", got)
	}
	path, raw := b.sealSnapshot(db.ScopeFinance, hlcAt(time.Now().Add(time.Minute), 0), nil, b.frontiers(db.ScopeFinance))
	en, _ := layout.Parse(path)
	a.eng.keys = map[keyRef][]byte{}
	if s, err := a.eng.verifySnapshot(ctx, a.club.Chain(), en, raw); err != nil || s != nil {
		t.Fatalf("snapshot of a non-admin used: %v, %v", s, err)
	}
	a.sync()
	a.eng.SnapshotAge = time.Nanosecond
	if rep := a.sync(); !slices.Equal(rep.Snapshots, []db.Scope{db.ScopeFinance}) {
		t.Errorf("snapshots %v, want finance counted from the initial snapshot", rep.Snapshots)
	}
	// The initial snapshots of the founding device stay valid.
	for _, s := range db.Scopes {
		a.validSnapshot(a.initialSnapshot(s))
	}
}

// After the author of the newest valid snapshot of a scope is revoked, an
// admin device writes a replacement in its next sync run (ADR 0004 section
// 7, "Replacement after an ACL change").
func TestPeriodicSnapshotReplacesRevokedAuthor(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	b.member(1, "Member", "B")
	b.sync()
	b.eng.SnapshotAge = time.Nanosecond
	if rep := b.sync(); !slices.Equal(rep.Snapshots, []db.Scope{db.ScopeMembersCore}) {
		t.Fatalf("b: snapshots %v", rep.Snapshots)
	}
	if rep := a.sync(); len(rep.Snapshots) != 0 {
		t.Fatalf("a: snapshots %v while b's is newest", rep.Snapshots)
	}
	if _, err := a.club.Revoke(ctx, b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	rep := a.sync()
	if !slices.Equal(rep.Snapshots, []db.Scope{db.ScopeMembersCore}) {
		t.Fatalf("a after revocation: snapshots %v", rep.Snapshots)
	}
	got := a.periodicOf(db.ScopeMembersCore, a.dev.ID)
	if len(got) != 1 {
		t.Fatalf("replacement %v", got)
	}
	if s := a.validSnapshot(got[0]); s.hdr.ACLVersion != a.club.Head().ACL.Version {
		t.Errorf("replacement names ACL version %d, want %d", s.hdr.ACLVersion, a.club.Head().ACL.Version)
	}
	if rep := a.sync(); len(rep.Snapshots) != 0 {
		t.Errorf("second replacement %v", rep.Snapshots)
	}
}

// A revoked device that still reaches the folder and holds its signing key
// can drop snapshots it signs under an ACL version in which it was still an
// admin, with an HLC in the far future or slightly ahead. They never make a
// scope due again and again: a file more than hlc.MaxDrift ahead is not
// counted, and once a valid snapshot names a version at or after the
// revocation, a newer file of the revoked author is no trigger. At most one
// replacement is written, and none on the following syncs.
func TestPeriodicSnapshotIgnoresForgedRevokedSnapshots(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	if _, err := a.club.Revoke(ctx, b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	a.sync()
	before := len(a.periodicOf(db.ScopeMembersCore, a.dev.ID))

	// b has not synced since and still holds the version in which it was an
	// admin with rw on members.core.
	far := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	b.sealSnapshot(db.ScopeMembersCore, hlcAt(far, 0), nil, b.frontiers(db.ScopeMembersCore))
	b.sealSnapshot(db.ScopeMembersCore, hlcAt(time.Now().Add(30*time.Minute), 0), nil, b.frontiers(db.ScopeMembersCore))
	if got := a.snapshotsBy(db.ScopeMembersCore, b.dev.ID); len(got) != 2 {
		t.Fatalf("forged snapshots in the folder: %v", got)
	}

	for range 3 {
		a.sync()
	}
	got := a.periodicOf(db.ScopeMembersCore, a.dev.ID)
	if len(got)-before > 1 {
		t.Fatalf("%d replacements after forged snapshots, want at most 1: %v", len(got)-before, got)
	}
	for i := range 3 {
		if rep := a.sync(); len(rep.Snapshots) != 0 {
			t.Errorf("sync %d: snapshots %v", i, rep.Snapshots)
		}
	}
	if len(got) > 0 {
		if s := a.validSnapshot(got[len(got)-1]); s.hdr.ACLVersion != a.club.Head().ACL.Version {
			t.Errorf("replacement names ACL version %d, want %d", s.hdr.ACLVersion, a.club.Head().ACL.Version)
		}
	}
}

// The periodic snapshot of an admin device heals a rebuild left pending
// for lack of a base (§17.4): c rebuilds from it in its next sync, without
// a snapshot written by hand.
func TestPeriodicSnapshotHealsPendingRebuild(t *testing.T) {
	t.Parallel()
	a, b, c, x, y, cut := unpinnedRevocation(t)
	rep := c.sync()
	wantPending(t, c, b, rep, cut, StartNoBase, false)
	if rep := a.sync(); !slices.Contains(rep.Snapshots, db.ScopeMembersCore) {
		t.Fatalf("a: snapshots %v, want members.core", rep.Snapshots)
	}
	rep = c.sync()
	if !slices.Contains(rep.Rebuilt, db.ScopeMembersCore) || slices.Contains(rep.Incomplete, db.ScopeMembersCore) {
		t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	if p := c.pending(); len(p) != 0 {
		t.Errorf("pending after the rebuild: %+v", p)
	}
	for id, want := range map[string]int{x: 1, y: 0} {
		if got := c.count(`SELECT COUNT(*) FROM members WHERE id = ?`, id); got != want {
			t.Errorf("c has %d rows of %s, want %d", got, id, want)
		}
	}
	converged(t, []db.Scope{db.ScopeMembersCore}, a, c)
}

// No snapshot freezes a state that is not derived from verified stream
// prefixes alone: not while a stream of the scope waits or is quarantined,
// not while the outbox holds changes of the scope that are in no segment,
// and not with the frontier of a revoked device beyond its cutoff.
func TestPeriodicSnapshotSkipsUnsafeState(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	b.member(1, "Member", "B")
	b.sync()
	a.sync()
	a.eng.SnapshotAge = time.Nanosecond
	none := func(name string) {
		t.Helper()
		rep, err := a.periodic(a.club.Chain())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if slices.Contains(rep.Snapshots, db.ScopeMembersCore) {
			t.Errorf("%s: snapshot written", name)
		}
		if n := a.count(`SELECT COUNT(*) FROM sync_uploads`); n != 0 {
			t.Errorf("%s: %d files queued", name, n)
		}
		// Each case on its own: a file queued by a failing case would stop
		// the next one before its check.
		a.exec(`DELETE FROM sync_uploads`)
	}

	for _, st := range []string{StatusWaiting, StatusQuarantined} {
		a.exec(`UPDATE sync_streams SET status = ? WHERE device_id = ? AND scope = ?`, st, b.dev.ID, db.ScopeMembersCore)
		none("stream " + st)
	}
	a.exec(`UPDATE sync_streams SET status = ? WHERE device_id = ? AND scope = ?`, StatusOK, b.dev.ID, db.ScopeMembersCore)

	a.member(2, "Unflushed", "A")
	none("unflushed change")
	a.sync()
	// That sync wrote a snapshot; without it the scope stays due below.
	for _, p := range a.periodicOf(db.ScopeMembersCore, a.dev.ID) {
		if err := mem.Delete(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	b.member(3, "Beyond", "Cutoff")
	b.sync()
	v, err := a.club.Revoke(ctx, b.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c := v.Device(b.dev.ID).Cutoff[db.ScopeMembersCore]; c.Seq != 1 {
		t.Fatalf("cutoff %+v", c)
	}
	raw, err := mem.Get(ctx, layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 2))
	if err != nil {
		t.Fatal(err)
	}
	// As if a had applied b's second segment before the revocation.
	a.exec(`UPDATE sync_streams SET seq = 2, hash = ? WHERE device_id = ? AND scope = ?`, wire.Hash(raw), b.dev.ID, db.ScopeMembersCore)
	a.refresh()
	none("frontier beyond the cutoff")
	// At the cutoff with another hash.
	a.exec(`UPDATE sync_streams SET seq = 1, hash = ? WHERE device_id = ? AND scope = ?`, wire.Hash(raw), b.dev.ID, db.ScopeMembersCore)
	none("frontier at the cutoff with another hash")
	// A device the head does not list.
	a.exec(`UPDATE sync_streams SET device_id = ? WHERE device_id = ? AND scope = ?`, strings.Repeat("A", 43), b.dev.ID, db.ScopeMembersCore)
	none("stream of an unknown device")
}

// failingCreate fails every Create of a path with the prefix fail.
type failingCreate struct {
	transport.Transport
	fail string
}

func (f *failingCreate) Create(ctx context.Context, path string, data []byte) error {
	if f.fail != "" && strings.HasPrefix(path, f.fail) {
		return errors.New("disk full")
	}
	return f.Transport.Create(ctx, path, data)
}

// A snapshot that cannot be written to the folder leaves no file there that
// another device reads as valid: it stays queued with its exact bytes and is
// uploaded by the next sync, without a second snapshot. A truncated copy is
// never valid.
func TestPeriodicSnapshotUploadFails(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleSecretary)
	syncAll(a, b)
	b.member(1, "Member", "B")
	b.sync()

	ft := &failingCreate{Transport: mem, fail: "snapshots/"}
	a.eng.Tr = ft
	a.eng.SnapshotAge = time.Nanosecond
	a.refresh()
	rep, err := a.eng.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.UploadErr == nil || !slices.Equal(rep.Snapshots, []db.Scope{db.ScopeMembersCore}) {
		t.Fatalf("upload error %v, snapshots %v", rep.UploadErr, rep.Snapshots)
	}
	if got := a.periodicOf(db.ScopeMembersCore, a.dev.ID); len(got) != 0 {
		t.Fatalf("snapshot in the folder after a failed upload: %v", got)
	}
	var path string
	var data []byte
	if err := a.conn.QueryRow(`SELECT path, data FROM sync_uploads`).Scan(&path, &data); err != nil {
		t.Fatalf("queued snapshot: %v", err)
	}
	// A partial file at a newer name is not valid.
	en, _ := layout.Parse(path)
	partial := layout.SnapshotPath(en.Scope, en.Epoch, hlcAt(time.Now().Add(time.Hour), 0), en.DeviceID)
	mem.Put(partial, data[:len(data)/2])
	pen, _ := layout.Parse(partial)
	a.eng.keys = map[keyRef][]byte{}
	if s, err := a.eng.verifySnapshot(ctx, a.club.Chain(), pen, data[:len(data)/2]); err != nil || s != nil {
		t.Fatalf("partial snapshot used: %v, %v", s, err)
	}
	if err := mem.Delete(ctx, partial); err != nil {
		t.Fatal(err)
	}

	ft.fail = ""
	if rep := a.sync(); len(rep.Snapshots) != 0 {
		t.Errorf("second snapshot %v", rep.Snapshots)
	}
	got := a.periodicOf(db.ScopeMembersCore, a.dev.ID)
	if len(got) != 1 || got[0] != path {
		t.Fatalf("snapshots %v, want %s", got, path)
	}
	if raw, err := mem.Get(ctx, path); err != nil || string(raw) != string(data) {
		t.Errorf("uploaded snapshot differs from the queued one: %v", err)
	}
	a.validSnapshot(path)
}

// If the snapshot cannot be queued, nothing of it stays: the transaction is
// rolled back, the clock is not moved and the sync reports the error.
func TestPeriodicSnapshotWriteErrorRollsBack(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleSecretary)
	syncAll(a, b)
	b.member(1, "Member", "B")
	b.sync()
	a.sync()

	a.eng.SnapshotAge = time.Nanosecond
	var before string
	a.conn.QueryRow(`SELECT hlc FROM sync_device WHERE id = 1`).Scan(&before)
	a.exec(`CREATE TRIGGER fail_upload BEFORE INSERT ON sync_uploads BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	if _, err := a.periodic(a.club.Chain()); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("error %v, want disk full", err)
	}
	var after string
	a.conn.QueryRow(`SELECT hlc FROM sync_device WHERE id = 1`).Scan(&after)
	if after != before {
		t.Errorf("clock moved from %s to %s", before, after)
	}
	if n := a.count(`SELECT COUNT(*) FROM sync_uploads`); n != 0 {
		t.Errorf("%d files queued", n)
	}
	a.refresh()
	if _, err := a.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "snapshot") {
		t.Errorf("sync error %v", err)
	}
	a.exec(`DROP TRIGGER fail_upload`)
	if rep := a.sync(); !slices.Equal(rep.Snapshots, []db.Scope{db.ScopeMembersCore}) {
		t.Errorf("snapshots %v after the error is gone", rep.Snapshots)
	}
}

// A purge applied on the device triggers a snapshot of its scope, which
// holds only erased values (ADR 0004 sections 6 and 7).
func TestPeriodicSnapshotAfterPurge(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, w := newNode(t, "a", mem), newNode(t, "w", mem)
	a.create()
	a.admit(w, acl.RoleBoard)
	syncAll(a, w)
	erika := a.member(1, "Erika", "Musterfrau")
	a.member(2, "Max", "Mustermann")
	syncAll(a, w)
	if rep := a.sync(); len(rep.Snapshots) != 0 {
		t.Fatalf("snapshot before the purge: %v", rep.Snapshots)
	}

	ts := hlcAt(time.Now(), 0)
	mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
		w.craft(craft{scope: db.ScopeMembersCore, seq: 1, ops: []op.Op{purgeOp("members", map[string]any{"id": erika.ID}, ts)}}))
	rep := a.sync()
	if !slices.Equal(rep.Snapshots, []db.Scope{db.ScopeMembersCore}) {
		t.Fatalf("snapshots %v after the purge, want members.core", rep.Snapshots)
	}
	got := a.periodicOf(db.ScopeMembersCore, a.dev.ID)
	if len(got) != 1 {
		t.Fatalf("snapshots %v", got)
	}
	s := a.validSnapshot(got[0])
	marked := false
	for _, r := range s.state.Rows {
		for c, cell := range r.Cells {
			if v, ok := cell.V.(string); ok && strings.Contains(v, "Musterfrau") {
				t.Errorf("erased value in %s.%s", r.T, c)
			}
		}
		if _, ok := r.PurgeMark(); ok && r.T == "members" && r.PK["id"] == erika.ID {
			marked = true
		}
	}
	if !marked {
		t.Error("snapshot without the purge mark")
	}
	if rep := a.sync(); len(rep.Snapshots) != 0 {
		t.Errorf("second snapshot %v", rep.Snapshots)
	}
}
