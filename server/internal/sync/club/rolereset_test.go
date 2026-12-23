package club

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover the reset of the roles with the recovery kit (§17.5): the
// version it signs undoes what a manipulated admin device changed in the roles.

// manipulated lets c publish a version with changes the app does not offer. It
// derives the key changes as the app does.
func (s *forkSetup) manipulated(fn func(next *acl.ACL)) *acl.Version {
	s.t.Helper()
	s.c.club.mu.Lock()
	defer s.c.club.mu.Unlock()
	v, err := s.c.club.mutate(ctx, nil, "", nil, func(next *acl.ACL) error { fn(next); return nil })
	if err != nil {
		s.t.Fatal(err)
	}
	return v
}

// takeOver gives c a role of its own with all rights and removes finance from
// the board role, so that a cannot read it any more.
func (s *forkSetup) takeOver(next *acl.ACL) {
	next.Roles["chief"] = maps.Clone(next.Roles[acl.RoleBoard])
	next.Device(s.c.dev.ID).Role = "chief"
	delete(next.Roles[acl.RoleBoard], db.ScopeFinance)
}

func (s *forkSetup) preview(n *node) *RecoveryState {
	s.t.Helper()
	st, err := n.club.PreviewRecovery(ctx, s.kit)
	if err != nil {
		s.t.Fatal(err)
	}
	return st
}

// reset is the confirmed recovery on n with a reset of the roles.
func (s *forkSetup) reset(n *node, branch string, roles map[string]string) (*acl.Version, []WriteLoss, error) {
	s.t.Helper()
	var losses []WriteLoss
	v, err := n.club.Recover(ctx, s.kit, "Person "+n.name, "PC", branch, Confirmed(s.preview(n).ID), ResetRoles(roles, &losses))
	return v, losses, err
}

func lossNames(losses []WriteLoss) map[string]string {
	out := map[string]string{}
	for _, l := range losses {
		out[l.Device.DeviceID] = fmt.Sprint(l.Scopes)
	}
	return out
}

func wantDefaultRoles(t *testing.T, v *acl.Version, self string) {
	t.Helper()
	if !maps.EqualFunc(v.Roles, acl.DefaultRoles(), func(a, b acl.Role) bool { return maps.Equal(a, b) }) {
		t.Errorf("roles %v", v.Roles)
	}
	if v.Author != acl.AuthorRoot || v.Device(self).Role != acl.RoleBoard {
		t.Errorf("signed by %s, own role %s", v.Author, v.Device(self).Role)
	}
}

// allKeys checks that the nodes have every key of the scopes they may read,
// also of earlier epochs, and that a scope they may not read is closed to them.
func (s *forkSetup) allKeys(nodes ...*node) {
	s.t.Helper()
	s.currentKey(nodes)
	for _, n := range nodes {
		head := n.club.Head()
		for _, sc := range db.Scopes {
			for e := uint64(1); e <= head.Epochs[sc]; e++ {
				if head.Perm(n.dev.ID, sc).CanRead() {
					if !skippedEpoch(n.club.Chain(), sc, e) {
						n.key(sc, e)
					}
				} else if _, err := s.mem.Get(ctx, layout.KeyPath(sc, e, n.dev.ID)); e == head.Epochs[sc] && !errors.Is(err, transport.ErrNotExist) {
					s.t.Errorf("%s has a key file of %s/%d: %v", n.name, sc, e, err)
				}
			}
		}
	}
}

// Every change of the roles is undone in the version the kit signs first,
// whoever uses it, and during a fork for the chosen branch.
func TestResetRoles(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(s *forkSetup, next *acl.ACL)
		roles  func(s *forkSetup) map[string]string // of the devices that need one
		lostB  []db.Scope                           // rw that b had, but not any more
		lostA  []db.Scope                           // the same for a, also if it was taken before the reset
		epochs []db.Scope                           // new ones if a does the reset
	}{
		{
			name: "role with more rights",
			change: func(_ *forkSetup, next *acl.ACL) {
				next.Roles[acl.RoleCoach][core] = acl.ReadWrite
				next.Roles[acl.RoleCoach][db.ScopeFinance] = acl.Read
			},
			lostB: []db.Scope{core}, epochs: []db.Scope{db.ScopeFinance},
		},
		{
			name:   "board with fewer rights",
			change: func(s *forkSetup, next *acl.ACL) { s.takeOver(next) },
			roles:  func(s *forkSetup) map[string]string { return map[string]string{s.c.dev.ID: acl.RoleBoard} },
			epochs: []db.Scope{db.ScopeFinance},
		},
		{
			name: "board missing",
			change: func(s *forkSetup, next *acl.ACL) {
				s.takeOver(next)
				next.Device(s.a.dev.ID).Role = acl.RoleCoach
				delete(next.Roles, acl.RoleBoard)
			},
			roles: func(s *forkSetup) map[string]string { return map[string]string{s.c.dev.ID: acl.RoleBoard} },
			lostA: db.Scopes, epochs: db.Scopes,
		},
		{
			name: "unknown role",
			change: func(s *forkSetup, next *acl.ACL) {
				next.Roles["guest"] = acl.Role{core: acl.Read, db.ScopeInventory: acl.ReadWrite}
				next.Device(s.b.dev.ID).Role = "guest"
			},
			roles: func(s *forkSetup) map[string]string { return map[string]string{s.b.dev.ID: acl.RoleSecretary} },
			lostB: []db.Scope{db.ScopeInventory}, epochs: []db.Scope{core, db.ScopeMembersContact},
		},
		{name: "default roles already", change: func(*forkSetup, *acl.ACL) {}},
	} {
		for _, by := range []string{"a", "b", "new"} {
			for _, fork := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/by %s/fork=%v", tc.name, by, fork), func(t *testing.T) {
					s := newForkSetup(t)
					bad := s.manipulated(func(next *acl.ACL) { tc.change(s, next) })
					branch := ""
					if fork {
						s.publish(s.signed(s.a, s.base, 7, nil))
						branch = bad.Hash()
					}
					var want map[string]string
					if tc.roles != nil {
						want = tc.roles(s)
					}
					nodes := []*node{s.a, s.b, s.c}
					n := map[string]*node{"a": s.a, "b": s.b}[by]
					var v *acl.Version
					var losses []WriteLoss
					if n != nil {
						delete(want, n.dev.ID)
						var err error
						if v, losses, err = s.reset(n, branch, want); err != nil {
							t.Fatal(err)
						}
					} else {
						n = newNode(t, "d", s.mem)
						nodes = append(nodes, n)
						st, err := PreviewRecovery(ctx, s.mem, s.kit)
						if err != nil {
							t.Fatal(err)
						}
						if n.club, v, err = RecoverNew(ctx, n.conn, n.dev, s.mem, s.kit, "D", "PC", branch,
							Confirmed(st.ID), ResetRoles(want, &losses)); err != nil {
							t.Fatal(err)
						}
					}
					if v.ACL.Version != bad.ACL.Version+1 || *v.Prev != bad.Hash() {
						t.Errorf("v%d does not follow the manipulated version", v.ACL.Version)
					}
					wantDefaultRoles(t, v, n.dev.ID)
					for id, role := range want {
						if v.Device(id).Role != role {
							t.Errorf("%s has role %s, want %s", id, v.Device(id).Role, role)
						}
					}
					wantLost := map[string]string{}
					if tc.lostB != nil && n != s.b {
						wantLost[s.b.dev.ID] = fmt.Sprint(tc.lostB)
					}
					if tc.lostA != nil && n != s.a {
						wantLost[s.a.dev.ID] = fmt.Sprint(tc.lostA)
					}
					if got := lossNames(losses); !maps.Equal(got, wantLost) {
						t.Errorf("losses %v, want %v", got, wantLost)
					}
					if by == "a" {
						for _, sc := range db.Scopes {
							if got := v.Epochs[sc] > bad.Epochs[sc]; got != slices.Contains(tc.epochs, sc) {
								t.Errorf("new epoch of %s: %v", sc, got)
							}
						}
					}
					s.allKeys(nodes...)
					for _, m := range nodes {
						m.mustFollow(v)
					}
				})
			}
		}
	}
}

// A request the reset cannot carry out signs nothing and says why; without the
// option nothing is reset.
func TestResetRolesRefused(t *testing.T) {
	s := newForkSetup(t)
	e := newNode(t, "e", s.mem)
	s.a.admit(e, acl.RoleCoach)
	if _, err := s.a.club.Revoke(ctx, e.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.c.refresh()
	bad := s.manipulated(func(next *acl.ACL) {
		s.takeOver(next)
		next.Roles["guest"] = acl.Role{core: acl.ReadWrite}
		next.Device(s.b.dev.ID).Role = "guest"
	})
	all := map[string]string{s.b.dev.ID: acl.RoleCoach, s.c.dev.ID: acl.RoleBoard}
	with := func(id, role string) map[string]string {
		out := maps.Clone(all)
		out[id] = role
		return out
	}
	files := s.folderFiles()
	for _, tc := range []struct {
		name  string
		roles map[string]string
		want  error
	}{
		{"no role chosen", nil, ErrRolesNeeded},
		{"one missing", map[string]string{s.b.dev.ID: acl.RoleCoach}, ErrRolesNeeded},
		{"not a default role", with(s.b.dev.ID, "chief"), ErrUnknownRole},
		{"unknown device", with("dev-unknown", acl.RoleCoach), ErrUnknownDevice},
		{"revoked device", with(e.dev.ID, acl.RoleCoach), ErrRoleNotNeeded},
		{"own device", with(s.a.dev.ID, acl.RoleCoach), ErrRoleNotNeeded},
	} {
		v, losses, err := s.reset(s.a, "", tc.roles)
		if !errors.Is(err, tc.want) || v != nil || losses != nil {
			t.Errorf("%s: %v, losses %v, %v", tc.name, v, losses, err)
		}
		var needed *RolesNeededError
		if errors.As(err, &needed) {
			ids := map[string]string{}
			for _, d := range needed.Devices {
				ids[d.DeviceID] = d.Role
			}
			want := map[string]string{s.b.dev.ID: "guest", s.c.dev.ID: "chief"}
			for id := range tc.roles {
				delete(want, id)
			}
			if !maps.Equal(ids, want) {
				t.Errorf("%s: devices %v, want %v", tc.name, ids, want)
			}
		}
	}
	if _, err := s.a.club.Recover(ctx, s.kit, "", "", "", ResetRoles(all, nil)); !errors.Is(err, ErrResetUnconfirmed) {
		t.Errorf("without a confirmation: %v", err)
	}
	d := newNode(t, "d", s.mem)
	for _, opts := range [][]RecoverOption{{ResetRoles(all, nil)}, {ResetRoles(nil, nil), Confirmed(s.preview(s.a).ID)}} {
		if c, _, err := RecoverNew(ctx, d.conn, d.dev, s.mem, s.kit, "D", "PC", "", opts...); err == nil || c != nil ||
			queryInt(t, d.conn, `SELECT COUNT(*) FROM sync_club`) != 0 {
			t.Errorf("new device: %v", err)
		}
	}
	if err := CheckRecovery(ctx, s.mem, s.kit, "", ResetRoles(all, nil)); !errors.Is(err, ErrResetUnconfirmed) {
		t.Errorf("check without a confirmation: %v", err)
	}
	if !maps.Equal(files, s.folderFiles()) {
		t.Error("a refused reset wrote to the folder")
	}

	v, err := s.a.club.Recover(ctx, s.kit, "", "", "", Confirmed(s.preview(s.a).ID))
	if err != nil || !maps.EqualFunc(v.Roles, bad.Roles, func(a, b acl.Role) bool { return maps.Equal(a, b) }) {
		t.Fatalf("without the option the roles changed: %v", err)
	}
	// A default role that is still there needs no choice.
	if _, _, err := s.reset(s.a, "", with(s.b.dev.ID, acl.RoleCoach)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.reset(s.a, "", map[string]string{s.b.dev.ID: acl.RoleBoard}); !errors.Is(err, ErrRoleNotNeeded) {
		t.Errorf("a role for a device that keeps its own: %v", err)
	}
}

// Whatever arrives after the preview refuses the reset, up to the last look.
func TestResetRolesNeedsTheConfirmedState(t *testing.T) {
	for _, moment := range []int{0, 1, 2} {
		s := newForkSetup(t)
		bad := s.manipulated(func(next *acl.ACL) { next.Roles[acl.RoleCoach][core] = acl.ReadWrite })
		st := s.preview(s.a)
		late := s.signed(s.c, bad, 1<<42, func(next *acl.ACL) { next.Roles[acl.RoleCoach][db.ScopeInventory] = acl.ReadWrite })
		want := s.folderFiles()
		want[late.Path()], want[layout.SigPath(late.Path())] = string(late.Raw), string(late.Sig)
		if moment == 0 {
			s.publish(late)
		}
		s.a.club.tr = &onACLList{Transport: s.mem, n: moment, fn: func() { s.publish(late) }}
		var losses []WriteLoss
		if v, err := s.a.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID), ResetRoles(nil, &losses)); !errors.Is(err, ErrStateChanged) || v != nil || losses != nil {
			t.Errorf("moment %d: %v, losses %v, %v", moment, v, losses, err)
		}
		if !maps.Equal(want, s.folderFiles()) {
			t.Errorf("moment %d: the refused reset wrote to the folder", moment)
		}
	}
}

// Without the key of an earlier epoch in the folder, a device that gets read
// access back cannot get it: nothing is written, and once the file is there
// the reset works.
func TestResetRolesMissingKey(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		t.Run(fmt.Sprintf("new=%v", fresh), func(t *testing.T) {
			s := newForkSetup(t)
			bad := s.manipulated(s.takeOver)
			path := layout.KeyPath(db.ScopeFinance, bad.Epochs[db.ScopeFinance], layout.RootRecipient)
			raw, err := s.mem.Get(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.mem.Delete(ctx, path); err != nil {
				t.Fatal(err)
			}
			roles := map[string]string{s.c.dev.ID: acl.RoleBoard}
			n := s.a
			try := func() error { _, _, err := s.reset(n, "", roles); return err }
			if fresh {
				n = newNode(t, "d", s.mem)
				id := s.preview(s.a).ID
				try = func() (err error) {
					n.club, _, err = RecoverNew(ctx, n.conn, n.dev, s.mem, s.kit, "D", "PC", "", Confirmed(id), ResetRoles(roles, nil))
					return err
				}
			}
			files := s.folderFiles()
			if err := try(); !errors.Is(err, ErrMissingKey) || !strings.Contains(err.Error(), string(db.ScopeFinance)) {
				t.Fatalf("without the key: %v", err)
			}
			if !maps.Equal(files, s.folderFiles()) {
				t.Error("the folder changed")
			}
			if fresh && queryInt(t, n.conn, `SELECT COUNT(*) FROM sync_club`) != 0 {
				t.Error("the new device kept the club")
			}
			s.mem.Put(path, raw)
			if err := try(); err != nil {
				t.Fatal(err)
			}
			wantDefaultRoles(t, n.club.Head(), n.dev.ID)
			s.allKeys(n, s.a, s.b, s.c)
		})
	}
}

// An attempt that fails while the key files or the version are written
// publishes nothing, and the next one succeeds.
func TestResetRolesAborted(t *testing.T) {
	for _, part := range []string{"keys/finance/", layout.ACLDir} {
		for _, fresh := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s new=%v", part, fresh), func(t *testing.T) {
				s := newForkSetup(t)
				s.manipulated(func(next *acl.ACL) {
					s.takeOver(next)
					next.Roles[acl.RoleCoach][db.ScopeFinance] = acl.ReadWrite
				})
				roles, id := map[string]string{s.c.dev.ID: acl.RoleBoard}, s.preview(s.a).ID
				tr := &failBefore{Transport: s.mem, part: part, fn: func(string) error { return errAborted }}
				var losses []WriteLoss
				opts := []RecoverOption{Confirmed(id), ResetRoles(roles, &losses)}
				n := s.a
				var err error
				if fresh {
					n = newNode(t, "d", s.mem)
					_, _, err = RecoverNew(ctx, n.conn, n.dev, tr, s.kit, "D", "PC", "", opts...)
				} else {
					n.club.tr = tr
					_, err = n.club.Recover(ctx, s.kit, "", "", "", opts...)
				}
				if !errors.Is(err, errAborted) || losses != nil {
					t.Fatalf("aborted: losses %v, %v", losses, err)
				}
				if s.preview(s.b).ID != id {
					t.Fatal("the aborted attempt changed the access list")
				}
				n.reopen()
				if _, losses, err = s.reset(n, "", roles); err != nil {
					t.Fatal(err)
				}
				if got := lossNames(losses); !maps.Equal(got, map[string]string{s.b.dev.ID: fmt.Sprint([]db.Scope{db.ScopeFinance})}) {
					t.Errorf("losses %v", got)
				}
				wantDefaultRoles(t, n.club.Head(), n.dev.ID)
				s.allKeys(n, s.a, s.b, s.c)
			})
		}
	}
}

// afterACL fails once after the file of an ACL version was written: the Create
// itself, or the next listing of acl/.
type afterACL struct {
	transport.Transport
	inCreate, written, done bool
}

func (f *afterACL) Create(c context.Context, path string, data []byte) error {
	err := f.Transport.Create(c, path, data)
	if e, ok := layout.Parse(path); err != nil || f.done || !ok || e.Kind != layout.KindACL {
		return err
	}
	if f.written = true; f.inCreate {
		f.done = true
		return errAborted
	}
	return nil
}

func (f *afterACL) List(c context.Context, prefix string) ([]transport.FileInfo, error) {
	if f.written && !f.done && prefix == layout.ACLDir {
		f.done = true
		return nil, errAborted
	}
	return f.Transport.List(c, prefix)
}

// If something fails once the version is in the folder, the roles are reset
// already. The devices that lost rw are still named, by the attempt itself if
// it knows that the version is published, and in any case by the next one.
func TestResetRolesNamesLossesAfterAnError(t *testing.T) {
	for _, inCreate := range []bool{false, true} {
		for _, fresh := range []bool{false, true} {
			t.Run(fmt.Sprintf("publish fails=%v new=%v", inCreate, fresh), func(t *testing.T) {
				s := newForkSetup(t)
				bad := s.manipulated(func(next *acl.ACL) { next.Roles[acl.RoleCoach][core] = acl.ReadWrite })
				want := map[string]string{s.b.dev.ID: fmt.Sprint([]db.Scope{core})}
				tr := &afterACL{Transport: s.mem, inCreate: inCreate}
				var losses []WriteLoss
				opts := []RecoverOption{Confirmed(s.preview(s.a).ID), ResetRoles(nil, &losses)}
				n := s.a
				var err error
				if fresh {
					n = newNode(t, "d", s.mem)
					_, _, err = RecoverNew(ctx, n.conn, n.dev, tr, s.kit, "D", "PC", "", opts...)
				} else {
					n.club.tr = tr
					_, err = n.club.Recover(ctx, s.kit, "", "", "", opts...)
				}
				if !errors.Is(err, errAborted) || s.preview(s.b).Head.ACL.Version != bad.ACL.Version+1 {
					t.Fatalf("setup: the version is not in the folder, %v", err)
				}
				if got := lossNames(losses); !inCreate && !maps.Equal(got, want) {
					t.Errorf("failed attempt: losses %v, want %v", got, want)
				}
				n.reopen()
				v, losses, err := s.reset(n, "", nil)
				if err != nil {
					t.Fatal(err)
				}
				wantDefaultRoles(t, v, n.dev.ID)
				if got := lossNames(losses); !maps.Equal(got, want) {
					t.Errorf("next attempt: losses %v, want %v", got, want)
				}
			})
		}
	}
}

// A reset that loses to another decision of the kit names no losses: it is not
// in effect.
func TestResetRolesLosesToRootBranch(t *testing.T) {
	s := newForkSetup(t)
	s.manipulated(func(next *acl.ACL) { next.Roles[acl.RoleCoach][core] = acl.ReadWrite })
	y := s.signed(s.c, s.base, 8, nil)
	y5 := s.rootSigned(y, 9)
	y6 := s.rootSigned(y5, 10)
	arrived := false
	id := s.preview(s.a).ID
	s.a.club.tr = &onACLCreate{Transport: s.mem, fn: func() {
		if !arrived {
			arrived = true
			s.publish(y, y5, y6)
		}
	}}
	var losses []WriteLoss
	if _, err := s.a.club.Recover(ctx, s.kit, "", "", "", Confirmed(id), ResetRoles(nil, &losses)); !errors.Is(err, acl.ErrLostConcurrent) || losses != nil {
		t.Fatalf("losses %v, %v", losses, err)
	}
	s.a.mustFollow(y6)
}

// The manipulated device goes on: a competitor of the version that resets the
// roles is a fork nobody follows, and one of an earlier version loses. The kit
// then decides for the reset.
func TestCompetitorOfRoleReset(t *testing.T) {
	more := func(next *acl.ACL) { next.Roles[acl.RoleCoach][db.ScopeAdmin] = acl.ReadWrite }
	for _, earlier := range []bool{false, true} {
		t.Run(fmt.Sprintf("earlier=%v", earlier), func(t *testing.T) {
			s := newForkSetup(t)
			bad := s.manipulated(func(next *acl.ACL) { next.Roles[acl.RoleCoach][core] = acl.ReadWrite })
			v, _, err := s.reset(s.a, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			s.a.refresh() // b has not seen the reset yet
			if earlier {
				rival := s.signed(s.c, s.base, 1<<42, more)
				s.publish(rival, s.signed(s.c, rival, 1<<42+1, more))
				for _, n := range []*node{s.a, s.b} {
					n.refresh()
					n.mustFollow(v)
				}
				return
			}
			rival := s.signed(s.c, bad, 1<<42, more)
			s.publish(rival, s.signed(s.c, rival, 1<<42+1, nil))
			for n, head := range map[*node]*acl.Version{s.a: v, s.b: bad} {
				n.refresh()
				n.mustFork(head)
				if n.club.Head().Perm(s.b.dev.ID, db.ScopeAdmin) != "" {
					t.Errorf("%s follows the competitor", n.name)
				}
			}
			next, losses, err := s.reset(s.a, v.Hash(), nil)
			// b lost the rights with the first reset; they are named again.
			if err != nil || !maps.Equal(lossNames(losses), map[string]string{s.b.dev.ID: fmt.Sprint([]db.Scope{core})}) {
				t.Fatalf("decision: losses %v, %v", losses, err)
			}
			wantDefaultRoles(t, next, s.a.dev.ID)
			s.b.refresh()
			s.b.mustFollow(next)
		})
	}
}

// The kit keeps the branch of the reset ahead of others it signed: the roles
// stay reset in every version that takes.
func TestResetRolesOutweighsRootBranch(t *testing.T) {
	s := newForkSetup(t)
	x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
	low := s.signed(s.c, y, 22, func(next *acl.ACL) { next.Roles[acl.RoleCoach][core] = acl.ReadWrite })
	s.publish(x, y, low)
	for i := range uint64(2) {
		v := s.signed(s.c, y, 20+i, nil)
		s.publish(v)
		for j := range uint64(3) {
			v = s.rootSigned(v, 30+j)
			s.publish(v)
		}
	}
	v, losses, err := s.reset(s.a, low.Hash(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if head := s.a.club.Head(); s.a.club.Fork() != nil || head.ACL.Version <= v.ACL.Version || len(losses) != 1 {
		t.Fatalf("head v%d, first v%d, losses %v", head.ACL.Version, v.ACL.Version, losses)
	}
	wantDefaultRoles(t, s.a.club.Head(), s.a.dev.ID)
}

// An open invitation with a role that is gone is refused with a clear error and
// admits nobody, also not with another role.
func TestInviteWithRemovedRole(t *testing.T) {
	s := newForkSetup(t)
	s.manipulated(func(next *acl.ACL) { next.Roles["guest"] = acl.Role{core: acl.ReadWrite} })
	s.a.refresh()
	d := newNode(t, "d", s.mem)
	d.join(s.a.invite("guest"))
	safety := s.a.exchange(d)
	v, _, err := s.reset(s.a, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	files := s.folderFiles()
	if _, err := s.a.club.Approve(ctx, d.dev.ID, safety); !errors.Is(err, ErrUnknownRole) {
		t.Errorf("approval: %v", err)
	}
	s.a.mustFollow(v)
	if v.Device(d.dev.ID) != nil || !maps.Equal(files, s.folderFiles()) {
		t.Error("the approval changed something")
	}
	if _, err := s.a.club.CreateInvite(context.Background(), "guest", "", 0); !errors.Is(err, ErrUnknownRole) {
		t.Errorf("new invitation: %v", err)
	}
}

// Removing a device that lost rw by the reset asks before its earlier changes
// are lost (§17.4).
func TestRevokeAfterRoleResetAsks(t *testing.T) {
	s := newForkSetup(t)
	s.manipulated(func(next *acl.ACL) { next.Roles[acl.RoleCoach][core] = acl.ReadWrite })
	if _, _, err := s.reset(s.a, "", nil); err != nil {
		t.Fatal(err)
	}
	var loss *ChangeLossError
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.As(err, &loss) || !slices.Equal(loss.Scopes, []db.Scope{core}) {
		t.Errorf("revocation: %v", err)
	}
}
