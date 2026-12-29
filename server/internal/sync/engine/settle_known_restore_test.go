package engine

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// d corrects the membership years, sends that on a branch that loses, and erases the
// member before it loses the right to: only the rest of the change goes out again.
// Then d restores a backup from before the erasure. The erased years must not reach
// the others now either, whether the backup has the change or not, and all devices
// end up with the same data.
func TestSettleRestoredKeepsOwnErasure(t *testing.T) {
	openPurgeGate(t)
	for name, c := range map[string]struct{ clock, changed bool }{
		"backup before the change":                    {},
		"backup before the change, other clock epoch": {clock: true},
		"backup after the change":                     {changed: true},
		"backup after the change, other clock epoch":  {true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var backup string
			s, member := sentChange(t, c.clock, func(s *branchClub, member string) {
				if !c.changed {
					backup = s.d.backupOf()
				}
				s.d.adjust(member, 7)
			}, func(s *branchClub, member string) {
				if c.changed {
					backup = s.d.backupOf()
				}
				s.d.erase(member, "Musterfrau")
			})
			s.role(s.d, acl.RoleSecretary)
			nodes := []*node{s.a, s.b, s.d}
			syncAll(nodes...)
			wantCount(t, 1, nodes, hasYears, member, 5)

			s.d.mustRestore(backup)
			// Segment 1 with the whole change is void, and 2 with the rest counts.
			held := 0
			if c.changed {
				held = 1
			}
			if n := s.d.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ? AND json_extract(op, '$.set.years_adjust') = 7`, s.d.dev.ID); n != held {
				t.Fatalf("%d changes in the restored history, want %d", n, held)
			}
			syncAll(s.d, s.a, s.b, s.d)
			if got := s.a.voids(s.d, core); got != "1-1 no_write" {
				t.Errorf("void segments %q", got)
			}
			if !s.d.settled() || s.d.unsent() != 0 || len(s.d.missing()) != 0 {
				t.Errorf("settled %v, %d unsent, missing %v", s.d.settled(), s.d.unsent(), s.d.missing())
			}
			wantCount(t, 1, nodes, hasYears, member, 5)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_history WHERE json_extract(op, '$.set.years_adjust') = 7`)
			converged(t, nil, nodes...)
			if rep := s.d.sync(); rep.Written != 0 || len(rep.Rebuilt) != 0 {
				t.Errorf("%d segments written, %v rebuilt again", rep.Written, rep.Rebuilt)
			}
		})
	}
}
