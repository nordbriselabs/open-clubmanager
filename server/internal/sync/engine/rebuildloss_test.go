package engine

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file rebuild the member data of a device after the removal of another one
// while a segment is gone (ADR 0015, section 4, issue #998). What the device had before, and
// the rebuild is not meant to take away, has to be there afterwards.

// lossClub is an openClub in which the device e is rebuilt once x is removed. e started from
// the snapshot good, which lacks nothing.
type lossClub struct {
	*voidClub
	e, x *node
	good string
}

// withX returns an openClub with n segments of w and the device x.
func withX(t *testing.T, n int) *lossClub {
	t.Helper()
	c := &lossClub{voidClub: openClub(t, n)}
	c.x = newNode(t, "x", c.mem)
	c.a.admit(c.x, acl.RoleBoard)
	syncAll(c.x, c.a, c.r)
	c.noneBy(c.a, c.r)
	return c
}

// rebuildEntries are the three ways a rebuild searches for its base, by the entry of the
// checkpoint. Each returns a new device that starts from good.
var rebuildEntries = map[string]func(c *voidClub, good string) *node{
	"without an entry":      func(c *voidClub, _ string) *node { return c.a.unnamed() },
	"streams":               func(c *voidClub, _ string) *node { return c.searches() },
	"the named one is gone": func(c *voidClub, good string) *node { return c.a.pins(good) },
}

// rebuilding runs check for each of them, with 3 segments of w.
func rebuilding(t *testing.T, check func(t *testing.T, c *lossClub)) {
	for name, start := range rebuildEntries {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := withX(t, 3)
			c.good = c.seals(c.a, 1, 3, nil)
			c.e = start(c.voidClub, c.good)
			if rep := c.e.sync(); len(rep.Starts) != 0 || c.e.coreBase() != c.good {
				t.Fatalf("starts %+v, from %q", rep.Starts, c.e.coreBase())
			}
			c.r.refresh() // a replacement names an ACL version from here on
			check(t, c)
		})
	}
}

// removesX removes x after e applied a member of it that a does not know, and returns that
// one. The snapshot e started from is gone then.
func (c *lossClub) removesX() (bad string) {
	c.t.Helper()
	bad = c.x.member(20, "Beyond", "Cutoff").ID
	c.x.sync()
	c.e.sync()
	if !c.e.has(bad) {
		c.t.Fatal("e did not apply the change of x")
	}
	c.revokeX()
	return bad
}

func (c *lossClub) revokeX() {
	c.t.Helper()
	if _, err := c.a.club.Revoke(ctx, c.x.dev.ID, nil); err != nil {
		c.t.Fatal(err)
	}
	c.remove(c.good)
}

// adds lets w write the next segment with the changes ops, which e applies and r does not.
func (c *lossClub) adds(ops ...op.Op) {
	c.t.Helper()
	seq := len(c.hashes) + 1
	raw := c.w.craft(craft{scope: core, seq: uint64(seq), prev: &c.hashes[seq-2], ops: ops})
	c.mem.Put(c.path(seq), raw)
	c.hashes = append(c.hashes, wire.Hash(raw))
	c.e.sync()
}

func named(id, hlc, name string) op.Op {
	return op.Op{T: "members", PK: map[string]any{"id": id}, HLC: hlc, Set: map[string]any{"first_name": name}}
}

func (c *lossClub) nameOf(id string) string {
	c.t.Helper()
	return c.e.text(`SELECT COALESCE((SELECT first_name FROM members WHERE id = '` + id + `'), '')`)
}

// keepsAll checks that the next sync of e rebuilds nothing and that its data stays as it is.
func (c *lossClub) keepsAll() *Report {
	c.t.Helper()
	before, base := c.e.dump(core), c.e.coreBase()
	rep := c.e.sync()
	if len(rep.Rebuilt) != 0 || !slices.Contains(rep.Incomplete, core) || c.e.coreBase() != base {
		c.t.Errorf("rebuilt %v from %q, incomplete %v", rep.Rebuilt, c.e.coreBase(), rep.Incomplete)
	}
	if _, ok := c.e.pending()[core]; !ok {
		c.t.Error("the rebuild is not pending")
	}
	if c.e.dump(core) != before {
		c.t.Error("the state changed")
	}
	return rep
}

// rebuilds checks that the next sync of e rebuilds its member data from path, with the members
// of w and without bad.
func (c *lossClub) rebuilds(path, bad string, members ...int) *Report {
	c.t.Helper()
	rep := c.e.sync()
	if !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || c.e.coreBase() != path || c.e.has(bad) {
		c.t.Errorf("rebuilt %v from %q, want %q; incomplete %v, starts %+v", rep.Rebuilt, c.e.coreBase(), path, rep.Incomplete, rep.Starts)
	}
	for _, m := range members {
		if !c.e.has(fmt.Sprintf("m%d", m)) {
			c.t.Errorf("member %d is missing", m)
		}
	}
	return rep
}

func wantNoWarning(t *testing.T, rep *Report) {
	t.Helper()
	for _, st := range rep.Starts {
		if st.warns() {
			t.Errorf("warning %+v", st)
		}
	}
}

// The oldest snapshot lacks a change the device has, and its segment is gone. Nothing is reset
// until the file is back, and an own change made meanwhile stays.
func TestRebuildLosesNoChange(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		bad := c.removesX()
		x := c.seals(c.r, 2, 3, lacks(2))
		putBack := c.remove(c.path(2))
		wantNoWarning(t, c.keepsAll())
		own := c.e.member(30, "Not", "Sent")
		c.keepsAll()
		putBack()
		c.rebuilds(x, bad, 1, 2, 3)
		if !c.e.has(own.ID) {
			t.Error("the own change is gone")
		}
		syncAll(c.a, c.e)
		converged(t, []db.Scope{core}, c.a, c.e)
	})
}

// A base that would lose a change is not tried again on every sync, as each attempt writes all
// scopes. It is after a while, and once a file it waits for is there.
func TestRebuildRemembersWhatWouldLoseAChange(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		bad := c.removesX()
		x := c.seals(c.r, 2, 3, lacks(2))
		putBack := c.remove(c.path(2))
		refused := func() *refusedBase { return c.e.eng.refused[c.r.validSnapshot(x).hash] }
		c.keepsAll()
		first := refused()
		if c.keepsAll(); first == nil || refused() != first {
			t.Fatalf("tried again: %p, %p", first, refused())
		}
		c.e.eng.Now = func() time.Time { return time.Now().Add(refusedFor) }
		if c.keepsAll(); refused() == nil || refused() == first {
			t.Errorf("not tried again after a while")
		}
		c.e.eng.Now = time.Now
		putBack()
		c.rebuilds(x, bad, 1, 2, 3)
	})
}

// The same for a change that waits for its row.
func TestRebuildLosesNoWaitingChange(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		c.adds(named("ghost", "0000019a1b2c-0004", "Waits"))
		waiting := func() int { return c.e.count(`SELECT COUNT(*) FROM sync_pending WHERE op LIKE '%ghost%'`) }
		if waiting() != 1 {
			t.Fatal("nothing waits")
		}
		c.removesX()
		c.seals(c.r, 2, 4, nil)
		c.remove(c.path(4))
		c.keepsAll()
		if waiting() != 1 {
			t.Error("the waiting change is gone")
		}
	})
}

// A snapshot that is known to be complete is used before an older open one.
func TestRebuildPrefersACompleteOne(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		bad := c.removesX()
		_, complete := c.sides(nil)
		c.e.refresh()
		c.e.believesComplete(complete)
		c.remove(c.path(1))
		wantNoWarning(t, c.rebuilds(complete, bad, 1, 2, 3))
	})
}

// sides lets r write a snapshot with the change edit and then a one without. Each names all
// segments of w and one of its author, so neither covers the other, and nothing compares them.
func (c *lossClub) sides(edit func(*replica.Snapshot)) (ofR, ofA string) {
	c.t.Helper()
	paths := [2]string{}
	for i, n := range []*node{c.r, c.a} {
		n.member(50+i, "Of", n.name)
		n.sync()
		c.noneBy(n)
		at := c.at(3)
		at[n.dev.ID] = n.frontiers(core)[n.dev.ID]
		paths[i], _ = n.sealSnapshot(core, hlcAt(time.Now().Add(time.Duration(i+2)*time.Second), 0), edit, at)
		edit = nil
	}
	return paths[0], paths[1]
}

// All are open. The first one would lose a change, the next one does not.
func TestRebuildTriesTheNextBase(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		bad := c.removesX()
		_, next := c.sides(lacks(2))
		c.remove(c.path(2))
		wantNoWarning(t, c.rebuilds(next, bad, 1, 2, 3))
	})
}

// The device started from the incomplete snapshot and took the change it lacks from its
// segment. That is gone since. It is the same if the device does not remember that.
func TestRebuildFromTheOwnOpenBase(t *testing.T) {
	t.Parallel()
	for name, start := range rebuildEntries {
		for _, forgets := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, forgets %v", name, forgets), func(t *testing.T) {
				t.Parallel()
				c := withX(t, 3)
				own := c.seals(c.r, 1, 3, lacks(2))
				c.e = start(c.voidClub, own)
				c.e.sync()
				if c.e.coreBase() != own || !c.e.has("m2") {
					t.Fatalf("from %q, member 2 %v", c.e.coreBase(), c.e.has("m2"))
				}
				c.good = c.seals(c.a, 2, 3, nil)
				bad := c.removesX()
				c.noneBy(c.e) // it lacks nothing
				putBack := c.remove(c.path(2))
				if forgets {
					c.e.exec(`DELETE FROM sync_snapshot_verdicts`)
					c.e.restart()
				}
				wantNoWarning(t, c.keepsAll())
				putBack()
				c.rebuilds(own, bad, 1, 2, 3)
			})
		}
	}
}

// A change whose segment is gone was replaced by one of the removed device. With that one, the
// state does not show it any more, but it has to come back.
func TestRebuildKeepsWhatARemovedChangeHid(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		c.adds(named("m1", "0000019a1b2c-0004", "FromW"))
		c.mem.Put(layout.SegmentPath(c.x.dev.ID, core, 1), c.x.craft(craft{scope: core, seq: 1, ops: []op.Op{named("m1", "0000019a1b2c-0005", "FromX")}}))
		if c.e.sync(); c.nameOf("m1") != "FromX" {
			t.Fatalf("e has %q", c.nameOf("m1"))
		}
		c.revokeX()
		c.seals(c.r, 2, 4, nil)
		putBack := c.remove(c.path(4))
		c.keepsAll()
		putBack()
		if c.e.sync(); c.nameOf("m1") != "FromW" {
			t.Errorf("e has %q after the rebuild", c.nameOf("m1"))
		}
	})
}

// What the removed device wrote up to its cutoff stays as well, although its stream goes on
// behind that.
func TestRebuildKeepsARemovedDeviceUpToItsCutoff(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		before := c.x.member(40, "Before", "Cutoff").ID
		c.x.sync()
		syncAll(c.a, c.e)
		at := c.at(3)
		at[c.x.dev.ID] = c.a.frontiers(core)[c.x.dev.ID]
		bad := c.removesX()
		lacking, _ := c.r.sealSnapshot(core, hlcAt(time.Now().Add(2*time.Second), 0), nil, at) // r has not read it
		putBack := c.remove(layout.SegmentPath(c.x.dev.ID, core, 1))
		c.keepsAll()
		putBack()
		if c.rebuilds(lacking, bad, 1, 2, 3); !c.e.has(before) {
			t.Error("the change before the cutoff is gone")
		}
	})
}

// The removed device signed two branches of its stream. What the device applied lies on the
// other one than the cutoff, so an open base without it is used.
func TestRebuildTakesTheOtherBranchOfARemovedDevice(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		branch := func(id string, number int) {
			var prev *string
			for seq := uint64(1); seq <= 2; seq++ {
				raw := c.x.craft(craft{scope: core, seq: seq, prev: prev, ops: []op.Op{memberOp(id, fmt.Sprintf("0000019a1b2c-000%d", 4+seq), number)}})
				c.mem.Put(layout.SegmentPath(c.x.dev.ID, core, seq), raw)
				prev = ptrTo(wire.Hash(raw))
			}
		}
		branch("other", 40)
		if c.e.sync(); !c.e.has("other") {
			t.Fatal("e did not apply the other branch")
		}
		branch("real", 41)
		c.a.sync()
		c.revokeX()
		open := c.seals(c.r, 2, 3, nil)
		c.remove(c.path(1))
		if c.rebuilds(open, "other", 1, 2, 3); !c.e.has("real") {
			t.Error("the change of the cutoff is missing")
		}
	})
}

// A final erasure whose segment is gone stays: a snapshot that lacks it is no base.
func TestRebuildKeepsAnErasure(t *testing.T) {
	openPurgeGate(t)
	rebuilding(t, func(t *testing.T, c *lossClub) {
		c.adds(op.Op{T: "members", PK: map[string]any{"id": "m1"}, HLC: "0000019a1b2c-0004", Set: map[string]any{"deleted_at": "2026-01-02T00:00:00.000Z"}},
			purgeOp("members", map[string]any{"id": "m1"}, "0000019a1b2c-0005"))
		if c.nameOf("m1") == "X" {
			t.Fatalf("m1 is not erased: %s", c.e.rows(`SELECT status, detail FROM sync_streams`))
		}
		c.removesX()
		c.noneBy(c.e) // it wrote one for the erasure
		c.seals(c.r, 2, 4, nil)
		c.remove(c.path(4))
		if c.keepsAll(); c.nameOf("m1") == "X" {
			t.Error("the erased value is back")
		}
	})
}

// S0 of a holds change 2, whose segment is gone. P of r covers it and lacks the change. So P is
// no base either, and both are named. It is the same if a replaced S0 with one that P does not
// cover.
func TestRebuildComparesWithAReplacedOne(t *testing.T) {
	t.Parallel()
	for _, replaced := range []bool{false, true} {
		t.Run(fmt.Sprintf("replaced %v", replaced), func(t *testing.T) {
			t.Parallel()
			c := withX(t, 3)
			c.good = c.seals(c.a, 0, 3, nil)
			c.e = c.a.unnamed()
			c.e.sync()
			bad := c.removesX()
			s0 := c.seals(c.a, 1, 2, lacks(3))
			p := c.seals(c.r, 2, 3, lacks(2))
			if replaced {
				c.a.member(50, "Of", "A")
				c.a.sync()
				at := c.at(2)
				at[c.a.dev.ID] = c.a.frontiers(core)[c.a.dev.ID]
				c.a.sealSnapshot(core, hlcAt(time.Now().Add(3*time.Second), 0), lacks(3), at)
			}
			putBack2, putBack3 := c.remove(c.path(2)), c.remove(c.path(3)) // without 3 only P gets to it
			rep := c.keepsAll()
			want := ScopeStart{Scope: core}
			want.noteContradiction(false, Contradiction{Path: p, Author: c.r.dev.ID, BasePath: s0, BaseAuthor: c.a.dev.ID,
				Open: []OpenSegment{c.missing(3)}})
			wantStarts(t, rep, want)
			if got := c.e.pending()[core]; !got.warning {
				t.Errorf("pending %+v without the warning", got)
			}
			putBack2()
			putBack3()
			c.rebuilds(s0, bad, 1, 2, 3)
		})
	}
}

// The own base over a void segment stays the last resort: it is used if the other one is open
// too and would lose a change, and only then.
func TestRebuildFromTheOwnBaseOverVoidsAfterAll(t *testing.T) {
	t.Parallel()
	for _, loses := range []bool{false, true} {
		t.Run(fmt.Sprintf("the other one loses a change %v", loses), func(t *testing.T) {
			t.Parallel()
			c, e, x, from := overVoid(t, false, false, forged)
			e.exec(`UPDATE sync_club SET checkpoint_body = NULL, checkpoint_author = NULL, checkpoint_pinned_at = NULL, checkpoint_required = 0`)
			e.exec(`DELETE FROM sync_checkpoint_floors`)
			e.exec(`DELETE FROM sync_snapshot_verdicts`)
			e.restart()
			bad := x.member(20, "Beyond", "Cutoff").ID
			x.sync()
			e.sync()
			if _, err := c.a.club.Revoke(ctx, x.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			// It stops before the void segment.
			lacking, name := []int{2, 3, 4, 5}, "X"
			if loses {
				lacking, name = append(lacking, 1), "Forged"
			}
			want, _ := c.a.sealSnapshot(core, "0000019a1b2c-0200", lacks(lacking...), c.at(1))
			if loses {
				want = from
			}
			c.remove(c.path(1))
			l := &lossClub{voidClub: c, e: e, x: x}
			l.rebuilds(want, bad, 1, 3, 5)
			if got := l.nameOf("m1"); got != name {
				t.Errorf("m1 is %q, want %q", got, name)
			}
		})
	}
}

// The own base holds the effect of a void segment nobody knew of, as its file was missing. The
// rebuild finds that one on the way from another base, which is open. The effect goes away.
// That is so too if a segment that counts has a change with the same HLC, in another row or in
// another column of the same one.
func TestRebuildTakesTheEffectOfAVoidSegmentItFinds(t *testing.T) {
	t.Parallel()
	for name, same := range map[string]*op.Op{"alone": nil,
		"another row": ptrTo(named("m3", "0000019a1b2c-0002", "Counts")),
		"another column": {T: "members", PK: map[string]any{"id": "m1"}, HLC: "0000019a1b2c-0002",
			Set: map[string]any{"last_name": "Counts"}}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			takesTheEffect(t, same)
		})
	}
}

func takesTheEffect(t *testing.T, same *op.Op) {
	c := &lossClub{voidClub: newVoidClub(t, acl.RoleBoard)}
	c.x = newNode(t, "x", c.mem)
	c.a.admit(c.x, acl.RoleBoard)
	c.write("c")
	syncAll(c.a, c.r, c.x)
	c.remove(c.a.initialSnapshot(core))
	clean := c.seals(c.a, 1, 1, nil)
	c.write("vc")
	c.r.sync()
	c.noneBy(c.r)
	c.good, _ = c.r.sealSnapshot(core, hlcAt(time.Now().Add(-time.Minute), 0), forged, c.at(3))
	putClean, putBack := c.remove(clean), c.remove(c.path(2))
	c.e = c.a.unnamed()
	if c.e.sync(); c.e.coreBase() != c.good || c.nameOf("m1") != "Forged" {
		t.Fatalf("from %q, m1 is %q", c.e.coreBase(), c.nameOf("m1"))
	}
	if same != nil {
		c.adds(*same)
	}
	bad := c.removesX()
	putClean()
	putBack()
	c.remove(c.path(1))
	if got := c.e.voids(c.w, core); got != "" {
		t.Fatalf("e knows of %s", got)
	}
	if c.rebuilds(clean, bad, 1, 3); c.nameOf("m1") != "X" {
		t.Errorf("m1 is %q", c.nameOf("m1"))
	}
}

// A removed device gives a change behind its cutoff the HLC of a harmless one before it, in
// another row or in another column of the same row. The change goes all the same, also if only
// an open base is left.
func TestRebuildTakesAChangeWithTheClockOfAKeptOne(t *testing.T) {
	t.Parallel()
	for _, kept := range []op.Op{named("m3", "0000019a1b2c-0009", "Kept"),
		{T: "members", PK: map[string]any{"id": "m1"}, HLC: "0000019a1b2c-0009", Set: map[string]any{"last_name": "Kept"}}} {
		t.Run(kept.PK["id"].(string), func(t *testing.T) {
			rebuilding(t, func(t *testing.T, c *lossClub) {
				put := func(seq uint64, prev *string, o op.Op) *string {
					raw := c.x.craft(craft{scope: core, seq: seq, prev: prev, ops: []op.Op{o}})
					c.mem.Put(layout.SegmentPath(c.x.dev.ID, core, seq), raw)
					return ptrTo(wire.Hash(raw))
				}
				first := put(1, nil, kept)
				c.a.sync()
				put(2, first, named("m1", "0000019a1b2c-0009", "Forged"))
				if c.e.sync(); c.nameOf("m1") != "Forged" {
					t.Fatalf("m1 is %q", c.nameOf("m1"))
				}
				c.revokeX()
				open := c.seals(c.r, 2, 3, nil) // r has read nothing of x
				c.remove(c.path(1))
				if c.rebuilds(open, "", 1, 2, 3); c.nameOf("m1") != "X" {
					t.Errorf("m1 is %q", c.nameOf("m1"))
				}
				if n := c.e.count(`SELECT COUNT(*) FROM members WHERE first_name = 'Kept' OR last_name = 'Kept'`); n != 1 {
					t.Error("the change before the cutoff is gone")
				}
			})
		})
	}
}

// A final erasure behind the cutoff goes too, with the clocks it gave the erased columns.
func TestRebuildTakesAnErasureBehindTheCutoff(t *testing.T) {
	openPurgeGate(t)
	rebuilding(t, func(t *testing.T, c *lossClub) {
		c.mem.Put(layout.SegmentPath(c.x.dev.ID, core, 1), c.x.craft(craft{scope: core, seq: 1, ops: []op.Op{
			{T: "members", PK: map[string]any{"id": "m1"}, HLC: "0000019a1b2c-0008", Set: map[string]any{"deleted_at": "2026-01-02T00:00:00.000Z"}},
			purgeOp("members", map[string]any{"id": "m1"}, "0000019a1b2c-0009")}}))
		if c.e.sync(); c.nameOf("m1") == "X" {
			t.Fatal("m1 is not erased")
		}
		c.revokeX()
		c.noneBy(c.e) // it wrote one for the erasure
		open := c.seals(c.r, 2, 3, nil)
		c.remove(c.path(1))
		if c.rebuilds(open, "", 1, 2, 3); c.nameOf("m1") != "X" {
			t.Errorf("m1 is %q", c.nameOf("m1"))
		}
	})
}

// An own change needs another clock epoch, which also rebuilds the scope. That loses no change
// either, and the own one waits. Once the file is back, it is sent.
func TestSettlingLosesNoChange(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		c.remove(c.good)
		x := c.seals(c.r, 2, 3, lacks(2))
		c.settles(x, c.remove(c.path(2)))
	})
}

// The same if the own base cannot be used and the open one comes after it.
func TestSettlingLosesNoChangeAfterAnUnusableBase(t *testing.T) {
	t.Parallel()
	c := &lossClub{voidClub: openClub(t, 3)}
	own := c.seals(c.a, 1, 3, lacks(2))
	c.e = c.searches()
	if rep := c.e.sync(); len(rep.Starts) != 0 || c.e.coreBase() != own || !c.e.has("m2") {
		t.Fatalf("starts %+v, from %q", rep.Starts, c.e.coreBase())
	}
	c.seals(c.r, 2, 3, lacks(2))
	c.noneBy(c.e)
	c.settles(own, c.remove(c.path(2)))
}

// settles checks that an own change of e that needs another clock epoch costs no data while
// segment 2 is gone, and that it is sent once putBack was called, after a rebuild from base.
func (c *lossClub) settles(base string, putBack func()) {
	c.t.Helper()
	own := c.e.member(30, "Own", "Change").ID
	c.e.exec(`UPDATE sync_outbox SET clock_epoch = 2`)
	for range 2 {
		rep := c.e.sync()
		if len(rep.Rebuilt) != 0 || !slices.Contains(rep.Incomplete, core) || !c.e.has("m2") || !c.e.has(own) || c.e.count(`SELECT COUNT(*) FROM sync_outbox`) == 0 {
			c.t.Fatalf("rebuilt %v, incomplete %v, m2 %v, own change %v", rep.Rebuilt, rep.Incomplete, c.e.has("m2"), c.e.has(own))
		}
		if len(rep.Starts) == 0 {
			c.t.Error("the report does not say why")
		}
		wantNoWarning(c.t, rep)
	}
	putBack()
	if rep := c.e.sync(); !slices.Contains(rep.Rebuilt, core) || c.e.coreBase() != base || !c.e.has("m2") || !c.e.has(own) {
		c.t.Errorf("rebuilt %v from %q", rep.Rebuilt, c.e.coreBase())
	}
	if c.a.sync(); !c.a.has(own) {
		c.t.Error("the own change was not sent")
	}
}

// An open base that holds all the device has holds no own change up, although its file never
// comes back.
func TestSettlingFromAnOpenBase(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		c.remove(c.good)
		open := c.seals(c.r, 2, 3, nil)
		c.remove(c.path(1))
		own := c.e.member(30, "Own", "Change").ID
		c.e.exec(`UPDATE sync_outbox SET clock_epoch = 2`)
		if rep := c.e.sync(); !slices.Contains(rep.Rebuilt, core) || c.e.coreBase() != open || !c.e.has("m2") {
			t.Errorf("rebuilt %v from %q", rep.Rebuilt, c.e.coreBase())
		}
		if c.a.sync(); !c.a.has(own) {
			t.Error("the own change was not sent")
		}
	})
}

// If the rebuild is interrupted or a file cannot be read, nothing has changed, and the next sync
// tries again.
func TestRebuildFromAnOpenBaseInOneStep(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		bad := c.removesX()
		open := c.seals(c.r, 2, 3, nil)
		later := c.seals(c.a, 3, 3, nil)
		c.remove(c.path(1))
		before := c.e.dump(core)
		fails := func(why string) {
			t.Helper()
			c.e.refresh()
			if _, err := c.e.eng.Sync(ctx); err == nil {
				t.Errorf("%s: sync went through", why)
			}
			if c.e.dump(core) != before {
				t.Errorf("%s: the state changed", why)
			}
		}
		c.e.exec(`CREATE TRIGGER test_stop BEFORE INSERT ON sync_scopes BEGIN SELECT RAISE(ABORT, 'stop'); END`)
		fails("interrupted")
		c.e.exec(`DROP TRIGGER test_stop`)
		c.e.eng.Tr = &failingGet{Transport: c.mem, path: later}
		fails("unreadable")
		c.e.eng.Tr = c.mem
		c.rebuilds(open, bad, 1, 2, 3)
	})
}

// An own change may be in the state only, as it came with the base. That is so if the database is
// an older backup. An open snapshot that lacks it is no base.
func TestRebuildLosesNoOwnChangeOfTheBase(t *testing.T) {
	t.Parallel()
	rebuilding(t, func(t *testing.T, c *lossClub) {
		own := c.e.member(30, "Own", "Change").ID
		c.e.sync()
		at := c.at(3)
		at[c.e.dev.ID] = c.e.frontiers(core)[c.e.dev.ID]
		c.removesX()
		c.e.exec(`DELETE FROM sync_history WHERE pk LIKE '%` + own + `%'`)
		c.r.sealSnapshot(core, hlcAt(time.Now().Add(2*time.Second), 0), func(*replica.Snapshot) {}, at) // r has not read it
		c.remove(layout.SegmentPath(c.e.dev.ID, core, 1))
		if c.keepsAll(); !c.e.has(own) {
			t.Error("the own change is gone")
		}
	})
}
