package engine

import (
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// The tests of this file cover what a rebuild makes of erased values and of
// deletions whose row only comes with the segments behind the base.

// A purge that counts erased values this device had written, and its row was
// created by a segment that does not count any more: after the rebuild the
// purge waits, for good. The values do not come back from this device's own
// segments, neither into the history nor, if its segment is void, into the
// outbox and to the others.
func TestRebuildKeepsWaitingPurgeErased(t *testing.T) {
	for name, void := range map[string]bool{"own segment counts": false, "own segment void": true} {
		t.Run(name, func(t *testing.T) {
			openPurgeGate(t)
			s := newBranchClub(t, acl.RoleCoach)
			before := s.b.club.Head().ACL.Version
			v := s.b.oldRaise(s.c, acl.RoleBoard)
			s.follow(s.b, s.c, s.d)
			m := s.c.member(2, "Never", "Counts").ID
			s.follow(s.c, s.d)
			s.d.rename(m, 2, "Secret")
			s.d.sync()
			s.mem.Put(layout.SegmentPath(s.b.dev.ID, core, 1), s.b.craft(craft{scope: core, seq: 1, aclVersion: before, epoch: 1,
				ops: []op.Op{purgeOp("members", map[string]any{"id": m}, hlcAt(time.Now(), 9))}}))
			s.d.sync()
			const kept = `SELECT (SELECT COUNT(*) FROM sync_history WHERE op LIKE '%Secret%') + (SELECT COUNT(*) FROM sync_outbox WHERE op LIKE '%Secret%')`
			if s.d.count(`SELECT COUNT(*) FROM sync_field_clock WHERE purged = 1`) == 0 || s.d.count(kept) != 0 {
				t.Fatal("the purge was not applied")
			}
			if void { // d may not write there, and gets the right back later
				s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
				if _, err := s.a.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleBoard); err != nil {
					t.Fatal(err)
				}
			} else {
				s.choose([]*acl.Version{v}, s.unchanged)
			}
			for i := range 2 {
				s.d.sync()
				if s.d.has(m) || s.d.count(`SELECT COUNT(*) FROM sync_pending WHERE json_extract(op, '$.purge') IS NOT NULL`) != 1 {
					t.Fatalf("sync %d: member %v, waiting: %s", i, s.d.has(m), s.d.rows(`SELECT op, reason FROM sync_pending`))
				}
				if n := s.d.count(kept); n != 0 {
					t.Errorf("sync %d: %d copies of the erased values", i, n)
				}
			}
			if !s.d.settled() {
				t.Error("not settled")
			}
			s.a.sync()
			if got := s.a.voids(s.d, core) != ""; got != void {
				t.Errorf("void segment %v, want %v", got, void)
			}
			if void && s.a.count(kept) != 0 {
				t.Error("the erased values were sent again")
			}
			converged(t, nil, s.a, s.d)

			// While the purge waits, the next check after a change of branch
			// still knows that the values may be missing here. A change taken back
			// is in the outbox instead, with nothing left, and in no other copy.
			missing, err := s.d.eng.ownErasedMissing(ctx, core, ownSent{})
			if err != nil || missing == void {
				t.Errorf("missing values noticed: %v, %v", missing, err)
			}
			if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back = 3`); (n > 0) != void {
				t.Errorf("%d waiting changes with nothing left", n)
			}
			if n := s.d.count(`SELECT COUNT(*) FROM sync_pending WHERE op LIKE '%Secret%'`); void && n != 0 {
				t.Errorf("%d waiting copies of the erased values", n)
			}
		})
	}
}

// The base of a rebuild is older than a member somebody else created. This
// device's own deletion of it counts as soon as the rebuild is done, also if
// the sync ends right after it.
func TestRebuildAppliesOwnDeletionAtOnce(t *testing.T) {
	t.Parallel()
	s, bad := promoted(t)
	var m string
	if err := s.d.conn.QueryRow(`SELECT id FROM members WHERE number = 1`).Scan(&m); err != nil {
		t.Fatal(err)
	}
	if err := s.d.store.DeleteMember(ctx, m); err != nil {
		t.Fatal(err)
	}
	s.d.exec(`CREATE TRIGGER broken BEFORE UPDATE OF unread ON sync_scopes WHEN NEW.unread = 0 BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	s.d.refresh()
	if _, err := s.d.eng.Sync(ctx); err == nil {
		t.Fatal("sync succeeded")
	}
	if s.d.has(bad) || !s.d.has(m) {
		t.Fatalf("not rebuilt: %v, %v", s.d.has(bad), s.d.has(m))
	}
	if s.d.count(`SELECT COUNT(*) FROM members WHERE id = ? AND deleted_at IS NOT NULL`, m) != 1 {
		t.Error("the deleted member is back")
	}
	if n := s.d.count(`SELECT COUNT(*) FROM sync_pending WHERE scope = ?`, core); n != 0 {
		t.Errorf("%d changes wait", n)
	}
	s.d.exec(`DROP TRIGGER broken`)
	syncAll(s.d, s.a, s.b)
	converged(t, nil, s.a, s.b, s.d)
}
