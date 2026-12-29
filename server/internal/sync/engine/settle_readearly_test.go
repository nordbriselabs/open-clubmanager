package engine

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

const (
	readEarly = `SELECT COUNT(*) FROM sync_history WHERE read_early = 1`
	hasSeven  = `SELECT COUNT(*) FROM sync_history WHERE json_extract(op, '$.set.years_adjust') = 7`
)

// restWithErasure lets d correct the membership years of a member on a branch that
// loses (segment 1), erase the member and lose the right to, which leaves the rest of
// the change. d sends that with the final erasure of somebody else (segment 2, counts).
// Then it restores a backup that holds only segment 1. As in a note from before migration
// 61, nothing tells whether the first erasure was sent or what it took.
func restWithErasure(t *testing.T) (s *branchClub, member string) {
	t.Helper()
	var backup string
	s, member = sentChange(t, false, func(s *branchClub, member string) { s.d.adjust(member, 7) },
		func(s *branchClub, member string) {
			backup = s.d.backupOf()
			s.d.erase(member, "Musterfrau")
		})
	other := s.b.former(3, "Mustermann")
	syncAll(s.b, s.a, s.d)
	s.role(s.d, acl.RoleBoard)
	s.d.refresh()
	s.d.erase(other, "Mustermann")
	if rep := s.d.sync(); rep.Written != 1 || s.d.purgeOps() == 0 {
		t.Fatalf("%d segments written, %d erasures", rep.Written, s.d.purgeOps())
	}
	syncAll(s.a, s.b)
	wantCount(t, 1, []*node{s.a, s.b, s.d}, hasYears, member, 5)
	if n := s.d.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ?1 AND seq = 2 AND tbl = 'member_membership'
		AND json_extract(op, '$.set.created_at') IS NOT NULL AND json_extract(op, '$.set.years_adjust') IS NULL`, s.d.dev.ID); n != 1 {
		t.Fatalf("own history: %s", s.d.rows(`SELECT seq, op FROM sync_history WHERE device_id = ?`, s.d.dev.ID))
	}
	s.d.mustRestore(backup)
	s.d.exec(`UPDATE sync_undone_purges SET sent = NULL WHERE own = 1`)
	s.d.exec(`DELETE FROM sync_erased_changes`)
	if !s.d.holdsOwn(1) || s.d.holdsOwn(2) || s.d.count(hasSeven) != 1 {
		t.Fatal("not the backup with segment 1 only")
	}
	return s, member
}

// readEarlyOnly lets n read the segment with the erasure back, without settling.
func (n *node) readEarlyOnly() {
	n.t.Helper()
	n.refresh()
	defer n.eng.withKeys()()
	chain := n.club.Chain()
	n.eng.branches = branchCheck{}
	if err := n.eng.revalidate(ctx, chain, nil, &Report{}); err != nil {
		n.t.Fatal(err)
	}
	if done, _, err := n.eng.settleScope(ctx, chain, core); err != nil || done {
		n.t.Fatalf("settled %v, %v", done, err)
	}
	if !n.holdsOwn(2) || n.settled() || n.count(readEarly) == 0 {
		n.t.Fatalf("read back %v, settled %v, %d marked", n.holdsOwn(2), n.settled(), n.count(readEarly))
	}
}

// The years the person erased stay lost, although the segment with the rest of the
// change is in the history before the stream is settled, as it holds an erasure too.
func TestSettleReadEarlyKeepsOwnErasure(t *testing.T) {
	openPurgeGate(t)
	for name, before := range map[string]func(s *branchClub){
		"settled":       func(*branchClub) {},
		"rebuilt first": func(s *branchClub) { s.d.mustRebuild(s.b) },
		"restarted in between": func(s *branchClub) {
			s.d.readEarlyOnly()
			s.d.restart()
		},
		"rebuilt in between": func(s *branchClub) {
			s.d.readEarlyOnly()
			s.d.mustRebuild(s.b)
		},
		"restored a backup from in between": func(s *branchClub) {
			s.d.readEarlyOnly()
			backup := s.d.backupOf()
			s.d.sync()
			s.d.mustRestore(backup)
			if s.d.count(readEarly) == 0 {
				s.t.Fatal("the mark is gone")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member := restWithErasure(t)
			before(s)
			nodes := []*node{s.a, s.b, s.d}
			syncAll(s.d, s.a, s.b, s.d)
			wantCount(t, 1, nodes, hasYears, member, 5)
			wantCount(t, 0, nodes, hasSeven)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM members WHERE last_name = 'Mustermann'`)
			if !s.d.settled() || s.d.toSend() != 0 || len(s.d.missing()) != 0 || s.d.count(readEarly) != 0 {
				t.Errorf("settled %v, %d to send, missing %v, %d marked", s.d.settled(), s.d.toSend(), s.d.missing(), s.d.count(readEarly))
			}
			converged(t, nil, nodes...)
			if rep := s.d.sync(); rep.Written != 0 || len(rep.Rebuilt) != 0 {
				t.Errorf("%d segments written, %v rebuilt again", rep.Written, rep.Rebuilt)
			}
		})
	}
}
