package engine

import (
	"errors"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// Data goes on across a skipped epoch (§9): the remaining devices exchange
// changes in the new one, and a device that joins later starts from them.
func TestSyncAfterSkippedEpoch(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	a.member(1, "Before", "Epoch")
	syncAll(a, b, c)
	mem.Put("keys/members.core/2/root.age", []byte("of another branch"))
	v, err := a.club.Revoke(ctx, c.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Epochs["members.core"] != 3 {
		t.Fatalf("epoch %d", v.Epochs["members.core"])
	}
	b.refresh()
	a.member(2, "After", "A")
	b.member(3, "After", "B")
	syncAll(a, b)
	converged(t, nil, a, b)
	d := newNode(t, "d", mem)
	b.admit(d, acl.RoleBoard)
	syncAll(a, b, d)
	converged(t, nil, a, b, d)
	if n := d.count(`SELECT COUNT(*) FROM members`); n != 3 {
		t.Fatalf("%d of 3 members", n)
	}
}

// While competing ACL versions are undecided nothing is written to or taken
// from the folder (§8.3); local changes wait in the outbox, and all devices
// converge once the recovery kit decided.
func TestSyncStopsDuringACLFork(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	base := a.club.Head()

	// b's change is in the folder, but a has not applied it yet.
	b.member(1, "Before", "Fork")
	b.sync()
	if _, err := a.club.ChangeRole(ctx, a.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	raw, sig, err := acl.Sign(base.Next(b.dev.ID, hlc.Timestamp{MS: 7}), b.dev.Sign)
	if err != nil {
		t.Fatal(err)
	}
	rival, err := acl.Verify(a.club.Genesis(), base, raw, sig)
	if err != nil {
		t.Fatal(err)
	}
	mem.Put(layout.SigPath(rival.Path()), sig)
	mem.Put(rival.Path(), raw)

	a.member(2, "During", "A")
	b.member(3, "During", "B")
	before, err := mem.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		for _, n := range []*node{a, b} {
			n.refresh()
			if rep, err := n.eng.Sync(ctx); !errors.Is(err, club.ErrACLFork) || rep != nil {
				t.Fatalf("%s sync: %+v, %v", n.name, rep, err)
			}
			if n.count(`SELECT COUNT(*) FROM sync_outbox`) == 0 {
				t.Fatalf("%s: local change left the outbox", n.name)
			}
		}
	}
	if after, err := mem.List(ctx, ""); err != nil || len(after) != len(before) {
		t.Fatalf("%d files during the fork, %d before, %v", len(after), len(before), err)
	}
	if n := a.count(`SELECT COUNT(*) FROM members`); n != 1 {
		t.Fatalf("a applied a change during the fork: %d members", n)
	}

	if _, err := a.club.Recover(ctx, a.kit, "", "", ""); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	converged(t, nil, a, b)
	if n := b.count(`SELECT COUNT(*) FROM members`); n != 3 {
		t.Fatalf("%d of 3 members after the resolution", n)
	}
}
