package engine

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file cover what a device remembers about its own base and its own
// snapshots while it looks for missing changes (ADR 0015, section 6, issue #996).

// baseVerdict returns what n has stored about the base of the member data, as the verdict
// with the seqs of the segments it lacks.
func (n *node) baseVerdict() (verdict string, seqs []uint64, gap bool) {
	n.t.Helper()
	c, err := n.eng.recallVerdict(ctx, n.club.Chain(), n.text(`SELECT hash FROM sync_scopes WHERE scope = 'members.core'`))
	if err != nil {
		n.t.Fatal(err)
	}
	if c == nil {
		return "", nil, false
	}
	for _, r := range c.changed {
		seqs = append(seqs, r.seq)
	}
	slices.Sort(seqs)
	return c.verdict.String(), seqs, c.gap
}

func (n *node) wantBase(verdict string, gap bool, seqs ...uint64) {
	n.t.Helper()
	if v, got, g := n.baseVerdict(); v != verdict || g != gap || !slices.Equal(got, seqs) {
		n.t.Errorf("%s: base %q, lacks %v, gap %v; want %q, %v, %v", n.name, v, got, g, verdict, seqs, gap)
	}
}

// looksAgain lets n look for missing changes once more.
func (n *node) looksAgain() { n.exec(`UPDATE sync_scopes SET filled_acl = ''`) }

// onRead calls do once, before the file at path is read.
type onRead struct {
	transport.Transport
	path string
	do   func()
}

func (f *onRead) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if do := f.do; path == f.path && do != nil {
		f.do = nil
		do()
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

// The device remembers that its base lacks the changes it takes from the folder, with
// their segments, also if the file of the base is gone. Then it may lack more.
func TestFillRemembersWhatTheBaseLacks(t *testing.T) {
	t.Parallel()
	for _, gone := range []bool{false, true} {
		mem, a, b, stale := startedLacking(t)
		if gone {
			mustDelete(t, mem, stale)
		}
		if n := b.fill(); n != 2 {
			t.Errorf("base gone %v: filled %d, want 2", gone, n)
		}
		b.wantBase("lacking", gone, 2, 3)
		removeAll(t, mem, a.dev.ID, 1, 3)
		b.restart()
		b.wantBase("lacking", gone, 2, 3)
	}
}

// Without the file of the base, what it lacks is stored in the transaction that adds the
// changes, and not without them.
func TestFillRemembersTheBaseInOneStep(t *testing.T) {
	t.Parallel()
	mem, _, b, stale := startedLacking(t)
	mustDelete(t, mem, stale)
	b.exec(`CREATE TRIGGER stop BEFORE INSERT ON members WHEN NEW.number = 3 BEGIN SELECT RAISE(ABORT, 'stop'); END`)
	b.refresh()
	if _, err := b.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "stop") {
		t.Fatalf("sync: %v", err)
	}
	b.wantBase("", false)
	b.exec(`DROP TRIGGER stop`)
	b.sync()
	b.wantBase("lacking", true, 2, 3)
}

// The base lacks a change, and a later one overwrites the same field. So nothing is missing
// in the state, but the base is remembered as lacking all the same. Once a removal takes
// the later change away, the earlier one is there.
func TestBaseLacksWhatALaterChangeHides(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	m := a.member(1, "Anna", "Old")
	syncAll(a, b, c)
	old := a.stateNow()
	rename := func(n *node, last string) {
		t.Helper()
		if _, err := n.store.UpdateMember(ctx, m.ID, store.MemberInput{Number: 1, FirstName: "Anna", LastName: last}); err != nil {
			t.Fatal(err)
		}
		n.sync()
	}
	name := func() string { return b.text(`SELECT last_name FROM members WHERE number = 1`) }
	rename(a, "FromA")
	b.startsFromState(a, old)
	b.exec(`UPDATE sync_scopes SET filled_acl = (SELECT acl_hash FROM sync_club)`)
	c.sync()
	rename(c, "FromC")
	b.sync() // like an app from before #996
	if name() != "FromC" {
		t.Fatalf("b has %q", name())
	}

	b.looksAgain()
	if n := b.fill(); n != 0 || name() != "FromC" {
		t.Errorf("filled %d, name %q", n, name())
	}
	b.wantBase("lacking", false, 2)

	// a has not read the change of c, so it does not count after the removal.
	if _, err := a.club.Revoke(ctx, c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	b.sync()
	if name() != "FromA" {
		t.Errorf("b has %q after the removal, want the change its base lacks", name())
	}
	b.wantBase("lacking", false, 2)
}

// A snapshot the device writes is remembered as complete if its state is: it could read all
// below its positions, or its base is known to be complete. It stays so without the files.
func TestOwnSnapshotOfACompleteState(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name               string
		gap, known, remove bool
		want               snapVerdict
	}{
		{name: "everything was read", want: snapComplete},
		{name: "a file is missing", gap: true, want: snapOpen},
		{name: "a file is missing below a complete base", gap: true, known: true, want: snapComplete},
		{name: "that base cannot be read any more", gap: true, known: true, remove: true, want: snapOpen},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mem, a, b, _, good := corrected(t)
			b.startsAgainFrom(good)
			if tc.gap {
				removeAll(t, mem, a.dev.ID, 2, 2)
			}
			if tc.known {
				b.believesComplete(good)
			}
			b.sync()
			if st := b.filled(); !st.done || st.gap != tc.gap {
				t.Fatalf("%+v", st)
			}
			if tc.remove {
				mustDelete(t, mem, good)
			}
			b.staleSnapshot()
			own := b.validSnapshot(b.newestOwn())
			if !tc.gap {
				removeAll(t, mem, a.dev.ID, 1, 3)
			}
			b.restart()
			if c := b.complete(own); c.verdict != tc.want {
				t.Errorf("%s, want %s", c.verdict, tc.want)
			}
		})
	}
}

// A device is removed after the segments were read and before their changes are added:
// nothing is added or remembered under the earlier access list.
func TestFillAfterARemovalMeanwhile(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	b := c.sealed(c.r, c.at(3)) // r has none of them
	c.a.startsAgainFrom(b.path)
	cutoff := map[db.Scope]acl.Cutoff{} // no segment of w counts after this
	for _, s := range db.Scopes {
		if c.a.club.Head().Perm(c.w.dev.ID, s).CanWrite() {
			cutoff[s] = acl.Cutoff{}
		}
	}
	c.a.eng.Tr = &onRead{Transport: c.mem, path: c.path(1), do: func() {
		if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, cutoff); err != nil {
			t.Error(err)
		}
	}}
	if n := c.a.fill(); n != 0 || c.a.has("m1") || c.a.filled().done {
		t.Errorf("filled %d under the earlier version, m1 %v, %+v", n, c.a.has("m1"), c.a.filled())
	}
	c.a.wantBase("", false)
}

// A remembered "complete" outlasts the segments also after the removal of their device, as
// long as the way from the snapshot to the cutoff is there. Without a file on it nobody can
// tell, and the snapshot is open until that is back.
func TestRememberedCompleteAfterARemovalWithoutFiles(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	syncAll(c.a, c.r)
	b := c.sealed(c.r, c.at(2))
	c.a.wantCheck(b, snapComplete, nil, nil)
	c.removeW()
	removeAll(t, c.mem, c.w.dev.ID, 1, 2)
	putBack := removeAll(t, c.mem, c.w.dev.ID, 3, 3)
	c.a.wantCheck(b, snapOpen, nil, []uint64{3})
	putBack()
	c.a.wantCheck(b, snapComplete, nil, nil)
	c.a.restart()
	c.a.wantCheck(b, snapComplete, nil, nil)
}

// What is remembered about the base stays whole after a device was removed whose stream leads
// to its cutoff, also if the file of the base is missing for a while. So the base is not used
// without a change it is known to lack.
func TestKnownLackOfTheBaseAfterARemoval(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	old := c.a.stateNow()
	c.write("ccc")
	c.r.sync()
	c.r.member(50, "Of", "Another")
	c.r.sync()
	c.a.startsFromState(c.r, old)
	base := c.a.coreBase()
	c.remove(c.path(2))
	if rep := c.a.sync(); rep.Filled != 2 {
		t.Fatalf("filled %d, want segment 3 of w and segment 1 of r", rep.Filled)
	}
	c.a.wantBase("lacking", true, 1, 3)

	c.removeW()
	c.a.restart()
	putBack := c.remove(base)
	c.a.fill()
	c.a.wantBase("lacking", true, 1, 3)
	putBack()
	c.remove(c.path(3))
	c.a.restart()
	b := c.a.validSnapshot(base)
	if _, gone := c.a.completed(b, c.a.complete(b)); gone == nil || gone.device != c.w.dev.ID || gone.seq != 3 {
		t.Errorf("waits for %+v, want segment 3 of w", gone)
	}
}

// A device took another branch of a stream than the one that leads to the cutoff of its
// device, and has no gap. What it writes after the removal, before it read the stream again,
// is not remembered as complete: the real branch may hold what it lacks.
func TestOwnSnapshotOverAForkOfARemovedDevice(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	c.a.sync()
	back3 := c.remove(c.path(3))
	c.w.take(c.path(2))
	c.mem.Put(c.path(2), c.w.craft(craft{scope: core, seq: 2, prev: &c.hashes[0], ops: []op.Op{memberOp("forked", hlcAt(time.Now(), 9), 99)}}))
	c.r.sync()
	if st := c.r.filled(); !st.done || st.gap || !c.r.has("forked") {
		t.Fatalf("%+v, forked %v", st, c.r.has("forked"))
	}
	c.remove(c.path(2))
	back3()
	c.removeW()
	c.r.refresh()
	c.r.staleSnapshot()
	if got := c.r.complete(c.r.validSnapshot(c.r.newestOwn())); got.verdict != snapOpen {
		t.Errorf("%s, want open", got.verdict)
	}
}

// An invalid segment that could not be stored belongs to the base it was found below. It is
// not stored for another one the scope was rebuilt from since.
func TestUnstoredInvalidSegmentOfAnEarlierBase(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateInvalid(t)
	e.looksAgain()
	e.exec(`CREATE TRIGGER fail BEFORE INSERT ON sync_base_invalid BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	func() {
		defer e.eng.withKeys()()
		if err := e.eng.fillScopes(ctx, e.club.Chain(), &Report{}); err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatalf("fill: %v", err)
		}
	}()
	e.exec(`DROP TRIGGER fail`)
	c.remove(c.path(2))
	e.exec(`UPDATE sync_scopes SET hash = 'another base' WHERE scope = ?`, core)
	e.fill()
	if n := e.count(`SELECT COUNT(*) FROM sync_base_invalid WHERE base_hash = 'another base'`); n != 0 || !e.filled().done {
		t.Errorf("%d rows for the other base, %+v", n, e.filled())
	}
}

// An invalid segment the search finds itself is remembered with the changes. So nothing
// above it is taken later either, when its file is gone and an older backup is restored.
func TestFillRemembersAnInvalidSegment(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateInvalid(t)
	e.looksAgain()
	e.exec(`CREATE TRIGGER fail BEFORE INSERT ON sync_base_invalid BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	old := e.backupOf()
	func() {
		defer e.eng.withKeys()()
		if err := e.eng.fillScopes(ctx, e.club.Chain(), &Report{}); err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatalf("fill: %v", err)
		}
	}()
	e.exec(`DROP TRIGGER fail`)
	// It was read already, so it does not need its file any more.
	c.remove(c.path(2))
	e.fill()
	if got := c.baseInvalids(e); got != "seq=2 \n" {
		t.Errorf("recorded %q", got)
	}
	editBackup(t, old, `DROP TRIGGER fail`)
	e.mustRestore(old)
	for range 2 {
		if rep := e.sync(); rep.Filled != 0 || e.has("m3") {
			t.Errorf("filled %d, m3 %v above an invalid segment", rep.Filled, e.has("m3"))
		}
		if st := e.filled(); !st.done || !st.gap {
			t.Errorf("%+v, want a gap", st)
		}
		e.restart()
	}
}

// A segment found invalid under a version of a branch that was left is missing like any
// other once its file is gone. Found again, it counts under the present version too.
func TestFillAboveAnInvalidSegmentOfALostBranch(t *testing.T) {
	t.Parallel()
	for _, again := range []bool{false, true} {
		c, e, _, _ := lateInvalid(t)
		e.exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq, acl_head) SELECT scope, hash, ?, 2, 'a lost version' FROM sync_scopes WHERE scope = ?`, c.w.dev.ID, core)
		if again {
			c.proveOver(e)
			if n := e.count(`SELECT COUNT(*) FROM sync_base_invalid WHERE acl_head = (SELECT acl_hash FROM sync_club)`); n != 1 {
				t.Errorf("%d rows under the present version, want 1", n)
			}
		}
		c.remove(c.path(2))
		e.looksAgain()
		if e.fill(); e.has("m3") == again {
			t.Errorf("found again %v: m3 %v", again, e.has("m3"))
		}
		if st := e.filled(); !st.done || !st.gap {
			t.Errorf("%+v, want a gap", st)
		}
	}
}
