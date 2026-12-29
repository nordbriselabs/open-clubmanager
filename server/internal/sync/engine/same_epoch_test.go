package engine

import (
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// lateFolder is a folder that can be swapped for another state of it.
type lateFolder struct{ transport.Transport }

// copyFiles copies the files that to lacks, and those replace selects.
func copyFiles(t *testing.T, from, to *transport.Memory, replace func(path string) bool) {
	t.Helper()
	files, err := from.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		raw, err := from.Get(ctx, f.Path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := to.Get(ctx, f.Path); err != nil || replace(f.Path) {
			to.Put(f.Path, raw)
		}
	}
}

// Two admins revoke the same device before they see each other's files and
// write data under the same new epoch with different keys (§9, ADR 0009,
// section 5). The cloud client keeps the key files of the branch that loses.
// Once the kit decided, all devices read the changes of the chosen branch
// and exchange new ones, without joining again.
func TestSyncAfterSameEpochOnBothBranches(t *testing.T) {
	t.Parallel()
	mem, late := transport.NewMemory(), transport.NewMemory()
	bFolder, dFolder := &lateFolder{mem}, &lateFolder{mem}
	a, c := newNode(t, "a", mem), newNode(t, "c", mem)
	b, d := newNode(t, "b", bFolder), newNode(t, "d", dFolder)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(d, acl.RoleBoard)
	a.admit(c, acl.RoleCoach)
	a.member(1, "Before", "Fork")
	syncAll(a, b, c, d)

	copyFiles(t, mem, late, func(string) bool { return true })
	bFolder.Transport, dFolder.Transport = late, late
	revoke := func(n *node) {
		t.Helper()
		if _, err := n.club.Revoke(ctx, c.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	revoke(a)
	chosen := a.member(2, "Chosen", "Branch").ID
	a.sync()
	revoke(b)
	lost := b.member(3, "Lost", "Branch").ID
	syncAll(b, d)
	if !d.has(lost) {
		t.Fatal("setup: d does not follow b")
	}

	copyFiles(t, late, mem, func(p string) bool { return strings.HasPrefix(p, layout.KeysDir) })
	bFolder.Transport, dFolder.Transport = mem, mem
	for _, n := range []*node{a, b, d} {
		if n.refresh(); n.club.Fork() == nil {
			t.Fatalf("%s sees no fork", n.name)
		}
	}
	if _, err := a.club.Recover(ctx, a.kit, "", "", ""); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b, d)
	after := []string{chosen, a.member(4, "New", "A").ID, b.member(5, "New", "B").ID, d.member(6, "New", "D").ID}
	syncAll(a, b, d)
	for _, n := range []*node{a, b, d} {
		for _, m := range after {
			if !n.has(m) {
				t.Errorf("%s lacks a member", n.name)
			}
		}
		if p := n.pending(); len(p) != 0 {
			t.Errorf("%s: pending %+v", n.name, p)
		}
	}
	// The segment of the lost branch is void for the others, and b sends its
	// change again (ADR 0010).
	if got := a.voids(b, core); got != "1-1 "+VoidKey || !d.has(lost) || !b.has(lost) || !a.has(lost) {
		t.Errorf("voids of b on a %q, member on a %v, on b %v, on d %v", got, a.has(lost), b.has(lost), d.has(lost))
	}
	converged(t, nil, a, b, d)
}
