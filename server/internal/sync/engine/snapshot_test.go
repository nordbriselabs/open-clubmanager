package engine

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// withPerm returns a copy of v in which the role of device has perm p on s.
func withPerm(v *acl.Version, device string, s db.Scope, p acl.Perm) *acl.Version {
	c := *v
	c.ACL = v.ACL.Clone()
	c.Roles[c.Device(device).Role][s] = p
	return &c
}

// nextVersion returns a copy of v numbered as the version after it, so that
// it can stand in as the latest version of a chain.
func nextVersion(v *acl.Version) *acl.Version {
	c := *v
	c.ACL = v.ACL.Clone()
	c.ACL.Version = v.ACL.Version + 1
	return &c
}

// A snapshot is used only if its author has rw on the snapshot's scope, both
// in the ACL version named in the header and in the latest one (§15.1, ADR
// 0004 section 6). An admin device with only read on a scope cannot provide
// the base for it. The initial snapshots a new club writes meet the rule.
func TestSnapshotAuthorNeedsWriteOnScope(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create()
	chain := a.club.Chain()
	if len(chain) != 1 {
		t.Fatalf("chain of %d versions", len(chain))
	}
	v1 := chain[0]
	// Sync sets up the key cache for a run; verifySnapshot is called directly.
	a.eng.keys = map[keyRef][]byte{}

	type tc struct {
		name  string
		chain []*acl.Version
		ok    bool
	}
	for _, s := range db.Scopes {
		files, err := a.tr.List(ctx, "snapshots/"+string(s)+"/")
		if err != nil || len(files) != 1 {
			t.Fatalf("snapshots of %s: %v, %v", s, files, err)
		}
		en, ok := layout.Parse(files[0].Path)
		if !ok {
			t.Fatalf("unparsable snapshot path %s", files[0].Path)
		}
		raw, err := a.tr.Get(ctx, files[0].Path)
		if err != nil {
			t.Fatal(err)
		}
		cases := []tc{
			{"initial snapshot", []*acl.Version{v1}, true},
			{"rw in named and latest version", []*acl.Version{v1, nextVersion(v1)}, true},
		}
		// On admin, read only would also end admin status; the other scopes
		// keep the author an admin device, so only the scope's perm decides.
		if s != db.ScopeAdmin {
			ro := withPerm(v1, a.dev.ID, s, acl.Read)
			cases = append(cases,
				tc{"only r in named version", []*acl.Version{ro, nextVersion(v1)}, false},
				tc{"only r in latest version", []*acl.Version{v1, nextVersion(ro)}, false},
				tc{"only r in named version, which is the latest", []*acl.Version{ro}, false},
			)
		}
		for _, c := range cases {
			b, err := a.eng.verifySnapshot(ctx, c.chain, en, raw)
			if err != nil {
				t.Fatalf("%s, %s: %v", s, c.name, err)
			}
			if (b != nil) != c.ok {
				t.Errorf("%s, %s: used %v, want %v", s, c.name, b != nil, c.ok)
			}
		}
	}
}
