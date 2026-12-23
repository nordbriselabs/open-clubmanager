package club

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// lowerRole changes a role as ChangeRole did in earlier app versions, which
// wrote such a version also when the device lost rw (issue #550). Clubs have
// them in their chains, and every device goes on accepting them.
func (n *node) lowerRole(device, role string) *acl.Version {
	n.t.Helper()
	n.club.mu.Lock()
	defer n.club.mu.Unlock()
	v, err := n.club.mutate(ctx, nil, "", nil, setRole(device, role))
	if err != nil {
		n.t.Fatalf("%s: role %s for %s: %v", n.name, role, device, err)
	}
	return v
}

// files returns every file of the storage with its content.
func files(t *testing.T, tr transport.Transport) map[string]string {
	t.Helper()
	list, err := tr.List(ctx, "")
	if err != nil || len(list) == 0 {
		t.Fatalf("%d files, %v", len(list), err)
	}
	out := map[string]string{}
	for _, f := range list {
		data, err := tr.Get(ctx, f.Path)
		if err != nil {
			t.Fatal(err)
		}
		out[f.Path] = string(data)
	}
	return out
}

// §17.3: a role change that removes rw on any scope is refused with these
// scopes, and nothing is written; every other change works.
func TestChangeRoleWriteLoss(t *testing.T) {
	// readOnlyBoard reads everything a board member does and writes nothing:
	// a change to it takes away rw, but no read access.
	const readOnlyBoard, contactReader = "auditor", "contact_reader"
	all := db.Scopes
	for _, tc := range []struct {
		from, to string
		lost     []db.Scope
		epochs   []db.Scope // scopes that get one new epoch
	}{
		{acl.RoleTreasurer, acl.RoleCoach, []db.Scope{db.ScopeMembersBank, db.ScopeFinance}, nil},
		// Gains rw on members.core and members.contact as well.
		{acl.RoleTreasurer, acl.RoleSecretary, []db.Scope{db.ScopeMembersBank, db.ScopeFinance}, nil},
		{acl.RoleSecretary, acl.RoleTreasurer, []db.Scope{db.ScopeMembersCore, db.ScopeMembersContact}, nil},
		{acl.RoleEquipmentManager, acl.RoleCoach, []db.Scope{db.ScopeInventory}, nil},
		{acl.RoleBoard, acl.RoleTreasurer, []db.Scope{db.ScopeMembersCore, db.ScopeMembersContact, db.ScopeInventory, db.ScopeAdmin}, nil},
		{acl.RoleBoard, readOnlyBoard, all, nil},

		{acl.RoleCoach, acl.RoleTreasurer, nil, []db.Scope{db.ScopeMembersBank, db.ScopeFinance}},
		{acl.RoleCoach, acl.RoleSecretary, nil, []db.Scope{db.ScopeMembersCore, db.ScopeMembersContact}},
		// Also where it had rw: rw on admin allows more there (ADR 0011).
		{acl.RoleTreasurer, acl.RoleBoard, nil, all},
		{acl.RoleTreasurer, acl.RoleTreasurer, nil, nil},
		// Loses read, but no rw.
		{contactReader, acl.RoleCoach, nil, []db.Scope{db.ScopeMembersContact}},
		// Loses read on some scopes and gains rw on others.
		{readOnlyBoard, acl.RoleSecretary, nil,
			[]db.Scope{db.ScopeMembersCore, db.ScopeMembersContact, db.ScopeMembersBank, db.ScopeFinance, db.ScopeAdmin}},
	} {
		t.Run(tc.from+" to "+tc.to, func(t *testing.T) {
			mem := transport.NewMemory()
			a, b := newNode(t, "a", mem), newNode(t, "b", mem)
			a.create("TSV").Wipe()
			a.club.mu.Lock()
			_, err := a.club.mutate(ctx, nil, "", nil, func(next *acl.ACL) error {
				ro := acl.Role{}
				for _, s := range db.Scopes {
					ro[s] = acl.Read
				}
				next.Roles[readOnlyBoard] = ro
				next.Roles[contactReader] = acl.Role{db.ScopeMembersCore: acl.Read, db.ScopeMembersContact: acl.Read, db.ScopeInventory: acl.Read}
				return nil
			})
			a.club.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			a.admit(b, tc.from)
			a.refresh()
			head, before := a.club.Head(), files(t, mem)
			keys := queryInt(t, a.conn, `SELECT (SELECT COUNT(*) FROM sync_keys) + (SELECT COUNT(*) FROM sync_key_files) + (SELECT COUNT(*) FROM sync_acl)`)

			v, err := a.club.ChangeRole(ctx, b.dev.ID, tc.to)
			if len(tc.lost) == 0 {
				if err != nil {
					t.Fatal(err)
				}
				if v.ACL.Version != head.ACL.Version+1 || v.Device(b.dev.ID).Role != tc.to {
					t.Errorf("version %d, role %s", v.ACL.Version, v.Device(b.dev.ID).Role)
				}
				for _, s := range db.Scopes {
					want := head.Epochs[s]
					if slices.Contains(tc.epochs, s) {
						want++
					}
					if v.Epochs[s] != want {
						t.Errorf("%s at epoch %d, want %d", s, v.Epochs[s], want)
					}
				}
				return
			}
			var loss *WriteLossError
			if v != nil || !errors.Is(err, ErrRoleLosesWrite) || !errors.As(err, &loss) || !slices.Equal(loss.Scopes, tc.lost) {
				t.Fatalf("got %v, %v; want a loss on %v", v, err, tc.lost)
			}
			if a.club.Head().Sum != head.Sum || !maps.Equal(files(t, mem), before) {
				t.Error("the refused change was written")
			}
			if n := queryInt(t, a.conn, `SELECT (SELECT COUNT(*) FROM sync_keys) + (SELECT COUNT(*) FROM sync_key_files) + (SELECT COUNT(*) FROM sync_acl)`); n != keys {
				t.Errorf("%d local rows, want %d", n, keys)
			}
		})
	}
}

// The other refusals keep their own errors.
func TestChangeRoleOtherRefusals(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	a.admit(b, acl.RoleTreasurer)
	for _, tc := range []struct {
		device, role string
		want         error
	}{
		{a.dev.ID, acl.RoleCoach, ErrLastAdmin},
		{b.dev.ID, "president", ErrUnknownRole},
		{"nobody", acl.RoleCoach, ErrUnknownDevice},
	} {
		if _, err := a.club.ChangeRole(ctx, tc.device, tc.role); !errors.Is(err, tc.want) || errors.Is(err, ErrRoleLosesWrite) {
			t.Errorf("%s: %v, want %v", tc.role, err, tc.want)
		}
	}
}
