package engine

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// What a device read itself and named in an approval is compared with the snapshots of
// others also if its present position in the stream only comes from the snapshot it
// started from since (§8.4, "Floors of earlier approvals").

// startsAgainFrom rebuilds members.core of n from the snapshot at path as an app version from
// before #998 did, which did not check it against its own segments. The others in the folder
// are gone then.
func (n *node) startsAgainFrom(path string) {
	n.t.Helper()
	defer n.eng.withKeys()()
	files, err := n.eng.snapshotFiles(ctx, core)
	if err != nil {
		n.t.Fatal(err)
	}
	for _, f := range files {
		if f.path != path {
			mustDelete(n.t, n.tr.(*transport.Memory), f.path)
		}
	}
	chain := n.club.Chain()
	head := chain[len(chain)-1]
	b := n.validSnapshot(path)
	need, err := n.eng.rebuildNeed(ctx, head, core, checkpoint.Scope{})
	if err != nil {
		n.t.Fatal(err)
	}
	segs, err := n.eng.scopeSegments(ctx, core)
	if err != nil {
		n.t.Fatal(err)
	}
	gap, v, err := n.eng.bridge(ctx, chain, core, b.hdr.Streams, segs, need)
	if err != nil || v != gapClosed {
		n.t.Fatalf("%s does not reach the positions: %v, %v", path, v, err)
	}
	b.need, b.gap = need, gap
	if err := n.eng.inTx(ctx, func(tx *sql.Tx) error {
		_, err := n.eng.rebuildFromBases(ctx, tx, head, []db.Scope{core}, map[db.Scope]*base{core: b})
		return err
	}); err != nil || n.coreBase() != path {
		n.t.Fatalf("rebuilt: %v, from %s, want %s", err, n.coreBase(), path)
	}
}

// wantConflictBy checks that an approval by n fails with the warning naming author.
func (n *node) wantConflictBy(author *node) {
	n.t.Helper()
	sc, err := n.startOf(core, n.club.Chain())
	var nr *ScopeNotReadyError
	if !errors.Is(err, ErrSnapshotConflict) || !errors.As(err, &nr) || nr.Author != author.dev.ID {
		n.t.Fatalf("start %+v, %v, want a conflict by %s", sc, err, author.name)
	}
}

// b signed two different segments 2. x read one and named it, went back to a backup and
// started again from the snapshot of a, which honestly read the other one. x cannot tell
// that from a made-up hash, so the warning names a. It ends as §8.4 says.
func TestApproveConflictAfterFork(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"author removed", "stream removed", "stream read again", "own snapshot"} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			a, _ := pinnedClub(t)
			mem := a.tr.(*transport.Memory)
			x, b := newNode(t, "x", mem), newNode(t, "b", mem)
			a.admit(x, acl.RoleBoard)
			a.admit(b, acl.RoleBoard)
			syncAll(a, x, b)
			b.member(4, "First", "Of B")
			syncAll(b, a, x)
			backup, older := x.backupOf(), b.backupOf()

			b.member(5, "Second", "Read by X")
			b.sync()
			x.sync()
			wantIssued(t, x.approves(mem).Scopes[core], b.dev.ID, segmentFloor(t, b, 2))
			second := layout.SegmentPath(b.dev.ID, core, 2)
			mustDelete(t, mem, second)
			b.useCopyOf(older)
			b.member(6, "Other", "Read by A")
			syncAll(b, a)
			path := a.writeSnapshotHLC(core, hlcAt(time.Now().Add(time.Second), 0), nil, a.frontiers(core)).path
			mustDelete(t, mem, second)

			x.mustRestore(backup)
			x.refresh()
			x.startsAgainFrom(path)
			x.sync()
			x.wantConflictBy(a)
			switch way {
			case "author removed":
				x.revokes(a)
			case "stream removed":
				x.revokes(b)
			case "stream read again":
				b.member(7, "Third", "Of B")
				b.sync()
				x.sync()
				if _, seq := x.stream(b.dev.ID, core); seq != 3 {
					t.Fatalf("x holds b's stream at %d, want 3", seq)
				}
			case "own snapshot":
				x.writeSnapshotHLC(core, hlcAt(time.Now().Add(time.Minute), 0), nil, a.validSnapshot(path).hdr.Streams)
			}
			x.approves(mem)
		})
	}
}

// The start snapshot may reach further in the stream than what the device read itself.
// A later snapshot with another hash there is still a conflict.
func TestApproveConflictBehindStart(t *testing.T) {
	t.Parallel()
	a, x, b, _, _ := cutoffClub(t)
	mem := a.tr.(*transport.Memory)
	backup := x.backupOf()
	x.sync()
	x.approves(mem)
	fr := a.frontiers(core)
	mustDelete(t, mem, layout.SegmentPath(b.dev.ID, core, 2))
	a.refresh()
	at := func(after time.Duration, seq uint64) string {
		hash := wire.Hash([]byte("made up"))
		fr[b.dev.ID] = segment.Frontier{Seq: seq, Hash: &hash}
		path, _ := a.sealSnapshot(core, hlcAt(time.Now().Add(after), 0), nil, fr)
		return path
	}
	start := at(time.Second, 3)
	x.mustRestore(backup)
	x.refresh()
	x.startsAgainFrom(start)
	x.sync()
	at(time.Minute, 2)
	x.wantConflictBy(a)
	// The cutoff lies at x's present position, beyond the one in question.
	x.revokes(b)
	x.wantConflictBy(a)
	x.revokes(a)
	x.approves(mem)
}
