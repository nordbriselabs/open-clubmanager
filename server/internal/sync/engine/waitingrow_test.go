package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file cover a device that joins from a snapshot of
// members.bank while the segment with the member is still on its way: the
// mandate waits without a clock for created_at (§15.1).

const bankScope = db.ScopeMembersBank

// waitingClub is a club of a, and j that has just joined. The segment held with
// the first member is not in the folder, so that member's mandate waits on j. A
// second mandate, written after the snapshot, makes members.bank due on j.
type waitingClub struct {
	mem      *transport.Memory
	a, j     *node
	m1, m2   string
	heldPath string
	held     []byte
}

func newWaitingClub(t *testing.T) *waitingClub {
	t.Helper()
	mem := transport.NewMemory()
	c := &waitingClub{mem: mem, a: newNode(t, "a", mem), j: newNode(t, "j", mem)}
	a, j := c.a, c.j
	a.create()
	a.sync()
	c.m1 = a.member(1, "Erika", "Muster").ID
	if err := a.store.SetMandateReference(ctx, c.m1, ptrTo("MANDAT-1")); err != nil {
		t.Fatal(err)
	}
	// Only the snapshot of members.bank remains: j reads the member from its
	// segment.
	mustDelete(t, mem, a.periodicNow())
	a.eng.SnapshotAge = 0
	snaps := a.periodicOf(bankScope, a.dev.ID)
	if len(snaps) != 1 {
		t.Fatalf("snapshots of members.bank: %v", snaps)
	}
	safety := a.request(j, acl.RoleBoard)
	if _, err := a.eng.Approve(ctx, j.dev.ID, safety); err != nil {
		t.Fatal(err)
	}
	a.finish(j)
	c.heldPath = layout.SegmentPath(a.dev.ID, core, 1)
	var err error
	if c.held, err = mem.Get(ctx, c.heldPath); err != nil {
		t.Fatal(err)
	}
	mustDelete(t, mem, c.heldPath)

	rep := j.sync()
	if slices.Contains(rep.Incomplete, bankScope) || !slices.Contains(rep.Incomplete, core) {
		t.Fatalf("incomplete %v, want members.core and not members.bank", rep.Incomplete)
	}
	if base := j.bankBase(); base != snaps[0] {
		t.Fatalf("members.bank started from %q, want %q", base, snaps[0])
	}
	if n := j.count(waitingMandate, c.m1); n != 1 {
		t.Fatalf("%d waiting changes of the mandate, want 1", n)
	}

	c.m2 = a.member(2, "Max", "Muster").ID
	if err := a.store.SetMandateReference(ctx, c.m2, ptrTo("MANDAT-2")); err != nil {
		t.Fatal(err)
	}
	a.sync()
	j.eng.SnapshotAge = time.Nanosecond
	return c
}

const waitingMandate = `SELECT COUNT(*) FROM sync_pending WHERE scope = 'members.bank' AND json_extract(op, '$.pk.member_id') = ?`

func mustDelete(t *testing.T, mem *transport.Memory, path string) {
	t.Helper()
	if err := mem.Delete(ctx, path); err != nil {
		t.Fatal(err)
	}
}

func (n *node) bankBase() string {
	n.t.Helper()
	return n.text(`SELECT COALESCE(MAX(snapshot), '') FROM sync_scopes WHERE scope = 'members.bank'`)
}

// arrive brings the missing segment and checks that every node has both
// mandates as a wrote them. Only created_at without a clock may differ.
func (c *waitingClub) arrive(nodes ...*node) {
	t := c.a.t
	t.Helper()
	c.mem.Put(c.heldPath, c.held)
	const localTime = `UPDATE member_sepa_mandates SET created_at = '2026-01-01T00:00:00.000Z'`
	c.a.exec(localTime)
	for _, n := range nodes {
		n.sync()
		if left := n.count(`SELECT COUNT(*) FROM sync_pending`); left != 0 {
			t.Errorf("%s: %d changes still wait", n.name, left)
		}
		if empty := n.count(`SELECT COUNT(*) FROM member_sepa_mandates WHERE created_at = ''`); empty != 0 {
			t.Errorf("%s: %d mandates without created_at", n.name, empty)
		}
		n.exec(localTime)
		if want, got := c.a.state(bankScope), n.state(bankScope); got != want {
			t.Errorf("%s: members.bank\n%s\nwant\n%s", n.name, got, want)
		}
	}
}

// The periodic snapshot of a device with a waiting row is valid, and another
// device joins from it.
func TestPeriodicSnapshotWithWaitingRow(t *testing.T) {
	t.Parallel()
	c := newWaitingClub(t)
	if rep := c.j.sync(); !slices.Equal(rep.Snapshots, []db.Scope{bankScope}) {
		t.Fatalf("snapshots %v, want members.bank", rep.Snapshots)
	}
	snaps := c.j.periodicOf(bankScope, c.j.dev.ID)
	if len(snaps) != 1 {
		t.Fatalf("snapshots of j: %v", snaps)
	}
	if b := c.a.validSnapshot(snaps[0]); len(b.state.Pending) != 2 {
		t.Errorf("%d waiting changes in the snapshot, want 2", len(b.state.Pending))
	}
	// It counts: the scope is not due again.
	if rep := c.j.sync(); len(rep.Snapshots) != 0 {
		t.Errorf("another snapshot: %v", rep.Snapshots)
	}

	k := newNode(t, "k", c.mem)
	safety := c.a.request(k, acl.RoleBoard)
	if _, err := c.a.eng.Approve(ctx, k.dev.ID, safety); err != nil {
		t.Fatal(err)
	}
	c.a.finish(k)
	rep := k.sync()
	if len(rep.Starts) != 0 {
		t.Errorf("starts %+v", rep.Starts)
	}
	if base := k.bankBase(); base != snaps[0] {
		t.Errorf("members.bank of k started from %q, want %q", base, snaps[0])
	}
	c.arrive(c.j, k)
}

// While a change with a value without a clock waits, the device writes no
// snapshot of the scope, keeps the change and goes on syncing.
func TestNoSnapshotWithWaitingValueWithoutClock(t *testing.T) {
	const zero = `json('{"e":0,"h":"","d":""}')`
	for name, edit := range map[string]string{
		"no default": `json_set(op, '$.clocks.mandate_reference', ` + zero + `)`,
		// As an app version before this check stored the row.
		"stored before the update": `json_set(op, '$.set.created_at', '2026-01-01T00:00:00.000Z', '$.clocks.created_at', ` + zero + `)`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newWaitingClub(t)
			j := c.j
			j.exec(`UPDATE sync_pending SET op = `+edit+` WHERE json_extract(op, '$.pk.member_id') = ?`, c.m1)
			const entry = `SELECT op FROM sync_pending WHERE json_extract(op, '$.pk.member_id') = '`
			before := j.text(entry + c.m1 + `'`)
			for range 2 {
				if rep := j.sync(); len(rep.Snapshots) != 0 {
					t.Errorf("snapshots %v", rep.Snapshots)
				}
			}
			if _, seq := j.stream(c.a.dev.ID, bankScope); seq != 2 {
				t.Errorf("members.bank of a at %d, want 2", seq)
			}
			if got := j.snapshotsBy(bankScope, j.dev.ID); len(got) != 0 {
				t.Errorf("snapshots of j: %v", got)
			}
			if n := j.count(`SELECT COUNT(*) FROM sync_uploads`); n != 0 {
				t.Errorf("%d files wait for upload", n)
			}
			if after := j.text(entry + c.m1 + `'`); after != before {
				t.Errorf("waiting change\n%s\nwant\n%s", after, before)
			}

			c.mem.Put(c.heldPath, c.held)
			rep := j.sync()
			if n := j.count(`SELECT COUNT(*) FROM member_sepa_mandates WHERE member_id = ? AND mandate_reference = 'MANDAT-1'`, c.m1); n != 1 {
				t.Error("the waiting mandate is not there")
			}
			if !slices.Contains(rep.Snapshots, bankScope) {
				t.Fatalf("snapshots %v, want members.bank once nothing waits", rep.Snapshots)
			}
			c.a.validSnapshot(j.snapshotsBy(bankScope, j.dev.ID)[0])
		})
	}
}
