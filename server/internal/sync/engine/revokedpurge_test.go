package engine

import (
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// The tests of this file cover final erasures of another device that stop counting
// because that device was revoked with a cutoff before them (issue #749). The
// devices know no lost branch of the ACL then, but the erasure took the values from
// their own history all the same.

// cutoffsAt returns the cutoffs that end the streams of author where n has read them.
func (n *node) cutoffsAt(author *node) map[db.Scope]acl.Cutoff {
	n.t.Helper()
	out := map[db.Scope]acl.Cutoff{}
	for _, s := range db.Scopes {
		if !n.club.Head().Perm(author.dev.ID, s).CanWrite() {
			continue
		}
		pos, err := n.eng.position(ctx, author.dev.ID, s)
		if err != nil {
			n.t.Fatal(err)
		}
		c := acl.Cutoff{Seq: pos.seq}
		if pos.seq > 0 {
			c.Hash = &pos.hash
		}
		out[s] = c
	}
	return out
}

// revokeAt lets n revoke author with the given cutoffs.
func (n *node) revokeAt(author *node, cutoffs map[db.Scope]acl.Cutoff) *acl.Version {
	n.t.Helper()
	v, err := n.club.Revoke(ctx, author.dev.ID, cutoffs)
	if err != nil {
		n.t.Fatal(err)
	}
	return v
}

const (
	// ownNames counts the copies of the member's name in the own history.
	ownNames = `SELECT COUNT(*) FROM sync_history WHERE device_id = ? AND tbl = 'members' AND json_extract(op, '$.set.last_name') = 'Musterfrau'`
	// blankNames counts the empty ones, sent or to be sent.
	blankNames = `SELECT COUNT(*) FROM (SELECT op FROM sync_history UNION ALL SELECT op FROM sync_outbox)
		WHERE json_extract(op, '$.set.last_name') = '' OR json_extract(op, '$.set.first_name') = ''`
)

// a made the member, b erased it for good, and a revokes b with a cutoff before
// that. The member is back in full on every device, also in a's own history, and
// stays so. While a cannot read its own segment, its scopes wait. The same holds if
// a knows a lost branch whose data was checked long ago.
func TestRevokedPurgeGivesOwnValuesBack(t *testing.T) {
	openPurgeGate(t)
	for name, c := range map[string]struct{ missing, fork bool }{
		"own segment there":                     {},
		"own segment missing":                   {missing: true},
		"own segment missing after an old fork": {missing: true, fork: true},
	} {
		missing := c.missing
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleCoach)
			if c.fork {
				v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
				if err != nil {
					t.Fatal(err)
				}
				s.choose([]*acl.Version{v}, s.unchanged)
				syncAll(s.a, s.b, s.d)
			}
			member := s.a.former(2, "Musterfrau")
			s.a.adjust(member, 5)
			syncAll(s.a, s.b, s.d)
			cutoffs := s.a.cutoffsAt(s.b)
			s.b.erase(member, "Musterfrau")
			syncAll(s.b, s.a, s.d)
			wantCount(t, 0, []*node{s.a, s.b, s.d}, hasName, member, "Erika")
			wantCount(t, 0, []*node{s.a}, ownNames, s.a.dev.ID)
			_, own := s.a.stream(s.a.dev.ID, core)
			s.a.revokeAt(s.b, cutoffs)

			if missing {
				putBack := s.remove(layout.SegmentPath(s.a.dev.ID, core, uint64(own)))
				before := s.a.dump()
				for range 2 {
					rep := s.a.sync()
					if !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 || rep.Written != 0 ||
						!slices.ContainsFunc(rep.Starts, func(st ScopeStart) bool { return st.Scope == core && st.Reason == StartRebuildBehind }) {
						t.Errorf("incomplete %v, rebuilt %v, %d written, starts %+v", rep.Incomplete, rep.Rebuilt, rep.Written, rep.Starts)
					}
					if s.a.pending()[core].reason != StartRebuildBehind || s.a.dump() != before {
						t.Errorf("pending %+v, or the data changed", s.a.pending())
					}
				}
				putBack()
			}
			syncAll(s.a, s.d)
			nodes := []*node{s.a, s.d}
			check := func(when string) {
				t.Helper()
				t.Log(when)
				wantCount(t, 1, nodes, hasName, member, "Erika")
				wantCount(t, 1, nodes, hasYears, member, 5)
				wantCount(t, 0, nodes, blankNames)
				wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_rebuild_pending`)
				if s.a.count(ownNames, s.a.dev.ID) == 0 {
					t.Error("the own history lacks the name")
				}
				converged(t, nil, nodes...)
			}
			check("rebuilt")
			// Both are admin devices that had applied the erasure.
			for _, n := range nodes {
				if got := n.undone(); !slices.Contains(got, undoneMember(member, false)) {
					t.Errorf("%s: undone erasures %+v", n.name, got)
				}
			}

			s.a.exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES (?1, ?2, ?1, ?3)`, core, s.b.dev.ID, StartRebuildFailed)
			if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) {
				t.Fatalf("not rebuilt again: %+v", rep)
			}
			check("rebuilt again")
		})
	}
}

// The cutoff lies behind the erasure, but before another change of b: the rebuild
// for that leaves the member erased everywhere. It needs no own values then, so it
// does not wait for the own segment.
func TestRevokedPurgeThatCounts(t *testing.T) {
	openPurgeGate(t)
	for name, missing := range map[string]bool{"own segment there": false, "own segment missing": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleCoach)
			member := s.a.former(2, "Musterfrau")
			syncAll(s.a, s.b, s.d)
			s.b.erase(member, "Musterfrau")
			syncAll(s.b, s.a, s.d)
			cutoffs := s.a.cutoffsAt(s.b)
			late := s.b.member(3, "Too", "Late").ID
			syncAll(s.b, s.a, s.d)
			_, own := s.a.stream(s.a.dev.ID, core)
			s.a.revokeAt(s.b, cutoffs)
			if missing {
				s.remove(layout.SegmentPath(s.a.dev.ID, core, uint64(own)))
			}
			if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 {
				t.Errorf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
			}
			syncAll(s.d, s.a)
			nodes := []*node{s.a, s.d}
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM members WHERE id = ? OR last_name = 'Musterfrau'`, late)
			wantCount(t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND deleted_at IS NOT NULL`, member)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_history WHERE op LIKE '%Musterfrau%'`)
			for _, n := range nodes {
				n.wantUndone()
			}
			converged(t, nil, nodes...)
		})
	}
}

// After such a rebuild the own segment gets void, because another branch of the ACL
// is selected, and its key is missing: the change goes back into the outbox from
// the history (takeBack). It arrives with the values, not with empty ones that
// overwrite those of the others.
func TestRevokedPurgeThenVoidSegmentWithoutKey(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleBoard)
	member := s.a.former(2, "Musterfrau")
	syncAll(s.a, s.b, s.c, s.d)
	// Two versions, as the selected branch needs the first one to revoke b. In the
	// second one d may not write there, so its segment naming that number is void.
	var lost []*acl.Version
	for range 2 {
		v, err := s.c.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
		if err != nil {
			t.Fatal(err)
		}
		lost = append(lost, v)
	}
	s.follow(s.c, s.b, s.d)
	s.d.edit(member, 2, "Musterfrau", "Edited", nil)
	s.follow(s.d, s.c, s.b)
	cutoffs := s.c.cutoffsAt(s.b)
	s.b.erase(member, "Musterfrau")
	s.follow(s.b, s.d)
	if s.d.named("Musterfrau") != 0 {
		t.Fatal("d did not apply the erasure")
	}
	lost = append(lost, s.c.revokeAt(s.b, cutoffs))
	s.d.sync()
	if n := s.d.count(`SELECT COUNT(*) FROM sync_acl_branches`); n != 0 {
		t.Fatalf("d knows %d versions of another branch", n)
	}
	wantCount(t, 1, []*node{s.d}, hasName, member, "Edited")

	s.choose(lost, func() (*acl.Version, error) {
		s.a.revoke(s.b)
		s.a.lowerRole(s.d, acl.RoleCoach)
		return s.unchanged()
	})
	// The data of the others is checked first, with the key.
	putFile := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
	s.d.sync()
	putFile()
	s.dropKey(s.d, 1)
	s.d.sync()
	if !s.d.settled() || s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_from = 1`) == 0 {
		t.Fatalf("not taken back: settled %v, outbox %s", s.d.settled(), s.d.takenBack())
	}
	wantCount(t, 0, []*node{s.d}, blankNames)
	s.role(s.d, acl.RoleSecretary)
	syncAll(s.d, s.a)
	nodes := []*node{s.a, s.d}
	wantCount(t, 1, nodes, hasName, member, "Edited")
	wantCount(t, 0, nodes, blankNames)
	if s.d.unsent() != 0 {
		t.Errorf("unsent: %s", s.d.takenBack())
	}
	converged(t, nil, nodes...)
}
