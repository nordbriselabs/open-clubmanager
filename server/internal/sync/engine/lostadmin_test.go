package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A device that could write snapshots only on a lost branch of the ACL may have put
// made-up values into the snapshot of an honest admin device that started from its
// own (§8.3, ADR 0010 section 4).

// lostAdminClub is a club in which m is an admin only on the lost branch of b. There
// f, an admin on both branches that had not started yet, starts from a snapshot of m
// and writes one of its own. a and d never followed the branch. No segment is void,
// and no file is missing.
type lostAdminClub struct {
	*branchClub
	m, f          *node
	forged, taken string // the snapshots of m and of f
}

// How m got its right on the lost branch, without a new epoch of members.core.
const (
	admitted = "admitted"          // as a new device (ADR 0011, section 1)
	raised   = "raised by old app" // from a role that could write the scope
)

// oldHLC makes a snapshot older than every other one but that of m.
const oldHLC = "000000000002-0000"

// newLostAdminClub returns such a club. With forge set the snapshot of m holds
// another last name, under the clock of the device a that wrote the real one. The
// one of f gets the HLC at, or an ordinary one without it.
func newLostAdminClub(t *testing.T, how string, forge bool, at string) *lostAdminClub {
	t.Helper()
	s := &lostAdminClub{branchClub: newBranchClub(t, acl.RoleSecretary)}
	s.m, s.f = s.c, newNode(t, "f", s.mem)
	s.a.admit(s.f, acl.RoleBoard)
	s.b.refresh()
	if how == admitted {
		s.m = newNode(t, "m", s.mem)
		s.b.admit(s.m, acl.RoleBoard)
	} else {
		s.b.oldRaise(s.c, acl.RoleBoard)
	}
	s.b.refresh()
	lost := s.b.club.Head()
	s.follow(s.b, s.m)
	s.forged = s.m.writeSnapshotHLC(core, "000000000001-0000", func(st *replica.Snapshot) {
		for i := range st.Rows {
			if c, ok := st.Rows[i].Cells["last_name"]; ok && forge {
				c.V = "Forged"
				st.Rows[i].Cells["last_name"] = c
			}
		}
	}, s.m.frontiers(core)).path
	s.f.sync()
	if s.f.coreBase() != s.forged || s.f.isForged() != forge {
		t.Fatalf("f started from %s, forged %v", s.f.coreBase(), s.f.isForged())
	}
	if at == "" {
		for i := range 2 {
			s.f.member(20+i, "Of", "F")
			s.f.sync()
		}
		s.taken = (&voidClub{t: t, mem: s.mem}).ownSnapshot(s.f)
	} else {
		s.taken = s.f.writeSnapshotHLC(core, at, nil, s.f.frontiers(core)).path
	}
	s.choose([]*acl.Version{lost}, func() (*acl.Version, error) {
		// The folder had not brought a the keys of a device admitted there either.
		for _, putBack := range s.hideKeys(how == admitted) {
			defer putBack()
		}
		return s.unchanged()
	})
	return s
}

// hideKeys removes the key files of m and returns what puts them back.
func (s *lostAdminClub) hideKeys(hide bool) (putBack []func()) {
	s.t.Helper()
	files, err := s.mem.List(ctx, "keys/")
	if err != nil {
		s.t.Fatal(err)
	}
	for _, f := range files {
		if hide && strings.Contains(f.Path, s.m.dev.ID) {
			putBack = append(putBack, s.remove(f.Path))
		}
	}
	return putBack
}

// isForged reports whether n holds the value m made up.
func (n *node) isForged() bool {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Forged'`) > 0
}

// restsACL returns the ACL version the state of members.core of n rests on.
func (n *node) restsACL() int {
	n.t.Helper()
	return n.count(`SELECT COALESCE(rests_acl, 0) FROM sync_scopes WHERE scope = ?`, core)
}

// wouldRebuildFrom returns the snapshot n would rebuild members.core from, or "".
func (n *node) wouldRebuildFrom() string {
	n.t.Helper()
	defer n.eng.withKeys()()
	chain := n.club.Chain()
	b, _, err := n.eng.chooseBase(ctx, chain, nil, core, chain[len(chain)-1])
	if err != nil {
		n.t.Fatal(err)
	}
	if b == nil {
		return ""
	}
	return b.path
}

// wantAdmits lets n admit a new device, which has to start completely and without the
// made-up value.
func (s *lostAdminClub) wantAdmits(n *node) *node {
	s.t.Helper()
	e := newNode(s.t, "e", s.mem)
	if _, err := n.eng.Approve(ctx, e.dev.ID, n.request(e, acl.RoleBoard)); err != nil {
		s.t.Fatal(err)
	}
	n.finish(e)
	if rep := e.sync(); len(rep.Incomplete) != 0 || e.isForged() || e.count(`SELECT COUNT(*) FROM members`) == 0 {
		s.t.Errorf("new device: incomplete %v, started from %s, forged value %v", rep.Incomplete, e.coreBase(), e.isForged())
	}
	return e
}

// A new device does not get the made-up value from a device that never had it, also if
// the first snapshot of the club is gone. That one can prove nothing then, but its own
// state rests on a snapshot from before the fork: it needs no proof.
func TestLostAdminValueNotHandedOver(t *testing.T) {
	t.Parallel()
	for _, how := range []string{admitted, raised} {
		for issue, first := range map[snapIssue]bool{snapInvalid: true, snapUnchecked: false} {
			t.Run(fmt.Sprintf("%s, first snapshot there %v", how, first), func(t *testing.T) {
				t.Parallel()
				s := newLostAdminClub(t, how, true, "")
				if !first {
					s.remove(s.a.initialSnapshot(core)) // the one of m, which counts nowhere
					s.remove(s.a.initialSnapshot(core))
				}
				syncAll(s.a, s.d, s.b)
				if first {
					if got := s.d.issueOf(s.forged); got != snapInvalid {
						t.Errorf("snapshot of m: issue %d, want invalid", got)
					}
				}
				if got := s.d.issueOf(s.taken); got != issue {
					t.Errorf("snapshot of f: issue %d, want %d", got, issue)
				}
				s.wantAdmits(s.d)
			})
		}
	}
}

// Nor does a rebuild bring it, if the snapshot is the oldest one: neither on f, which
// left the branch, nor on d, which never followed it.
func TestLostAdminValueNotRebuilt(t *testing.T) {
	t.Parallel()
	for _, how := range []string{admitted, raised} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := newLostAdminClub(t, how, true, oldHLC)
			if rep := s.f.sync(); !slices.Contains(rep.Rebuilt, core) || s.f.isForged() {
				t.Errorf("f: rebuilt %v from %s, forged value %v", rep.Rebuilt, s.f.coreBase(), s.f.isForged())
			}
			syncAll(s.a, s.d)
			if got := s.d.wouldRebuildFrom(); got == "" || got == s.taken {
				t.Errorf("d would rebuild from %q", got)
			}
		})
	}
}

// Without the first snapshot nothing proves the one of f. f itself then waits with what
// it has, as its state stems from the lost branch, and goes on once it is back.
func TestLostAdminNoProofWaits(t *testing.T) {
	t.Parallel()
	s := newLostAdminClub(t, admitted, true, oldHLC)
	first := s.remove(s.a.periodicOf(core, s.a.dev.ID)[0])
	for range 2 {
		if rep := s.f.sync(); len(rep.Rebuilt) != 0 || !slices.Contains(rep.Incomplete, core) {
			t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
		}
	}
	first()
	if rep := s.f.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.f.isForged() {
		t.Errorf("rebuilt %v, incomplete %v, forged value %v", rep.Rebuilt, rep.Incomplete, s.f.isForged())
	}
}

// A device that started from such a snapshot with an app version without the rule
// checks it after the update. Without a proof it does not pass: the device goes on
// receiving, but hands the state to nobody.
func TestLostAdminValueInDueBase(t *testing.T) {
	t.Parallel()
	for _, first := range []bool{true, false} {
		t.Run(fmt.Sprintf("first snapshot there %v", first), func(t *testing.T) {
			t.Parallel()
			s := newLostAdminClub(t, admitted, true, oldHLC)
			syncAll(s.d)
			s.d.rebuildFrom(s.taken)
			putBack := func() {}
			if !first {
				putBack = s.remove(s.a.periodicOf(core, s.a.dev.ID)[0])
			}
			s.d.update()
			if !s.d.isForged() || s.d.basesDue() == 0 {
				t.Fatalf("forged value %v, %d due", s.d.isForged(), s.d.basesDue())
			}
			if !first {
				for range 2 {
					if rep := s.d.sync(); len(rep.Rebuilt)+len(s.d.pending()) != 0 || !slices.Contains(rep.Incomplete, core) || s.d.basesDue() != 1 {
						t.Fatalf("rebuilt %v, pending %+v, incomplete %v, %d due", rep.Rebuilt, s.d.pending(), rep.Incomplete, s.d.basesDue())
					}
				}
				e := newNode(t, "e", s.mem)
				if _, err := s.d.eng.Approve(ctx, e.dev.ID, s.d.request(e, acl.RoleBoard)); !errors.Is(err, ErrSnapshotUnchecked) {
					t.Errorf("approval: %v", err)
				}
				// It still receives.
				s.a.member(9, "After", "Update")
				s.a.sync()
				if s.d.sync(); !s.d.hasMember(9) {
					t.Error("d receives nothing")
				}
				putBack()
			}
			if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.d.isForged() || s.d.basesDue() != 0 {
				t.Fatalf("rebuilt %v, incomplete %v, forged value %v, %d due", rep.Rebuilt, rep.Incomplete, s.d.isForged(), s.d.basesDue())
			}
			s.wantAdmits(s.d)
		})
	}
}

// Nor does such a base vouch for anything if no check is due: it is no S0, and neither
// is a snapshot the device wrote from it used without a proof.
func TestLostAdminBaseVouchesForNothing(t *testing.T) {
	t.Parallel()
	s := newLostAdminClub(t, admitted, true, oldHLC)
	syncAll(s.d)
	s.d.rebuildFrom(s.taken)
	s.remove(s.a.periodicOf(core, s.a.dev.ID)[0])
	// A rebuild that something else asks for may still use it: there is no other one,
	// and its values are in the state already.
	if got := s.d.wouldRebuildFrom(); got != s.taken {
		t.Errorf("d would rebuild from %q, want its own base", got)
	}
	own, raw := s.d.sealSnapshot(core, "000000000003-0000", nil, s.d.frontiers(core))
	named := int(s.d.club.Head().ACL.Version)
	for rests, want := range map[int]snapIssue{named: snapUnchecked, 0: snapUnchecked, 1: snapOK} {
		s.d.exec(`UPDATE sync_scopes SET rests_acl = NULLIF(?, 0) WHERE scope = ?`, rests, core)
		if got := s.d.issueOf(own); got != want {
			t.Errorf("replay from a base that rests on %d: issue %d, want %d", rests, got, want)
		}
	}
	s.d.exec(`UPDATE sync_scopes SET rests_acl = ? WHERE scope = ?`, named, core)
	for rests, want := range map[int]snapIssue{named: snapUnchecked, 0: snapUnchecked, 1: snapOK} {
		s.d.exec(`INSERT OR REPLACE INTO sync_own_snapshots (path, scope, hash, assumed, rests_acl) VALUES (?, ?, ?, '{}', NULLIF(?, 0))`, own, core, wire.Hash(raw), rests)
		if got := s.d.issueOf(own); got != want {
			t.Errorf("own snapshot of a state that rests on %d: issue %d, want %d", rests, got, want)
		}
	}
}

// An honest club loses nothing. While the files are there, the snapshots of the lost
// branch pass by a replay, and nothing is rebuilt.
func TestLostAdminHonest(t *testing.T) {
	t.Parallel()
	for _, how := range []string{admitted, raised} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := newLostAdminClub(t, how, false, "")
			syncAll(s.a, s.d, s.b, s.f)
			for _, n := range []*node{s.a, s.b, s.d, s.f} {
				if got := n.issueOf(s.taken); got != snapOK {
					t.Errorf("%s: issue %d, want none", n.name, got)
				}
			}
			if sc := s.d.mustStart(core); sc.Snapshot == nil || sc.Snapshot.Path != s.taken {
				t.Errorf("checkpoint entry %+v, want the snapshot of f", sc)
			}
			e := s.wantAdmits(s.d)
			if e.coreBase() != s.taken || e.restsACL() != 1 {
				t.Errorf("the new device started from %s and rests on version %d", e.coreBase(), e.restsACL())
			}
			// As the base of a device that is due to be checked it passes too.
			s.d.rebuildFrom(s.taken)
			s.d.update()
			if rep := s.d.sync(); len(rep.Rebuilt)+len(rep.Incomplete) != 0 || s.d.basesDue() != 0 || s.d.coreBase() != s.taken {
				t.Errorf("rebuilt %v, incomplete %v, %d due, base %s", rep.Rebuilt, rep.Incomplete, s.d.basesDue(), s.d.coreBase())
			}
			if got := s.d.restsACL(); got != 1 {
				t.Errorf("the proof is forgotten: the state rests on version %d", got)
			}
			s.a.member(9, "After", "Fork")
			syncAll(s.a, s.b, s.d, s.f, e)
			converged(t, nil, s.a, s.b, s.d, s.f, e)
		})
	}
}

// Nor does one that lost the first snapshot and all others: a device whose state rests
// on a snapshot from before the fork writes new ones and approves, also if an app
// version without rests_acl had loaded that one.
func TestLostAdminHonestWithoutFirst(t *testing.T) {
	t.Parallel()
	for _, updated := range []string{"", "file there", "file gone"} {
		t.Run("updated "+updated, func(t *testing.T) {
			t.Parallel()
			s := newLostAdminClub(t, admitted, false, oldHLC)
			syncAll(s.d)
			first := s.a.periodicOf(core, s.a.dev.ID)[0]
			if updated == "file gone" {
				s.remove(first)
			}
			if updated != "" {
				s.d.update()
				s.d.sync()
			}
			if updated != "file gone" {
				s.remove(first)
			}
			s.remove(s.forged)
			if got := s.d.issueOf(s.taken); got != snapUnchecked {
				t.Errorf("snapshot of f: issue %d, want not checkable", got)
			}
			if got := s.d.restsACL(); got != 1 || s.d.basesDue() != 0 {
				t.Errorf("rests on version %d, %d due", got, s.d.basesDue())
			}
			e := s.wantAdmits(s.d)
			own := s.d.snapshotsBy(core, s.d.dev.ID)
			if len(own) != 1 || e.coreBase() != own[0] {
				t.Fatalf("snapshots of d %v, the new device started from %s", own, e.coreBase())
			}
			if n := s.d.count(`SELECT COUNT(*) FROM sync_own_snapshots WHERE path = ? AND rests_acl = 1`, own[0]); n != 1 {
				t.Error("it is not recorded what the snapshot of d rests on")
			}
		})
	}
}

// Where nobody could write snapshots only on the lost branch, and without a fork,
// nothing is replayed.
func TestLostAdminNoReplayOtherwise(t *testing.T) {
	t.Parallel()
	s := newLostAdminClub(t, admitted, false, oldHLC)
	s.d.refresh()
	if got := s.d.issueOf(s.taken); got != snapOK || len(s.d.eng.proofs) != 1 {
		t.Errorf("admin only there: issue %d, %d replays, want 1", got, len(s.d.eng.proofs))
	}
	for _, role := range []string{"", acl.RoleSecretary} {
		s := newBranchClub(t, acl.RoleCoach)
		if role != "" {
			lost := s.b.oldRaise(s.c, role)
			s.follow(s.b, s.c)
			s.choose([]*acl.Version{lost}, s.unchanged)
		}
		syncAll(s.a, s.d)
		path := s.a.writeSnapshot(core, 0, nil).path
		if got := s.d.issueOf(path); got != snapOK || len(s.d.eng.proofs) != 0 {
			t.Errorf("role %q: issue %d, %d replays", role, got, len(s.d.eng.proofs))
		}
	}
}

// A base without any frontier may hold made-up values as well. One that can only be a
// first snapshot of the club passes, also without its file.
func TestLostAdminEmptyBase(t *testing.T) {
	t.Parallel()
	s := newLostAdminClub(t, admitted, true, oldHLC)
	syncAll(s.d)
	empty, raw := s.f.sealSnapshot(core, "000000000003-0000", nil, map[string]segment.Frontier{})
	if got := s.d.issueOf(empty); got != snapInvalid {
		t.Errorf("issue %d, want invalid", got)
	}
	check := func(want baseVerdict) {
		t.Helper()
		defer s.d.eng.withKeys()()
		chain := s.d.club.Chain()
		lost, err := s.d.eng.lostBranches(ctx, chain)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.d.eng.fillRests(ctx, chain); err != nil {
			t.Fatal(err)
		}
		if got, _, err := s.d.eng.recheckBase(ctx, chain, lost, core); err != nil || got != want {
			t.Errorf("verdict %d, %v, want %d", got, err, want)
		}
	}
	first := s.d.coreBase()
	set := func(path, hash string) {
		s.d.exec(`UPDATE sync_scopes SET snapshot = ?, hash = ?, accepted = 'accepted', assumed = '{}', rests_acl = NULL, base_due = 1 WHERE scope = ?`, path, hash, core)
	}
	set(empty, wire.Hash(raw))
	check(baseLacks)
	s.remove(empty)
	check(baseUnknown)
	// Nor if it was never known which version it names.
	set(empty, wire.Hash(raw))
	check(baseUnknown)
	s.remove(first)
	set(first, "gone")
	check(baseFine)
}

// Only the fork of a branch the snapshot may stem from counts, and only if a device
// could write snapshots of the scope there and not in the version with the same number,
// or in the head while there is none.
func TestMayHoldForged(t *testing.T) {
	t.Parallel()
	s := newLostAdminClub(t, admitted, false, oldHLC)
	s.d.refresh()
	chain := s.d.club.Chain()
	lost, err := s.d.eng.lostVersions(ctx, chain)
	if err != nil || len(lost) != 1 {
		t.Fatalf("%d lost versions, %v", len(lost), err)
	}
	fork := lost[0].Version
	insert := func(change func(*acl.ACL)) {
		a := lost[0].ACL.Clone()
		change(a)
		body, err := a.Encode()
		if err != nil {
			t.Fatal(err)
		}
		s.d.exec(`DELETE FROM sync_acl_branches`)
		s.d.exec(`INSERT INTO sync_acl_branches (hash, version, body, sig) VALUES ('lost', ?, ?, x'00')`, a.Version, body)
	}
	// One above the head, whose branch left the chain at a version not known here.
	above := func(r string) func(*acl.ACL) {
		return func(a *acl.ACL) {
			prev := "unknown"
			a.Version, a.Prev, a.Device(s.m.dev.ID).Role = fork+9, &prev, r
		}
	}
	role := func(r string) func(*acl.ACL) { return func(a *acl.ACL) { a.Device(s.m.dev.ID).Role = r } }
	for name, c := range map[string]struct {
		change  func(*acl.ACL)
		scope   db.Scope
		version uint64 // of the snapshot
		want    uint64
	}{
		"admin there":                 {func(*acl.ACL) {}, core, fork, fork},
		"snapshot before the fork":    {func(*acl.ACL) {}, core, fork - 1, 0},
		"no admin":                    {role(acl.RoleSecretary), core, fork, 0},
		"revoked there":               {func(a *acl.ACL) { a.Device(s.m.dev.ID).Status = acl.StatusRevoked }, core, fork, 0},
		"admin that only reads":       {func(a *acl.ACL) { a.Roles[acl.RoleBoard][core] = acl.Read }, core, fork, 0},
		"that one in another scope":   {func(a *acl.ACL) { a.Roles[acl.RoleBoard][core] = acl.Read }, db.ScopeFinance, fork, fork},
		"new epoch there":             {func(a *acl.ACL) { a.Epochs[core], a.KeyChecks[core] = 2, append(a.KeyChecks[core], "other") }, core, fork, 0},
		"above the head":              {above(acl.RoleBoard), core, fork, fork},
		"above the head, no one else": {above(acl.RoleCoach), core, fork, 0},
	} {
		insert(c.change)
		if got, err := s.d.eng.mayHoldForged(ctx, chain, fork, &segment.SnapshotHeader{Scope: c.scope, Epoch: 1, ACLVersion: c.version}); err != nil || got != c.want {
			t.Errorf("%s: %d, %v, want %d", name, got, err, c.want)
		}
	}
	for _, c := range []struct {
		rests, fork uint64
		want        bool
	}{{0, 0, true}, {3, 0, true}, {0, 3, false}, {2, 3, true}, {3, 3, false}} {
		if got := restsBefore(c.rests, c.fork); got != c.want {
			t.Errorf("state that rests on %d, fork %d: %v", c.rests, c.fork, got)
		}
	}
	if en, ok := layout.Parse(s.taken); !ok || en.Epoch != 1 {
		t.Errorf("the snapshot of f has epoch %d: another one alone would make it invalid", en.Epoch)
	}
}
