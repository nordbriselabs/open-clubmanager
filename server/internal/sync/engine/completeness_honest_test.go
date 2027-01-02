package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// ADR 0015 rests on one assumption: a snapshot of a device that applied all it claims
// passes the check, so that no honest one is ever said to lack changes. The tests of this
// file show that for the cases in which the state of a device and the segments differ in
// form. Each snapshot is written by the app itself (writePeriodic).

// honest lets n write and upload a snapshot of scope s from its state as it is, and
// returns its path, or "" if the app would write none.
func (n *node) honest(s db.Scope) string {
	n.t.Helper()
	before := n.snapshotsBy(s, n.dev.ID)
	defer n.eng.withKeys()()
	chain := n.club.Chain()
	key, err := n.eng.snapshotKey(ctx, chain, s, false)
	if err != nil {
		n.t.Fatal(err)
	}
	if key == nil {
		return ""
	}
	settled, err := n.eng.settledState(ctx, chain, s)
	if err != nil {
		n.t.Fatal(err)
	}
	wrote, err := n.eng.writePeriodic(ctx, chain, s, key, settled, snapWrite{again: true})
	if err != nil {
		n.t.Fatal(err)
	}
	if !wrote {
		return ""
	}
	if _, err := replica.Upload(ctx, n.conn, n.tr); err != nil {
		n.t.Fatal(err)
	}
	after := n.snapshotsBy(s, n.dev.ID)
	if len(after) != len(before)+1 {
		n.t.Fatalf("%s: snapshots %v", n.name, after)
	}
	return after[len(after)-1]
}

// wantHonest lets each author write a snapshot of every scope and checks it on all of
// them, without what they know of earlier ones. It must be complete, and there must be
// one of members.core by each. None contradicts another one in the folder.
func wantHonest(t *testing.T, authors ...*node) {
	t.Helper()
	for _, author := range authors {
		for _, s := range readable(author.club.Head(), author.dev.ID) {
			path := author.honest(s)
			if path == "" {
				if s == core {
					t.Errorf("%s writes no snapshot of %s", author.name, s)
				}
				continue
			}
			for _, n := range authors {
				wantComplete(t, n, path)
			}
		}
	}
	for _, n := range authors {
		n.wantNoContradiction(core)
	}
}

// wantComplete fails unless n finds the snapshot at path to be complete by reading every
// segment it covers.
func wantComplete(t *testing.T, n *node, path string) {
	t.Helper()
	n.exec(`DELETE FROM sync_snapshot_verdicts`)
	b := n.validSnapshot(path)
	c := n.complete(b)
	if c.verdict == snapComplete {
		return
	}
	detail := ""
	if c.verdict == snapLacking {
		if st, _ := n.completed(b, c); st != nil {
			diff, err := replica.CompareReplay(ctx, b.hdr.Scope, st, b.state, nil)
			detail = fmt.Sprintf("first difference %v, %v", diff, err)
		}
	}
	t.Errorf("%s: honest snapshot %s is %s: changed %v, waits %+v, %s", n.name, path, c.verdict, c.changed, c.waits, detail)
}

// Every table, changes of the same row on two devices, deletions, and values a device
// fills in itself.
func TestHonestSnapshotEverydayData(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	a.fillTables()
	syncAll(a, b)
	m := a.member(20, "Max", "Muster").ID
	gone := b.member(21, "Moritz", "Muster").ID
	syncAll(a, b)
	a.rename(m, 20, "Older")
	b.rename(m, 20, "Newer")
	if err := a.store.DeleteMember(ctx, gone); err != nil {
		t.Fatal(err)
	}
	b.rename(gone, 21, "Edited")
	syncAll(a, b)
	wantHonest(t, a, b)
}

// Two members with the same number, before and after the conflict is settled.
func TestHonestSnapshotDuplicateNumbers(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	a.member(7, "From", "A")
	m := b.member(7, "From", "B").ID
	syncAll(a, b)
	if n := a.count(`SELECT COUNT(*) FROM sync_conflicts`); n != 1 {
		t.Fatalf("%d conflicts", n)
	}
	wantHonest(t, a, b)
	if _, err := b.store.UpdateMember(ctx, m, store.MemberInput{Number: 8, FirstName: "From", LastName: "B"}); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	wantHonest(t, a, b)
}

// A mandate that waits for its member, a row of another scope.
func TestHonestSnapshotWaitingForAnotherScope(t *testing.T) {
	t.Parallel()
	c := newWaitingClub(t)
	c.j.sync()
	path := c.j.honest(bankScope)
	if b := c.a.validSnapshot(path); len(b.state.Pending) == 0 {
		t.Fatal("nothing waits in the snapshot")
	}
	wantComplete(t, c.a, path)
	wantComplete(t, c.j, path)
	c.arrive(c.j)
	wantComplete(t, c.a, path)
	wantHonest(t, c.a, c.j)
}

// An edit and a final deletion that wait for their own row, which comes from a stream the
// snapshot does not name yet.
func TestHonestSnapshotWaitingForItsRow(t *testing.T) {
	openPurgeGate(t)
	for _, purge := range []bool{false, true} {
		t.Run(fmt.Sprintf("purge %v", purge), func(t *testing.T) {
			mem := transport.NewMemory()
			a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
			a.create()
			a.admit(b, acl.RoleBoard)
			a.admit(c, acl.RoleBoard)
			syncAll(a, b, c)
			m := a.member(1, "Erika", "Muster").ID
			syncAll(a, b)
			if purge {
				b.leaves(m, "Muster")
				b.erase(m, "Muster")
			} else {
				b.rename(m, 1, "Edited")
			}
			b.sync()
			putBack := removeAll(t, mem, a.dev.ID, 1, 1)
			c.sync()
			if n := c.count(`SELECT COUNT(*) FROM sync_pending WHERE scope = ?`, core); n == 0 {
				t.Fatal("nothing waits on c")
			}
			path := c.honest(core)
			if path == "" {
				t.Fatal("no snapshot with a waiting change")
			}
			wantComplete(t, c, path)
			putBack()
			wantComplete(t, a, path)
			syncAll(a, b, c)
			wantComplete(t, c, path)
			wantHonest(t, a, b, c)
		})
	}
}

// leaves makes the member m one that left the club, as an erasure asks for.
func (n *node) leaves(m, last string) {
	n.t.Helper()
	in := store.MemberInput{Number: 1, FirstName: "Erika", LastName: last, ExitDate: ptrTo(time.Now().AddDate(0, 0, -2))}
	if _, err := n.store.UpdateMember(ctx, m, in); err != nil {
		n.t.Fatal(err)
	}
}

// A final deletion, with edits of the erased row from before, at the same time and after.
func TestHonestSnapshotPurge(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	m := a.member(1, "Erika", "Muster").ID
	a.member(2, "Max", "Muster")
	syncAll(a, b)
	if _, err := a.store.CreateHousehold(ctx, store.HouseholdInput{Name: "Muster", MemberIDs: []string{m}}); err != nil {
		t.Fatal(err)
	}
	a.leaves(m, "Muster")
	syncAll(a, b)
	a.erase(m, "Muster")
	b.rename(m, 1, "Offline")
	a.sync()
	b.sync()
	if n := b.count(`SELECT COUNT(*) FROM sync_field_clock WHERE col = '*' AND purged = 1`); n == 0 {
		t.Fatal("b has no purge mark")
	}
	syncAll(a, b)
	wantHonest(t, a, b)
}

// A final deletion on a branch that lost does not count, and the values are back.
func TestHonestSnapshotPurgeUndone(t *testing.T) {
	s, _, _ := erasedOnBranch(t)
	syncAll(s.d, s.a, s.b, s.d)
	wantHonest(t, s.a, s.b)
}

// Segments of every older schema version, read and named by an app of this one.
func TestHonestSnapshotOlderSchema(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	var prev *string
	for schema := 1; schema < purgeSchema; schema++ {
		o := memberOp(fmt.Sprintf("m%d", schema), fmt.Sprintf("0000019a1b2c-%04x", schema), schema)
		raw := c.w.craft(craft{scope: core, seq: uint64(schema), prev: prev, schema: schema, ops: []op.Op{o}})
		c.mem.Put(c.path(schema), raw)
		h := c.fileHash(c.path(schema))
		prev = &h
	}
	syncAll(c.a, c.r)
	if st, seq := c.r.stream(c.w.dev.ID, core); st != StatusOK || seq != purgeSchema-1 {
		t.Fatalf("stream %s at %d", st, seq)
	}
	c.r.rename("m1", 1, "Newer")
	syncAll(c.r, c.a)
	wantHonest(t, c.a, c.r)
}

// A device that was removed: the others rebuild up to its cutoff.
func TestHonestSnapshotAfterRemoval(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	m := b.member(1, "Accepted", "B").ID
	syncAll(b, a, c)
	b.member(2, "Beyond", "Cutoff")
	b.sync()
	c.sync()
	c.rename(m, 1, "Own")
	c.sync()
	if _, err := a.club.Revoke(ctx, b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	syncAll(a, c)
	if c.hasMember(2) {
		t.Fatal("c kept a change beyond the cutoff")
	}
	wantHonest(t, a, c)
}

// A device whose database was restored read its own changes back.
func TestHonestSnapshotAfterRestore(t *testing.T) {
	t.Parallel()
	_, a, b, _ := restored(t)
	a.member(4, "Dora", "D")
	syncAll(a, b)
	wantHonest(t, a, b)
}

// Streams in which a device wrote on a branch of the ACL that lost: with void segments
// whose changes were sent again, with segments that count only now, and with changes that
// were applied with another clock epoch.
func TestHonestSnapshotAfterABranchWasLeft(t *testing.T) {
	t.Parallel()
	for name, fork := range map[string]func(t *testing.T) *branchClub{
		"own void segment":  func(t *testing.T) *branchClub { s, _ := ownVoid(t); return s },
		"void one counts":   func(t *testing.T) *branchClub { s, _ := voidThenCounts(t); return s },
		"rights that count": func(t *testing.T) *branchClub { s, _ := promoted(t); return s },
		"other clock epoch": func(t *testing.T) *branchClub { s, _, _ := epochClub(t); return s },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := fork(t)
			syncAll(s.a, s.b, s.c, s.d)
			s.b.member(30, "After", "Fork")
			syncAll(s.b, s.a, s.d, s.b)
			wantHonest(t, s.a, s.b, s.d)
		})
	}
}

// The own segment a snapshot names may still wait for its upload.
func TestHonestSnapshotBeforeUpload(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	a.member(4, "Not", "Uploaded")
	a.flushOnly()
	_, seq := a.stream(a.dev.ID, core)
	if _, err := a.tr.Get(ctx, layout.SegmentPath(a.dev.ID, core, uint64(seq))); err == nil {
		t.Fatal("the segment is in the folder")
	}
	tx, err := a.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	streams, ok, err := snapshotFrontiers(ctx, tx, a.club.Head(), core)
	tx.Rollback()
	if err != nil || !ok || streams[a.dev.ID].Seq != uint64(seq) {
		t.Fatalf("%v, %v, %v", streams, ok, err)
	}
	path, raw := a.sealSnapshot(core, hlcAt(time.Now(), 1), nil, streams)
	done := a.eng.withKeys()
	defer done()
	b, err := a.eng.openSnapshot(ctx, core, raw)
	if err != nil || b == nil {
		t.Fatal(err)
	}
	b.path = path
	a.wantCheck(b, snapComplete, nil, nil)
}
