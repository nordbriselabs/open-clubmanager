package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// manyRows is more rows of one table than the uniqueness check could take at
// once (16,382) before #531.
const manyRows = 16384

// writeManyRoles writes manyRows roles on n as changes of its own that are not
// sent yet: rows, field clocks and outbox. The last role has the name of the
// first, which is not flagged yet. The rows are small enough for one segment.
func (n *node) writeManyRoles() {
	n.t.Helper()
	tx, err := n.conn.BeginTx(ctx, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	defer tx.Rollback()
	epoch := n.club.Head().ClockEpochs[db.ScopeMembersCore]
	now := time.Now()
	a := replica.NewApplier(ctx, tx)
	var last string
	for i := 1; i <= manyRows; i++ {
		last = hlcAt(now, i)
		o := op.Op{T: "roles", PK: map[string]any{"id": fmt.Sprintf("r%05d", i)}, HLC: last,
			Set: map[string]any{"name": fmt.Sprintf("n%d", i%(manyRows-1)), "created_at": "2027-01-01T00:00:00.000Z"}}
		if res, err := a.Apply(replica.FromOp(o, epoch, n.dev.ID)); err != nil || res.Pending != "" {
			n.t.Fatalf("role %d: %+v, %v", i, res, err)
		}
		raw, err := json.Marshal(o)
		if err != nil {
			n.t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO sync_outbox (scope, hlc, clock_epoch, op) VALUES (?, ?, ?, ?)`,
			db.ScopeMembersCore, last, epoch, string(raw)); err != nil {
			n.t.Fatal(err)
		}
	}
	if _, err := tx.Exec(`UPDATE sync_device SET hlc = ? WHERE id = 1`, last); err != nil {
		n.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		n.t.Fatal(err)
	}
}

// wantManyRoles checks that n holds all roles and flagged only the last one.
func (n *node) wantManyRoles() {
	n.t.Helper()
	if got := n.count(`SELECT COUNT(*) FROM roles`); got != manyRows {
		n.t.Errorf("%s: %d roles, want %d", n.name, got, manyRows)
	}
	conflicts, err := n.store.ListConflicts(ctx)
	if err != nil {
		n.t.Fatal(err)
	}
	key := func(i int) string { return op.EncodePK(map[string]any{"id": fmt.Sprintf("r%05d", i)}) }
	if len(conflicts) != 1 || conflicts[0].PK != key(manyRows) || conflicts[0].KeptPK != key(1) {
		n.t.Errorf("%s: %d conflicts, want only the last role flagged for the first", n.name, len(conflicts))
	}
}

// More rows of one table than fit into the parameters of one query do not
// stop the sync, whether they arrive in one segment, in a snapshot, or are
// applied again by a rebuild (#531).
func TestManyRowsOfOneTable(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	b, w := newNode(t, "b", a.tr), newNode(t, "w", a.tr)
	a.admit(b, acl.RoleBoard)
	a.admit(w, acl.RoleBoard)
	syncAll(a, b, w)

	// Rebuild: w applied a member of b that a never saw, so revoking b sends w
	// back to a snapshot without the roles, and w applies its own changes to it
	// at once. They are written to one segment just before.
	b.member(4, "Beyond", "Cutoff")
	b.sync()
	w.sync()
	revoke(t, a, b)
	w.writeManyRoles()
	_, before := w.stream(w.dev.ID, db.ScopeMembersCore)
	if rep := w.sync(); !slices.Contains(rep.Rebuilt, db.ScopeMembersCore) {
		t.Fatalf("rebuilt %v, want members.core", rep.Rebuilt)
	}
	if _, seq := w.stream(w.dev.ID, db.ScopeMembersCore); seq != before+1 {
		t.Fatalf("roles written to segments %d to %d, want one segment", before+1, seq)
	}
	if n := w.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Cutoff'`); n != 0 {
		t.Errorf("b's member beyond the cutoff kept")
	}
	w.wantManyRoles()

	// One segment.
	a.sync()
	a.wantManyRoles()

	// Snapshot. It must not cover b's segment beyond the cutoff.
	streams := a.frontiers(db.ScopeMembersCore)
	delete(streams, b.dev.ID)
	c := a.writeSnapshotAt(db.ScopeMembersCore, 1, nil, streams)
	j := newNode(t, "j", a.tr)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	wantStarted(t, j, j.sync(), c.path)
	j.wantManyRoles()
}
