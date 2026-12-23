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

// revokeWays are the two calls that share Club.revoke.
var revokeWays = []struct {
	name   string
	revoke func(n *node, kit, device string, agreed ...RevokeOption) (*acl.Version, error)
}{
	{"Revoke", func(n *node, _, device string, agreed ...RevokeOption) (*acl.Version, error) {
		return n.club.Revoke(ctx, device, nil, agreed...)
	}},
	{"RevokeWithRoot", func(n *node, kit, device string, agreed ...RevokeOption) (*acl.Version, error) {
		return n.club.RevokeWithRoot(ctx, kit, device, nil, agreed...)
	}},
}

// setPermissions publishes a version with other permissions for a role, which
// the app does not offer but every device accepts.
func (n *node) setPermissions(role string, r acl.Role) {
	n.t.Helper()
	n.club.mu.Lock()
	defer n.club.mu.Unlock()
	if _, err := n.club.mutate(ctx, nil, "", nil, func(next *acl.ACL) error {
		next.Roles[role] = r
		return nil
	}); err != nil {
		n.t.Fatal(err)
	}
}

// mustRefuseLoss checks that a revocation was refused for exactly lost, with
// every position known.
func mustRefuseLoss(t *testing.T, v *acl.Version, err error, lost ...db.Scope) {
	t.Helper()
	mustRefuse(t, v, err, ChangeLossError{Scopes: lost})
}

// mustRefuse checks that a revocation was refused for exactly want.
func mustRefuse(t *testing.T, v *acl.Version, err error, want ChangeLossError) {
	t.Helper()
	var loss *ChangeLossError
	if v != nil || !errors.Is(err, ErrRevokeLosesChanges) || !errors.As(err, &loss) || !slices.Equal(loss.Scopes, want.Scopes) ||
		!slices.Equal(loss.Unknown, want.Unknown) || !slices.Equal(loss.Unreadable, want.Unreadable) {
		t.Fatalf("got %v, %v; want %v", v, err, &want)
	}
}

// §17.4: a revocation that loses what the device wrote with former rights is
// refused with these scopes until the person agrees to all of them. A refusal
// writes nothing.
func TestRevokeAsksBeforeLosingChanges(t *testing.T) {
	const core, contact, bank, fin, inv, admin = db.ScopeMembersCore, db.ScopeMembersContact, db.ScopeMembersBank,
		db.ScopeFinance, db.ScopeInventory, db.ScopeAdmin
	roles := func(ids ...string) func(a *node, device string) {
		return func(a *node, device string) {
			for _, id := range ids {
				a.lowerRole(device, id)
			}
		}
	}
	for _, tc := range []struct {
		name, first string
		change      func(a *node, device string)
		lost        []db.Scope
	}{
		{"never changed", acl.RoleTreasurer, roles(), nil},
		{"only raised", acl.RoleCoach, roles(acl.RoleTreasurer, acl.RoleBoard), nil},
		{"one change", acl.RoleTreasurer, roles(acl.RoleCoach), []db.Scope{bank, fin}},
		{"several changes", acl.RoleTreasurer, roles(acl.RoleCoach, acl.RoleEquipmentManager, acl.RoleCoach), []db.Scope{bank, fin, inv}},
		{"crossing roles", acl.RoleTreasurer, roles(acl.RoleSecretary), []db.Scope{bank, fin}},
		{"back to the first of crossing roles", acl.RoleTreasurer, roles(acl.RoleSecretary, acl.RoleTreasurer), []db.Scope{core, contact}},
		{"board role taken away", acl.RoleBoard, roles(acl.RoleCoach), []db.Scope{core, contact, bank, fin, inv, admin}},
		{"former role back", acl.RoleTreasurer, roles(acl.RoleCoach, acl.RoleTreasurer), nil},
		{"board role on top", acl.RoleTreasurer, roles(acl.RoleSecretary, acl.RoleBoard), nil},
		{"permissions of the role reduced", acl.RoleTreasurer, func(a *node, _ string) {
			a.setPermissions(acl.RoleTreasurer, acl.Role{core: acl.Read, contact: acl.Read, bank: acl.ReadWrite, fin: acl.Read, inv: acl.Read})
		}, []db.Scope{fin}},
		{"permissions of the role extended for a while", acl.RoleCoach, func(a *node, _ string) {
			a.setPermissions(acl.RoleCoach, acl.Role{core: acl.Read, inv: acl.ReadWrite})
			a.setPermissions(acl.RoleCoach, acl.DefaultRoles()[acl.RoleCoach])
		}, []db.Scope{inv}},
	} {
		for _, way := range revokeWays {
			t.Run(tc.name+", "+way.name, func(t *testing.T) {
				mem := transport.NewMemory()
				a, b := newNode(t, "a", mem), newNode(t, "b", mem)
				kit := a.create("TSV")
				text := kit.Text()
				kit.Wipe()
				a.admit(b, tc.first)
				tc.change(a, b.dev.ID)
				a.refresh()
				if got := acl.FormerWrite(a.club.Chain(), b.dev.ID); !slices.Equal(got, tc.lost) {
					t.Fatalf("former rw on %v, want %v", got, tc.lost)
				}

				head, before := a.club.Head(), files(t, mem)
				const rows = `SELECT (SELECT COUNT(*) FROM sync_keys) + (SELECT COUNT(*) FROM sync_key_files) + (SELECT COUNT(*) FROM sync_key_drafts) + (SELECT COUNT(*) FROM sync_acl)`
				count := queryInt(t, a.conn, rows)
				if len(tc.lost) > 0 {
					for _, agreed := range [][]db.Scope{nil, tc.lost[1:]} {
						// Consent to the other kind of loss does not count.
						v, err := way.revoke(a, text, b.dev.ID, AcceptLost(agreed...), AcceptUnknown(db.Scopes...))
						mustRefuseLoss(t, v, err, tc.lost...)
						if a.club.Head().Sum != head.Sum || !maps.Equal(files(t, mem), before) || queryInt(t, a.conn, rows) != count {
							t.Error("the refused revocation was written")
						}
					}
				}
				v, err := way.revoke(a, text, b.dev.ID, AcceptLost(tc.lost...))
				if err != nil {
					t.Fatal(err)
				}
				d := v.Device(b.dev.ID)
				if d.Active() || acl.FormerWrite(a.club.Chain(), b.dev.ID) != nil {
					t.Errorf("device %s, former rw on %v", d.Status, acl.FormerWrite(a.club.Chain(), b.dev.ID))
				}
				for _, s := range tc.lost {
					if _, ok := d.Cutoff[s]; ok {
						t.Errorf("cutoff for %s", s)
					}
				}
			})
		}
	}
}

// The person agrees to the scopes the app showed. If another admin device
// lowered the role once more meanwhile, that does not cover the new ones.
func TestRevokeRefusesStaleConsent(t *testing.T) {
	const core, contact, bank, fin = db.ScopeMembersCore, db.ScopeMembersContact, db.ScopeMembersBank, db.ScopeFinance
	for _, way := range revokeWays {
		t.Run(way.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, r, b := newNode(t, "a", mem), newNode(t, "r", mem), newNode(t, "b", mem)
			kit := a.create("TSV")
			text := kit.Text()
			kit.Wipe()
			a.admit(r, acl.RoleBoard)
			a.admit(b, acl.RoleTreasurer)
			a.lowerRole(b.dev.ID, acl.RoleSecretary)
			shown := acl.FormerWrite(a.club.Chain(), b.dev.ID)
			if !slices.Equal(shown, []db.Scope{bank, fin}) {
				t.Fatalf("shown %v", shown)
			}
			r.refresh()
			r.lowerRole(b.dev.ID, acl.RoleCoach) // a has not seen this yet

			v, err := way.revoke(a, text, b.dev.ID, AcceptLost(shown...))
			mustRefuseLoss(t, v, err, core, contact, bank, fin)
			if !a.club.Head().Device(b.dev.ID).Active() {
				t.Error("the device is revoked")
			}
			// More than what is lost is fine.
			if _, err := way.revoke(a, text, b.dev.ID, AcceptLost(db.Scopes...)); err != nil {
				t.Error(err)
			}
		})
	}
}

// Whether something was accepted in a scope is no reason to stay silent, and
// an admin device that cannot read the scope warns like any other.
func TestRevokeWarnsWithoutReadAccess(t *testing.T) {
	const keeper = "keeper"
	mem := transport.NewMemory()
	a, r, b := newNode(t, "a", mem), newNode(t, "r", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	a.setPermissions(keeper, acl.Role{db.ScopeMembersCore: acl.Read, db.ScopeAdmin: acl.ReadWrite})
	a.admit(r, keeper)
	a.admit(b, acl.RoleTreasurer)
	a.lowerRole(b.dev.ID, acl.RoleCoach)
	v, err := r.club.Revoke(ctx, b.dev.ID, nil)
	mustRefuseLoss(t, v, err, db.ScopeMembersBank, db.ScopeFinance)
}

// A revocation that happened is confirmed with the recovery kit without
// asking again: nothing more is lost by it.
func TestConfirmRevocationWithoutConsent(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	kit := a.create("TSV")
	text := kit.Text()
	kit.Wipe()
	a.admit(b, acl.RoleTreasurer)
	a.lowerRole(b.dev.ID, acl.RoleCoach)
	if _, err := a.club.Revoke(ctx, b.dev.ID, nil, AcceptLost(db.ScopeMembersBank, db.ScopeFinance)); err != nil {
		t.Fatal(err)
	}
	if v, err := a.club.RevokeWithRoot(ctx, text, b.dev.ID, nil); err != nil || v.Author != acl.AuthorRoot {
		t.Fatalf("%+v, %v", v, err)
	}
}
