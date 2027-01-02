package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover who may end the check of a snapshot, and how often a
// device reads the folder for it.

// countSegments returns what runs fn and returns how many segments n reads meanwhile.
func (n *node) countSegments(fn func()) int {
	n.t.Helper()
	before := n.eng.Tr
	reads := &folderReads{Transport: before}
	n.eng.Tr = reads
	defer func() { n.eng.Tr = before }()
	fn()
	if reads.unlimited != 0 {
		n.t.Errorf("%d files read without a limit", reads.unlimited)
	}
	return reads.segments
}

// The author of a snapshot can let the stream of another device lead to files that device
// never signed. They prove nothing about it, so the snapshot is never complete.
func TestCompletenessForeignChain(t *testing.T) {
	t.Parallel()
	for name, forge := range map[string]func(c *voidClub, seq uint64, prev *string) []byte{
		"signed by another device": func(c *voidClub, seq uint64, prev *string) []byte {
			return c.w.craft(craft{scope: core, seq: seq, prev: prev, signer: c.r, ops: []op.Op{memberOp("forged", hlcAt(time.Now(), int(seq)), 99)}})
		},
		"header of another device": func(c *voidClub, seq uint64, prev *string) []byte {
			return c.r.craft(craft{scope: core, seq: seq, prev: prev, ops: []op.Op{memberOp("forged", hlcAt(time.Now(), int(seq)), 99)}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newVoidClub(t, acl.RoleBoard)
			c.write("cc") // what the snapshot hides
			real := [][]byte{c.w.take(c.path(1)), c.w.take(c.path(2))}
			var prev *string
			for seq := 1; seq <= 2; seq++ {
				raw := forge(c, uint64(seq), prev)
				c.mem.Put(c.path(seq), raw)
				prev = ptrTo(wire.Hash(raw))
			}
			b := c.sealed(c.r, map[string]segment.Frontier{c.w.dev.ID: {Seq: 2, Hash: prev}})
			for range 2 {
				c.a.wantCheck(b, snapOpen, nil, nil)
			}
			if got := c.a.verdicts(); got != "" {
				t.Errorf("stored %q", got)
			}
			c.mem.Put(c.path(1), real[0])
			c.mem.Put(c.path(2), real[1])
			c.a.restart()
			c.a.wantCheck(b, snapOpen, nil, []uint64{2})
		})
	}
}

// forkClub is a club in which a and r have w's three segments. fork is another segment 2
// of w, and good the one that counts. r has written a segment since that a does not have.
// names are the positions of both streams, with the fork for w.
func forkClub(t *testing.T) (c *voidClub, fork, good []byte, names map[string]segment.Frontier) {
	t.Helper()
	c = newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	syncAll(c.a, c.r)
	c.r.member(50, "Of", "Another")
	c.r.sync()
	fork = c.w.craft(craft{scope: core, seq: 2, prev: &c.hashes[0], ops: []op.Op{memberOp("forked", hlcAt(time.Now(), 9), 99)}})
	good = c.w.take(c.path(2))
	c.mem.Put(c.path(2), good)
	names = c.r.frontiers(core)
	names[c.w.dev.ID] = segment.Frontier{Seq: 2, Hash: ptrTo(wire.Hash(fork))}
	return c, fork, good, names
}

// removeW lets a remove w, whose stream then ends at segment 3.
func (c *voidClub) removeW() {
	c.t.Helper()
	if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, nil); err != nil {
		c.t.Fatal(err)
	}
	c.a.refresh()
}

// After the removal of a device the segments of its stream that do not count any more are
// dropped from what was found, and only these. The result is then kept: it is not read
// again on every call.
func TestCompletenessAfterARemovalKeepsTheRest(t *testing.T) {
	t.Parallel()
	t.Run("another stream lacks a change too", func(t *testing.T) {
		t.Parallel()
		c, fork, good, names := forkClub(t)
		b := c.sealed(c.a, names)
		c.mem.Put(c.path(2), fork)
		if got := c.a.complete(b); got.verdict != snapLacking || len(got.changed) != 2 {
			t.Fatalf("before the removal: %+v", got)
		}
		c.mem.Put(c.path(2), good)
		c.removeW()
		removeAll(t, c.mem, c.r.dev.ID, 1, 1)
		for range 2 {
			got := c.a.complete(b)
			if got.verdict != snapLacking || !got.gap || len(got.changed) != 1 || got.changed[0].device != c.r.dev.ID {
				t.Errorf("after the removal: %+v", got)
			}
			if _, gone := c.a.completed(b, got); gone == nil || gone.device != c.r.dev.ID {
				t.Errorf("used without the segment that changed it: %v", gone)
			}
		}
	})
	t.Run("nothing else found", func(t *testing.T) {
		t.Parallel()
		c, fork, good, names := forkClub(t)
		b := c.sealed(c.a, names)
		c.mem.Put(c.path(2), fork)
		removeAll(t, c.mem, c.r.dev.ID, 1, 1)
		if got := c.a.complete(b); got.verdict != snapLacking || !got.gap || len(got.changed) != 1 {
			t.Fatalf("before the removal: %+v", got)
		}
		c.mem.Put(c.path(2), good)
		c.removeW()
		c.a.wantCheck(b, snapOpen, nil, []uint64{1})
		for range 2 {
			if n := c.a.countSegments(func() { c.a.wantCheck(b, snapOpen, nil, []uint64{1}) }); n != 0 {
				t.Errorf("%d segments read again", n)
			}
		}
		// Nor after a later version of the access list that removes nobody.
		if _, err := c.a.club.ChangeRole(ctx, c.a.dev.ID, acl.RoleBoard); err != nil {
			t.Fatal(err)
		}
		if n := c.a.countSegments(func() { c.a.wantCheck(b, snapOpen, nil, []uint64{1}) }); n != 0 {
			t.Errorf("%d segments read under the next version", n)
		}
	})
}

// That the stream of a removed device leads to its cutoff is found out once.
func TestCompletenessReadsToTheCutoffOnce(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	b := c.sealed(c.r, c.at(1)) // r has none of them yet
	c.a.sync()
	c.a.wantCheck(b, snapLacking, []uint64{1}, nil)
	c.removeW()
	check := func(want int) {
		t.Helper()
		if n := c.a.countSegments(func() { c.a.wantCheck(b, snapLacking, []uint64{1}, nil) }); n != want {
			t.Errorf("%d segments read, want %d", n, want)
		}
	}
	// Without the file at the cutoff nobody can tell, and the snapshot is not used.
	putBack := removeAll(t, c.mem, c.w.dev.ID, 3, 3)
	check(1)
	check(0)
	if _, gone := c.a.completed(b, c.a.complete(b)); gone == nil || gone.seq != 3 {
		t.Errorf("used although nothing ties it to the cutoff: %v", gone)
	}
	putBack()
	check(3) // the file that arrived, and then from the cutoff down to segment 2
	check(0)
	c.a.restart()
	check(0)
	found := c.a.complete(b)
	if n := c.a.countSegments(func() {
		if _, gone := c.a.completed(b, found); gone != nil {
			t.Errorf("segment %+v missing", *gone)
		}
	}); n != 1 {
		t.Errorf("%d segments read for the completed state, want the one it lacks", n)
	}
}

// Another file at the place of an own segment is read once as well. The own segment may
// come back from the files that wait for upload.
func TestCompletenessReplacedOwnFile(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	b := a.writeSnapshot(core, 1, nil)
	path := layout.SegmentPath(a.dev.ID, core, 2)
	raw := a.take(path)
	a.put(path, []byte("another file"))
	a.wantCheck(b, snapOpen, nil, []uint64{2})
	for i, want := range []int{1, 0, 0} {
		if n := a.countSegments(func() { a.wantCheck(b, snapOpen, nil, []uint64{2}) }); n != want {
			t.Errorf("call %d: %d segments read, want %d", i+2, n, want)
		}
	}
	a.exec(`INSERT INTO sync_uploads (path, data) VALUES (?, ?)`, path, raw)
	a.wantCheck(b, snapComplete, nil, nil)
}

// Changes are not all kept in memory: beyond a limit they are read again one by one when
// they are applied, with the same results.
func TestCompletenessOfAStreamTooLargeForMemory(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	a.eng.keepBytes = 1
	first := a.writeSnapshot(core, 1, nil)
	if n := a.countSegments(func() { a.wantCheck(first, snapComplete, nil, nil) }); n != 6 {
		t.Errorf("%d segments read, want each of the three twice", n)
	}
	a.member(4, "Lempel", "Muster")
	a.sync()
	a.member(5, "Bolte", "Muster")
	a.sync()
	later := a.writeSnapshot(core, 2, nil)
	lacks := a.writeSnapshot(core, 3, func(s *replica.Snapshot) {
		s.Rows = slices.DeleteFunc(s.Rows, func(r replica.Row) bool { return r.T == "members" && r.Cells["first_name"].V == "Max" })
	})
	// Also by the shorter way, without the old segments.
	putBack := removeAll(t, a.tr.(*transport.Memory), a.dev.ID, 1, 3)
	if n := a.countSegments(func() { a.wantCheck(later, snapComplete, nil, nil) }); n != 4 {
		t.Errorf("%d segments read, want each of the two twice", n)
	}
	putBack()
	c := a.wantCheck(lacks, snapLacking, []uint64{2}, nil)
	if _, gone := a.completed(lacks, c); gone != nil {
		t.Errorf("segment %+v missing", *gone)
	}
}

// laterRead is a folder in which every read of the file at path after the first returns
// raw and err instead.
type laterRead struct {
	transport.Transport
	path string
	read bool
	raw  []byte
	err  error
}

func (f *laterRead) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == f.path && f.read {
		return f.raw, f.err
	}
	f.read = f.read || path == f.path
	return f.Transport.GetLimited(ctx, path, limit)
}

// What is no longer there when a segment is read the second time is missing. Nothing is
// stored if it cannot be read then.
func TestCompletenessSecondRead(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		raw    []byte
		err    error
		stored string
	}{
		"gone":       {err: transport.ErrNotExist, stored: "lacking 1 1"},
		"unreadable": {err: errors.New("not readable now")},
		"exchanged":  {raw: []byte("another file"), stored: "lacking 1 1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := replayClub(t)
			b := a.writeSnapshot(core, 1, func(s *replica.Snapshot) {
				s.Rows = slices.DeleteFunc(s.Rows, func(r replica.Row) bool { return r.T == "members" && r.Cells["first_name"].V == "Moritz" })
			})
			a.eng.keepBytes = 1
			a.eng.Tr = &laterRead{Transport: a.tr, path: layout.SegmentPath(a.dev.ID, core, 2), raw: tc.raw, err: tc.err}
			a.wantCheck(b, snapLacking, []uint64{3}, []uint64{2})
			if got := a.verdicts(); got != tc.stored {
				t.Errorf("stored %q, want %q", got, tc.stored)
			}
		})
	}
}

// The limit counts the changes as they are in memory and not the files, which may be
// compressed to a fraction of that.
func TestCompletenessLimitCountsUncompressed(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	const text = 100_000
	files := 0
	for seq := 1; seq <= 2; seq++ {
		o := memberOp("m1", fmt.Sprintf("0000019a1b2c-%04x", seq), 1)
		o.Set["comment"] = strings.Repeat("a", text)
		cr := craft{scope: core, seq: uint64(seq), ops: []op.Op{o}}
		if seq > 1 {
			cr.prev = &c.hashes[seq-2]
		}
		raw := c.w.craft(cr)
		files += len(raw)
		c.mem.Put(c.path(seq), raw)
		c.hashes = append(c.hashes, wire.Hash(raw))
	}
	b := c.sealed(c.r, c.at(2))
	// Room for both files, and for the changes of one.
	c.a.eng.keepBytes = text + text/2
	if files > c.a.eng.keepBytes/10 {
		t.Fatalf("the files have %d bytes", files)
	}
	if n := c.a.countSegments(func() { c.a.wantCheck(b, snapLacking, []uint64{2}, nil) }); n != 3 {
		t.Errorf("%d segments read, want the second one twice", n)
	}
}

// The author of a snapshot can name a made-up position in the stream of a removed device
// that is not the one leading to its cutoff. Nothing of the stream counts then, and since
// the real segments may hold changes the snapshot lacks, it is never complete.
func TestCompletenessMadeUpPositionOfARemovedDevice(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	syncAll(c.a, c.r)
	c.removeW()
	madeUp := ptrTo(wire.Hash([]byte("made up")))
	b := c.sealed(c.r, map[string]segment.Frontier{c.w.dev.ID: {Seq: 2, Hash: madeUp}})
	removeAll(t, c.mem, c.w.dev.ID, 2, 2)
	c.a.wantCheck(b, snapOpen, nil, nil)
	if n := c.a.countSegments(func() { c.a.wantCheck(b, snapOpen, nil, nil) }); n != 0 {
		t.Errorf("%d segments read again", n)
	}
	if got := c.a.verdicts(); got != "" {
		t.Errorf("stored %q", got)
	}

	// With a change of another stream it lacks that one, and maybe more.
	c.r.member(50, "Of", "Another")
	c.r.sync()
	names := c.r.frontiers(core)
	names[c.w.dev.ID] = segment.Frontier{Seq: 2, Hash: madeUp}
	if got := c.a.wantCheck(c.sealed(c.a, names), snapLacking, []uint64{1}, nil); !got.gap {
		t.Error("no gap")
	}
}
