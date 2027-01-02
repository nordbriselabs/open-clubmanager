package engine

import (
	"fmt"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// The tests of this file cover which base a rebuild takes once the own base is
// known to cover a void segment, and that a find is not lost while files are
// missing (ADR 0010, section 4).

// forged renames m1 in a snapshot as if w's void segment 2 had done it.
func forged(s *replica.Snapshot) {
	for i := range s.Rows {
		if r := &s.Rows[i]; r.T == "members" && r.PK["id"] == "m1" {
			cell := r.Cells["first_name"]
			cell.V, cell.HLC = "Forged", "0000019a1b2c-0002"
			r.Cells["first_name"] = cell
		}
	}
}

// overVoid is a club in which e started from the snapshot from, which covers
// w's void segment 2 with the state mutate made of it, and learned of that
// segment later. The initial snapshot is gone. With older, w's segment 1 is
// gone too, but not a snapshot older than from that names it: a replay from
// there is possible, but proves nothing. pinned says whether e's checkpoint
// pins from; if not, it is of kind "streams". x is another board device.
func overVoid(t *testing.T, pinned, older bool, mutate func(*replica.Snapshot)) (c *voidClub, e, x *node, from string) {
	t.Helper()
	c = newVoidClub(t, acl.RoleBoard)
	x = newNode(t, "x", c.mem)
	c.a.admit(x, acl.RoleBoard)
	c.write("c")
	syncAll(c.a, c.r, x)
	c.remove(c.a.initialSnapshot(core))
	if older {
		c.a.sealSnapshot(core, "0000019a1b2c-0050", nil, c.at(1))
	}
	c.write("vc")
	c.r.sync()
	fr := c.r.frontiers(core)
	// The one r wrote on its own would contradict from while segment 2 is missing.
	for _, honest := range c.r.snapshotsBy(core, c.r.dev.ID) {
		c.remove(honest)
	}
	from, _ = c.r.sealSnapshot(core, "0000019a1b2c-0100", mutate, fr)
	putBack := c.remove(c.path(2))
	if older {
		c.remove(c.path(1))
	}
	edit := pinSnapshot(t, c.mem, &base{path: from, hdr: &segment.SnapshotHeader{Streams: fr}}, nil)
	if !pinned {
		edit = func(cp *checkpoint.Checkpoint) {
			cp.Scopes[core] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: map[string]checkpoint.Floor{}}
		}
	}
	e = newNode(t, "e", c.mem)
	c.a.admitPinned(e, acl.RoleBoard, edit)
	e.sync()
	if got := e.coreBase(); got != from {
		t.Fatalf("e started from %q, want %q", got, from)
	}
	putBack()
	c.write("vc")
	e.sync()
	if got := c.voidSnapshot(e, 1, nil, c.at(5)); got != snapUnchecked {
		t.Fatalf("issue %d, want unchecked", got)
	}
	c.want(e, 5, "2-2 no_write,4-4 no_write", 1, 3, 5)
	return c, e, x, from
}

// revokeAfter lets e apply a change of x, revokes x without it, and returns
// the report of e's next sync and the member of that change.
func (c *voidClub) revokeAfter(e, x *node) (*Report, string) {
	c.t.Helper()
	bad := x.member(20, "Beyond", "Cutoff").ID
	x.sync()
	e.sync()
	if !e.has(bad) {
		c.t.Fatal("e did not apply the change of x")
	}
	if _, err := c.a.club.Revoke(ctx, x.dev.ID, nil); err != nil {
		c.t.Fatal(err)
	}
	return e.sync(), bad
}

// The own base over a void segment is only the last resort of a rebuild: while
// the folder holds another one that passes every check, an effect the own base
// wrongly holds goes away.
func TestBaseVoidRebuildPrefersCleanBase(t *testing.T) {
	t.Parallel()
	for _, streams := range []bool{false, true} {
		for _, clean := range []bool{false, true} {
			t.Run(fmt.Sprintf("streams %v, clean %v", streams, clean), func(t *testing.T) {
				t.Parallel()
				c, e, x, from := overVoid(t, false, false, forged)
				if !streams {
					e.exec(`UPDATE sync_club SET checkpoint_body = NULL, checkpoint_author = NULL, checkpoint_pinned_at = NULL, checkpoint_required = 0`)
					e.exec(`DELETE FROM sync_checkpoint_floors`)
					e.restart()
				}
				want, name := from, "Forged"
				if clean {
					// a has not received w's later segments, but writes one itself,
					// so from does not cover its snapshot.
					var putBack []func()
					for seq := 2; seq <= 5; seq++ {
						putBack = append(putBack, c.remove(c.path(seq)))
					}
					c.a.member(30, "New", "Change")
					c.a.sync()
					want, _ = c.a.sealSnapshot(core, "0000019a1b2c-0200", nil, c.a.frontiers(core))
					name = "X"
					for _, put := range putBack {
						put()
					}
				}
				rep, bad := c.revokeAfter(e, x)
				if !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || e.has(bad) {
					t.Fatalf("rebuilt %v, incomplete %v, starts %+v", rep.Rebuilt, rep.Incomplete, rep.Starts)
				}
				if got := e.coreBase(); got != want {
					t.Errorf("rebuilt from %q, want %q", got, want)
				}
				if got := e.rows(`SELECT first_name FROM members WHERE id = 'm1'`); got != "first_name="+name+" \n" {
					t.Errorf("m1: %s, want %s", got, name)
				}
				c.want(e, 5, "2-2 no_write,4-4 no_write", 1, 3, 5)
				if clean {
					c.a.sync()
					converged(t, []db.Scope{core}, c.a, e)
				}
			})
		}
	}
}

// A pinned own base is used as well if a replay is possible, but only from a
// snapshot that proves nothing itself, as long as it yields the same state. If
// it differs, the base is refused.
func TestBaseVoidRebuildUnprovenReplay(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*replica.Snapshot){"equal": nil, "different": forged} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, e, x, from := overVoid(t, true, true, mutate)
			rep, bad := c.revokeAfter(e, x)
			if mutate == nil {
				if !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || e.has(bad) || e.coreBase() != from {
					t.Fatalf("rebuilt %v, incomplete %v, starts %+v", rep.Rebuilt, rep.Incomplete, rep.Starts)
				}
				c.want(e, 5, "2-2 no_write,4-4 no_write", 1, 3, 5)
				return
			}
			if len(rep.Rebuilt) != 0 || !slices.Contains(rep.Incomplete, core) {
				t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
			}
			wantStarts(t, rep, ScopeStart{Scope: core, Reason: StartReplayUnverified})
		})
	}
}

// While a file between the frontier of the base and the void segment is
// missing, the hash chain does not reach the segment. It is recorded once that
// file is back, although the segment itself is not read again.
func TestBaseVoidFileBetweenMissing(t *testing.T) {
	t.Parallel()
	for _, half := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "half synced"}[half], func(t *testing.T) {
			t.Parallel()
			c, e, _, _ := lateVoid(t)
			raw, err := c.mem.Get(ctx, c.path(3))
			if err != nil {
				t.Fatal(err)
			}
			c.remove(c.path(3))
			if half {
				c.mem.Put(c.path(3), raw[:len(raw)/2])
			}
			e.restart() // it has read segment 3 before
			// Its frontier names the void segment.
			if got := c.voidSnapshot(e, 1, nil, c.at(2)); got != snapInvalid {
				t.Fatalf("issue %d, want invalid", got)
			}
			if got := e.voids(c.w, core); got != "4-4 no_write" {
				t.Fatalf("void segments %q without the chain", got)
			}
			c.mem.Put(c.path(3), raw)
			if got := c.voidSnapshot(e, 2, nil, c.at(5)); got != snapUnchecked {
				t.Errorf("with the file: issue %d, want unchecked", got)
			}
			if got := e.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
				t.Errorf("void segments %q", got)
			}
			c.remove(c.path(2))
			e.restart()
			if got := c.voidSnapshot(e, 3, nil, c.at(5)); got != snapUnchecked {
				t.Errorf("void file deleted, new engine: issue %d, want unchecked", got)
			}
		})
	}
}

// A void segment counts as found also when its verdict comes from the cache.
func TestBaseVoidFoundInCache(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateVoid(t)
	if got := c.voidSnapshot(e, 1, nil, c.at(2)); got != snapInvalid {
		t.Fatalf("issue %d, want invalid", got)
	}
	// As if it had not been below the base before.
	e.exec(`DELETE FROM sync_void_runs WHERE first_seq = 2`)
	c.remove(c.path(2))
	if got := c.voidSnapshot(e, 2, nil, c.at(5)); got != snapUnchecked {
		t.Errorf("issue %d, want unchecked", got)
	}
	if got := e.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
		t.Errorf("void segments %q", got)
	}
}
