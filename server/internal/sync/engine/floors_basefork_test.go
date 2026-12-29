package engine

import (
	"crypto/sha256"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file check the row "The segment right after the pinned
// snapshot's frontier names in prev another hash than the header" of ADR
// 0005 section 7: the admin x wrote the pinned snapshot c with a's stream at
// seq 3; a's segment 4 in the folder names another predecessor than c's
// header, and the floor of a's stream (the pinning admin's position) lies
// beyond c's frontier.

// baseForkClub sets up a (three segments of members.core), the admin x, the
// snapshot c written by x with a's stream at seq 3, and j pinning c. fork is
// a's segment 4 naming segment 2 as its predecessor, signed by signer (a for
// a real fork); it is put into the folder after j was admitted. The floor of
// a's stream is seq 4 with fork's hash when beyond is set, and c's frontier
// otherwise.
func baseForkClub(t *testing.T, beyond bool, signer func(a, x *node) *node) (a, x, j *node, c *base, fork []byte) {
	t.Helper()
	a, j = pinnedClub(t)
	x = newNode(t, "x", a.tr)
	a.admit(x, acl.RoleBoard)
	syncAll(a, x)
	if seq := x.frontiers(db.ScopeMembersCore)[a.dev.ID].Seq; seq != 3 {
		t.Fatalf("a's stream at %d on x, want 3", seq)
	}
	c = x.writeSnapshot(db.ScopeMembersCore, 1, nil)
	prev := segmentFloor(t, a, 2).Hash
	p := wire.FormatHash(*prev)
	fork = a.craft(craft{scope: db.ScopeMembersCore, seq: 4, prev: &p, signer: signer(a, x),
		ops: []op.Op{memberOp("fork-4", hlcAt(time.Now(), 9), 44)}})
	fl := floors(t, c.hdr.Streams)
	if beyond {
		sum := sha256.Sum256(fork)
		fl[a.dev.ID] = checkpoint.Floor{Seq: 4, Hash: &sum}
	}
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, fl))
	a.tr.(*transport.Memory).Put(layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 4), fork)
	return a, x, j, c, fork
}

func signedByA(a, _ *node) *node { return a }

// A segment signed by a at seq 4 that does not chain to the pinned header:
// a's stream is quarantined from seq 4 at once, the security warning names
// the snapshot author x, and members.core stays incomplete while its data
// is shown. The finding is stored: every sync warns again, also once the
// file is gone, and the floor is never reached.
func TestBasePrevForkAfterPinnedSnapshot(t *testing.T) {
	t.Parallel()
	a, x, j, c, _ := baseForkClub(t, true, signedByA)
	rep := j.sync()
	want := []BaseFork{{Scope: db.ScopeMembersCore, Device: a.dev.ID, Seq: 4, Author: x.dev.ID}}
	if !slices.Equal(rep.BaseForks, want) {
		t.Errorf("base forks %+v, want %+v", rep.BaseForks, want)
	}
	if len(rep.FloorForks) != 0 {
		t.Errorf("floor forks %+v", rep.FloorForks)
	}
	if !slices.Equal(rep.Incomplete, []db.Scope{db.ScopeMembersCore}) {
		t.Errorf("incomplete %v, want members.core", rep.Incomplete)
	}
	if base := j.coreBase(); base != c.path {
		t.Errorf("members.core started from %q, want %q", base, c.path)
	}
	if st, seq := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusQuarantined || seq != 3 {
		t.Errorf("stream of a: %s at %d, want quarantined at 3", st, seq)
	}
	if n := j.count(`SELECT COUNT(*) FROM members`); n != 3 {
		t.Errorf("%d members shown, want 3", n)
	}
	wantFloor(t, j, a.dev.ID, 4, false)

	if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 4)); err != nil {
		t.Fatal(err)
	}
	j.attach(j.club) // restart
	rep = j.sync()
	if !slices.Equal(rep.BaseForks, want) {
		t.Errorf("base forks on the next sync %+v, want %+v", rep.BaseForks, want)
	}
	if !slices.Equal(rep.Incomplete, []db.Scope{db.ScopeMembersCore}) {
		t.Errorf("incomplete %v on the next sync", rep.Incomplete)
	}
	// Neither the stream position nor rule 2 reaches a floor with the finding.
	j.exec(`UPDATE sync_streams SET seq = 4, hash = (SELECT hash FROM sync_checkpoint_floors WHERE device_id = ?), status = ?
		WHERE device_id = ? AND scope = ?`, a.dev.ID, StatusOK, a.dev.ID, db.ScopeMembersCore)
	j.exec(`UPDATE sync_checkpoint_floors SET base_seq = 5`)
	if rep := j.sync(); !slices.Equal(rep.BaseForks, want) {
		t.Errorf("base forks %+v, want the stored one", rep.BaseForks)
	}
	wantFloor(t, j, a.dev.ID, 4, false)
}

// The honest case of the same setup: a writes segment 4 the usual way after
// x wrote the pinned snapshot c, and the floor is that segment. It chains to
// c's header, so there is no finding: the stream is ok at 4, the floor is
// reached and members.core is complete. This also guards the hash format:
// the header frontier compared with prev must match what a segment names.
func TestBasePrevForkHonestSegmentAfterPinnedSnapshot(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	x := newNode(t, "x", a.tr)
	a.admit(x, acl.RoleBoard)
	syncAll(a, x)
	c := x.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.member(4, "Lempel", "Muster")
	a.sync()
	if seq := a.frontiers(db.ScopeMembersCore)[a.dev.ID].Seq; seq != 4 {
		t.Fatalf("a's stream at %d, want 4", seq)
	}
	fl := floors(t, c.hdr.Streams)
	fl[a.dev.ID] = segmentFloor(t, a, 4)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, fl))
	rep := j.sync()
	if len(rep.BaseForks) != 0 || len(rep.FloorForks) != 0 {
		t.Errorf("base forks %+v, floor forks %+v", rep.BaseForks, rep.FloorForks)
	}
	if len(rep.Incomplete) != 0 {
		t.Errorf("incomplete %v", rep.Incomplete)
	}
	if base := j.coreBase(); base != c.path {
		t.Errorf("members.core started from %q, want %q", base, c.path)
	}
	if st, seq := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 4 {
		t.Errorf("stream of a: %s at %d, want ok at 4", st, seq)
	}
	if n := j.count(`SELECT COUNT(*) FROM members`); n != 4 {
		t.Errorf("%d members, want 4", n)
	}
	wantFloor(t, j, a.dev.ID, 4, true)
	if n := j.count(`SELECT COUNT(*) FROM sync_checkpoint_floors WHERE base_fork_seq IS NOT NULL`); n != 0 {
		t.Errorf("%d base forks stored", n)
	}
}

// No warning that a folder writer could cause or that blames the snapshot
// author for the stream's device alone: a file at seq 4 not signed by a,
// and a fork while the floor is c's own frontier (the pinning admin was not
// beyond the header), take the usual way of §13.2 (retried, then
// quarantined) without a base fork.
func TestBasePrevForkOnlySignedBeyondHeader(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		beyond bool
		signer func(a, x *node) *node
	}{
		"not signed by a":       {true, func(_, x *node) *node { return x }},
		"floor at the frontier": {false, signedByA},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, j, _, _ := baseForkClub(t, tc.beyond, tc.signer)
			rep := j.sync()
			if len(rep.BaseForks) != 0 || len(rep.FloorForks) != 0 {
				t.Errorf("base forks %+v, floor forks %+v", rep.BaseForks, rep.FloorForks)
			}
			if st, seq := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusWaiting || seq != 3 {
				t.Errorf("stream of a: %s at %d, want waiting at 3", st, seq)
			}
			if n := j.count(`SELECT COUNT(*) FROM sync_checkpoint_floors WHERE base_fork_seq IS NOT NULL`); n != 0 {
				t.Errorf("%d base forks stored", n)
			}
		})
	}
}

// A floor lowered to a cutoff below the finding drops it; a floor that
// changes and still lies at or beyond it keeps it.
func TestBasePrevForkFloorChanges(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		seq, fork int
		kept      bool
	}{
		"lowered below": {6, 5, false},
		"still beyond":  {6, 4, true},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, j, _, _ := baseForkClub(t, true, signedByA)
			j.sync()
			j.exec(`UPDATE sync_checkpoint_floors SET seq = ?, base_fork_seq = ? WHERE device_id = ?`, tc.seq, tc.fork, a.dev.ID)
			j.refresh()
			cp, err := j.club.PinnedCheckpoint(ctx)
			if err != nil {
				t.Fatal(err)
			}
			// syncFloors sets the floor to seq 4 from the checkpoint: the row
			// changes from tc.seq to 4, below a finding at tc.fork 5.
			if err := j.eng.syncFloors(ctx, j.club.Head(), cp); err != nil {
				t.Fatal(err)
			}
			n := j.count(`SELECT COUNT(*) FROM sync_checkpoint_floors WHERE base_fork_seq IS NOT NULL`)
			if (n == 1) != tc.kept {
				t.Errorf("%d base forks after the floor changed, kept %v", n, tc.kept)
			}
		})
	}
}

// Only the pinned snapshot as base names an author: a replacement, kind
// "streams" and a device without a pinned checkpoint take the usual way.
func TestPinnedBaseAuthor(t *testing.T) {
	t.Parallel()
	a, j, _ := replacementClub(t)
	r := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
	wantStarted(t, j, j.sync(), r.path)
	cp, err := j.club.PinnedCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if author, err := j.eng.pinnedBaseAuthor(ctx, cp, db.ScopeMembersCore); err != nil || author != "" {
		t.Errorf("author of a replacement base %q, %v", author, err)
	}
	if author, err := j.eng.pinnedBaseAuthor(ctx, nil, db.ScopeMembersCore); err != nil || author != "" {
		t.Errorf("author without a checkpoint %q, %v", author, err)
	}
	b, k := pinnedClub(t)
	b.admitPinned(k, acl.RoleBoard, streamsFloor(b, segmentFloor(t, b, 3)))
	k.sync()
	cp, err = k.club.PinnedCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if author, err := k.eng.pinnedBaseAuthor(ctx, cp, db.ScopeMembersCore); err != nil || author != "" {
		t.Errorf("author of kind streams %q, %v", author, err)
	}
}

// Storing the finding is part of the sync: if it fails, the sync fails and
// the stream is not quarantined without it; the next sync does both.
func TestBasePrevForkWriteError(t *testing.T) {
	t.Parallel()
	a, x, j, _, _ := baseForkClub(t, true, signedByA)
	j.sync()
	j.exec(`UPDATE sync_streams SET status = ?, failures = 0, detail = '' WHERE device_id = ? AND scope = ?`, StatusOK, a.dev.ID, db.ScopeMembersCore)
	j.exec(`UPDATE sync_checkpoint_floors SET base_fork_seq = NULL, base_fork_author = NULL`)
	// Only the write of the finding fails: every other update of the floors
	// still goes through, so the error can only come from baseForked.
	j.exec(`CREATE TRIGGER floors_kept BEFORE UPDATE ON sync_checkpoint_floors
		WHEN NEW.base_fork_seq IS NOT NULL BEGIN SELECT RAISE(ABORT, 'base fork kept'); END`)
	j.refresh()
	if _, err := j.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "base fork kept") {
		t.Fatalf("sync error %v, want the failed write of the base fork", err)
	}
	if st, _ := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusOK {
		t.Errorf("stream of a: %s, want unchanged", st)
	}
	j.exec(`DROP TRIGGER floors_kept`)
	want := []BaseFork{{Scope: db.ScopeMembersCore, Device: a.dev.ID, Seq: 4, Author: x.dev.ID}}
	if rep := j.sync(); !slices.Equal(rep.BaseForks, want) {
		t.Errorf("base forks %+v, want %+v", rep.BaseForks, want)
	}
	if st, _ := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusQuarantined {
		t.Errorf("stream of a: %s, want quarantined", st)
	}
}
