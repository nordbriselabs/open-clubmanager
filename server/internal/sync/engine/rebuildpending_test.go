package engine

import (
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file keep a scope whose rebuild after a revocation
// failed marked as pending (§17.4): it stays incomplete, pull applies none
// of its segments, and every sync tries the rebuild again until it succeeds.

// pendingRow is a row of sync_rebuild_pending.
type pendingRow struct {
	device, cause, reason string
	cutoffSeq             int
	cutoffHash            string
	warning               bool
}

// pending returns n's sync_rebuild_pending rows by scope.
func (n *node) pending() map[db.Scope]pendingRow {
	n.t.Helper()
	rows, err := n.conn.Query(`SELECT scope, device_id, cause_scope, COALESCE(cutoff_seq, -1), COALESCE(cutoff_hash, ''), reason, security_warning
		FROM sync_rebuild_pending`)
	if err != nil {
		n.t.Fatal(err)
	}
	defer rows.Close()
	out := map[db.Scope]pendingRow{}
	for rows.Next() {
		var s db.Scope
		var r pendingRow
		if err := rows.Scan(&s, &r.device, &r.cause, &r.cutoffSeq, &r.cutoffHash, &r.reason, &r.warning); err != nil {
			n.t.Fatal(err)
		}
		out[s] = r
	}
	if err := rows.Err(); err != nil {
		n.t.Fatal(err)
	}
	return out
}

// unpinnedRevocation sets up a club of a (admin), b and c (board, no scope
// of a pinned checkpoint): c applies b's second segment of members.core,
// which a never sees, and a revokes b with the cutoff at 1. The initial
// snapshot of members.core, the only one, is then made unreadable, so c
// has no base to rebuild from. It returns b's members x (accepted) and y
// (beyond the cutoff), and the cutoff.
func unpinnedRevocation(t *testing.T) (a, b, c *node, x, y string, cut acl.Cutoff) {
	t.Helper()
	mem := transport.NewMemory()
	a, b, c = newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	x = b.member(1, "Accepted", "B").ID
	b.sync()
	a.sync()
	c.sync()
	y = b.member(2, "Beyond", "Cutoff").ID
	b.sync()
	c.sync()
	if n := c.count(`SELECT COUNT(*) FROM members WHERE id = ?`, y); n != 1 {
		t.Fatal("c did not apply b's second segment")
	}
	for _, n := range []*node{a, b, c} {
		if p := n.pending(); len(p) != 0 {
			t.Fatalf("%s has a pending rebuild before any revocation: %+v", n.name, p)
		}
	}
	v, err := a.club.Revoke(ctx, b.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	cut = v.Device(b.dev.ID).Cutoff[db.ScopeMembersCore]
	if cut.Seq != 1 || cut.Hash == nil {
		t.Fatalf("cutoff %+v, want 1", cut)
	}
	mem.Put(a.initialSnapshot(db.ScopeMembersCore), []byte("unreadable"))
	return a, b, c, x, y, cut
}

// syncWithoutSnapshot is sync for an admin device whose periodic snapshot
// has not reached the folder yet: the files of periodic snapshots it wrote
// are removed again, so that the scope keeps no readable snapshot.
func (n *node) syncWithoutSnapshot() {
	n.t.Helper()
	before := map[string]bool{}
	for _, s := range db.Scopes {
		for _, p := range n.snapshotsBy(s, n.dev.ID) {
			before[p] = true
		}
	}
	rep := n.sync()
	for _, s := range rep.Snapshots {
		for _, p := range n.snapshotsBy(s, n.dev.ID) {
			if !before[p] {
				if err := n.tr.Delete(ctx, p); err != nil {
					n.t.Fatal(err)
				}
			}
		}
	}
}

// wantPending checks that c holds members.core as pending with reason, and
// every other scope it reads as pending for the same cause (members.core
// rebuilds every scope).
func wantPending(t *testing.T, c, b *node, rep *Report, cut acl.Cutoff, reason string, warning bool) {
	t.Helper()
	p := c.pending()
	readable := readable(c.club.Head(), c.dev.ID)
	if len(p) != len(readable) {
		t.Errorf("pending %v, want every readable scope %v", p, readable)
	}
	for _, s := range readable {
		r, ok := p[s]
		if !ok {
			t.Errorf("%s not pending", s)
			continue
		}
		want := pendingRow{device: b.dev.ID, cause: string(db.ScopeMembersCore), reason: reason,
			cutoffSeq: int(cut.Seq), cutoffHash: *cut.Hash, warning: warning}
		if r != want {
			t.Errorf("pending %s: %+v, want %+v", s, r, want)
		}
		if rep != nil && !slices.Contains(rep.Incomplete, s) {
			t.Errorf("%s not reported incomplete: %v", s, rep.Incomplete)
		}
	}
	if rep != nil && len(rep.Rebuilt) != 0 {
		t.Errorf("rebuilt %v", rep.Rebuilt)
	}
}

// A failed rebuild is kept as pending: later syncs, also after a restart of
// the engine, apply no segment of the scope and report it incomplete. A
// matching snapshot later rebuilds the scope and lifts the state; this works
// without a pinned checkpoint (§15.1 choice of snapshot).
func TestRebuildPendingHoldsScope(t *testing.T) {
	a, b, c, x, y, cut := unpinnedRevocation(t)

	rep := c.sync()
	wantPending(t, c, b, rep, cut, StartNoBase, false)
	if n := c.count(`SELECT COUNT(*) FROM members WHERE id IN (?, ?)`, x, y); n != 2 {
		t.Errorf("%d of b's members on c, want both (nothing reset)", n)
	}

	// a writes on; c applies none of it while the rebuild is pending.
	_, before := c.stream(a.dev.ID, db.ScopeMembersCore)
	z := a.member(7, "After", "Pending").ID
	a.syncWithoutSnapshot()
	for _, restart := range []bool{false, true} {
		if restart {
			c.eng = New(c.conn, c.club, c.tr)
		}
		rep := c.sync()
		wantPending(t, c, b, rep, cut, StartNoBase, false)
		if n := c.count(`SELECT COUNT(*) FROM members WHERE id = ?`, z); n != 0 {
			t.Errorf("restart %v: a's member applied while the rebuild is pending", restart)
		}
		if _, seq := c.stream(a.dev.ID, db.ScopeMembersCore); seq != before {
			t.Errorf("restart %v: a's stream moved from %d to %d", restart, before, seq)
		}
		if rep.Applied != 0 {
			t.Errorf("restart %v: applied %d segments", restart, rep.Applied)
		}
	}
	if p := a.pending(); len(p) != 0 {
		t.Errorf("a, which applied nothing beyond the cutoff, has a pending rebuild: %+v", p)
	}

	// a writes a snapshot whose frontier of b is the cutoff: c rebuilds.
	fr := a.frontiers(db.ScopeMembersCore)
	fr[b.dev.ID] = segment.Frontier{Seq: cut.Seq, Hash: cut.Hash}
	a.writeSnapshotAt(db.ScopeMembersCore, 1, nil, fr)
	rep = c.sync()
	if !slices.Contains(rep.Rebuilt, db.ScopeMembersCore) || slices.Contains(rep.Incomplete, db.ScopeMembersCore) {
		t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	if p := c.pending(); len(p) != 0 {
		t.Errorf("pending after the rebuild: %+v", p)
	}
	a.sync()
	c.sync()
	for id, want := range map[string]int{x: 1, y: 0, z: 1} {
		if got := c.count(`SELECT COUNT(*) FROM members WHERE id = ?`, id); got != want {
			t.Errorf("c has %d rows of %s, want %d", got, id, want)
		}
	}
	converged(t, []db.Scope{db.ScopeMembersCore}, a, c)
}

// The rebuild after a revocation removes a member with bank details on a
// device that may no longer read members.bank: the bank row waits instead of
// failing every sync.
func TestRebuildDetachesUnreadableRows(t *testing.T) {
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	beyond, err := b.store.CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Beyond", LastName: "Cutoff", Bank: store.MemberBank{IBAN: ptrTo("DE02120300000000202051")}})
	if err != nil {
		t.Fatal(err)
	}
	b.sync()
	c.sync()
	const bank = `SELECT COUNT(*) FROM member_bank_details`
	if !c.has(beyond.ID) || c.count(bank) != 1 {
		t.Fatal("c did not apply b's member with its bank details")
	}
	if _, err := a.club.ChangeRole(ctx, c.dev.ID, acl.RoleSecretary); err != nil {
		t.Fatal(err)
	}
	if _, err := a.club.Revoke(ctx, b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if rep := c.sync(); !slices.Contains(rep.Rebuilt, db.ScopeMembersCore) {
		t.Fatalf("rebuilt %v", rep.Rebuilt)
	}
	c.sync()
	if c.has(beyond.ID) || c.count(bank) != 0 || c.count(`SELECT COUNT(*) FROM sync_pending WHERE scope = ?`, db.ScopeMembersBank) != 1 {
		t.Errorf("member %v, %d bank rows", c.has(beyond.ID), c.count(bank))
	}
}

// A pending rebuild is tried again even when no stream shows the invalid
// segments anymore (a restore can bring back older stream positions): the
// stored state alone holds the scope until a rebuild succeeds.
func TestRebuildPendingWithoutAffectedStream(t *testing.T) {
	a, b, c, _, _, cut := unpinnedRevocation(t)
	c.sync()
	wantPending(t, c, b, nil, cut, StartNoBase, false)
	c.exec(`UPDATE sync_streams SET seq = 1, hash = ? WHERE device_id = ? AND scope = ?`, *cut.Hash, b.dev.ID, db.ScopeMembersCore)
	z := a.member(7, "After", "Pending").ID
	a.syncWithoutSnapshot()
	rep := c.sync()
	wantPending(t, c, b, rep, cut, StartNoBase, false)
	if n := c.count(`SELECT COUNT(*) FROM members WHERE id = ?`, z); n != 0 {
		t.Error("a's member applied while the rebuild is pending")
	}
}

// Changes waiting in sync_pending are not retried into a scope whose rebuild
// is pending: they may stem from the invalidated segments, and applying them
// would be the incremental apply §17.4 forbids. This holds also when no
// readable scope is ready, the case of members.core, which holds them all.
func TestRebuildPendingKeepsWaitingChanges(t *testing.T) {
	_, b, c, _, _, cut := unpinnedRevocation(t)
	c.sync()
	wantPending(t, c, b, nil, cut, StartNoBase, false)
	tx, err := c.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	ch := replica.FromOp(memberOp("w1", "0000019a1b2c-0009", 91), 1, b.dev.ID)
	if err := replica.AddPending(ctx, tx, db.ScopeMembersCore, ch, "missing_row"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, restart := range []bool{false, true} {
		if restart {
			c.eng = New(c.conn, c.club, c.tr)
		}
		rep := c.sync()
		wantPending(t, c, b, rep, cut, StartNoBase, false)
		if n := c.count(`SELECT COUNT(*) FROM members WHERE id = 'w1'`); n != 0 {
			t.Errorf("restart %v: a waiting change was applied while the rebuild is pending", restart)
		}
		if n := c.count(`SELECT COUNT(*) FROM sync_pending WHERE scope = ?`, db.ScopeMembersCore); n != 1 {
			t.Errorf("restart %v: %d waiting changes of members.core, want 1", restart, n)
		}
	}
}

// Writing the pending state is part of the sync: if it fails, the sync
// fails and nothing is reset; if removing it fails, the rebuild is rolled
// back and the state stays.
func TestRebuildPendingWriteErrors(t *testing.T) {
	t.Run("insert", func(t *testing.T) {
		_, _, c, x, y, _ := unpinnedRevocation(t)
		c.exec(`CREATE TRIGGER pending_fails BEFORE INSERT ON sync_rebuild_pending BEGIN SELECT RAISE(ABORT, 'pending broken'); END`)
		c.refresh()
		if _, err := c.eng.Sync(ctx); err == nil {
			t.Fatal("sync succeeded although the pending state could not be written")
		}
		if n := c.count(`SELECT COUNT(*) FROM members WHERE id IN (?, ?)`, x, y); n != 2 {
			t.Errorf("%d of b's members on c, want both (nothing reset)", n)
		}
	})
	t.Run("delete", func(t *testing.T) {
		a, b, c, _, y, cut := unpinnedRevocation(t)
		c.sync()
		fr := a.frontiers(db.ScopeMembersCore)
		fr[b.dev.ID] = segment.Frontier{Seq: cut.Seq, Hash: cut.Hash}
		a.writeSnapshotAt(db.ScopeMembersCore, 1, nil, fr)
		c.exec(`CREATE TRIGGER pending_kept BEFORE DELETE ON sync_rebuild_pending BEGIN SELECT RAISE(ABORT, 'pending kept'); END`)
		c.refresh()
		if _, err := c.eng.Sync(ctx); err == nil {
			t.Fatal("sync succeeded although the pending state could not be removed")
		}
		if n := c.count(`SELECT COUNT(*) FROM members WHERE id = ?`, y); n != 1 {
			t.Error("rebuild committed although the pending state stays")
		}
		wantPending(t, c, b, nil, cut, StartNoBase, false)
		c.exec(`DROP TRIGGER pending_kept`)
		if rep := c.sync(); !slices.Contains(rep.Rebuilt, db.ScopeMembersCore) {
			t.Errorf("rebuilt %v after the error was gone", rep.Rebuilt)
		}
		if p := c.pending(); len(p) != 0 {
			t.Errorf("pending after the rebuild: %+v", p)
		}
	})
}

// A revoked device that signed two segments at the same seq as its cutoff,
// on the same prefix, with only the version the cutoff does not name in the
// folder: the rebuild stays behind with a security warning (a real fork),
// and the stored state says so on every sync.
func TestRebuildPendingForkAtCutoffSamePrefix(t *testing.T) {
	a, b, j, c := rebuildClub(t, false)
	a.sync()
	if st, seq := a.stream(b.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 1 {
		t.Fatalf("stream of b on a: %s at %d, want ok at 1", st, seq)
	}
	b.member(9, "Fork", "Second")
	b.sync()
	j.sync()
	if _, seq := j.stream(b.dev.ID, db.ScopeMembersCore); seq != 2 {
		t.Fatalf("stream of b on j at %d, want 2", seq)
	}
	mem := a.tr.(*transport.Memory)
	p1, p2 := layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 1), layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 2)
	first, err := mem.Get(ctx, p1)
	if err != nil {
		t.Fatal(err)
	}
	held, err := mem.Get(ctx, p2)
	if err != nil {
		t.Fatal(err)
	}
	prev := wire.Hash(first)
	other := b.craft(craft{scope: db.ScopeMembersCore, seq: 2, prev: &prev, ops: []op.Op{memberOp("h2", "0000019a1b2c-0002", 22)}})
	mem.Put(p2, other)
	a.sync()
	if st, seq := a.stream(b.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 2 {
		t.Fatalf("stream of b on a: %s at %d, want ok at 2", st, seq)
	}
	mem.Put(p2, held)
	v, err := a.club.Revoke(ctx, b.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	cut := v.Device(b.dev.ID).Cutoff[db.ScopeMembersCore]
	if cut.Seq != 2 || cut.Hash == nil || *cut.Hash != wire.Hash(other) {
		t.Fatalf("cutoff %+v, want 2 at the other segment", cut)
	}
	own := ownChange(j)
	for range 2 {
		rep := j.sync()
		wantNotRebuilt(t, j, rep, c.path, own, ScopeStart{Reason: StartRebuildBehind, SecurityWarning: true})
		wantPending(t, j, b, rep, cut, StartRebuildBehind, true)
		if n := j.count(`SELECT COUNT(*) FROM members WHERE id = 'h2'`); n != 0 {
			t.Error("the cutoff's segment was applied")
		}
	}
}
