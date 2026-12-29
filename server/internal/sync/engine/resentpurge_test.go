package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// The tests of this file cover final erasures this device had sent on a branch of the
// ACL that lost, while it is an admin in the head (#799). They go out again only if it
// was one ever since the version their segment names.

// sentErasure returns a club in which d, an admin, has renamed a member and erased it for
// good on b's branch, in segments with an epoch the selected chain does not have. before
// runs before the fork, onLost on b's branch after the segments, and selected on a's
// branch, which wins. All but before may be nil. d has not synced since. lost is the
// version the segments name.
func sentErasure(t *testing.T, before func(s *branchClub), onLost func(s *branchClub) *acl.Version, selected func(s *branchClub)) (s *notedErasure, lost *acl.Version) {
	t.Helper()
	openPurgeGate(t)
	s = &notedErasure{branchClub: newBranchClub(t, acl.RoleCoach)}
	s.erased = s.d.former(2, "Musterfrau")
	syncAll(s.d, s.a, s.b)
	if before != nil {
		before(s.branchClub)
		syncAll(s.d, s.a, s.b)
	}
	lost, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	s.d.edit(s.erased, 2, "Musterfrau", "Edited", nil)
	s.d.sync()
	s.other = s.d.member(3, "Other", "Change").ID
	s.d.erase(s.erased, "Musterfrau")
	s.d.sync()
	s.sent = s.d.backupOf()
	versions := []*acl.Version{lost}
	if onLost != nil {
		versions = append(versions, onLost(s.branchClub))
		s.d.sync()
	}
	if s.d.purgeOps() != 1 || s.d.unsent() != 0 {
		t.Fatalf("%d erasures, %d unsent", s.d.purgeOps(), s.d.unsent())
	}
	s.choose(versions, s.unchanged)
	if selected != nil {
		selected(s.branchClub)
	}
	return s, lost
}

func lostAndBack(s *branchClub) {
	s.t.Helper()
	s.a.lowerRole(s.d, acl.RoleSecretary)
	s.admin(s.d)
}

func lostThere(s *branchClub) *acl.Version {
	s.t.Helper()
	return s.b.lowerRole(s.d, acl.RoleSecretary)
}

// d lost the right to administer after it had sent the erasure and is an admin now. The
// erasure needs a new confirmation, whatever happens then.
func TestSentPurgeExpires(t *testing.T) {
	openPurgeGate(t)
	for name, c := range map[string]struct {
		onLost   func(s *branchClub) *acl.Version
		selected func(s *branchClub)
		restored bool
	}{
		"on the selected branch":           {selected: lostAndBack},
		"on the lost branch":               {onLost: lostThere},
		"on the lost branch, then restore": {onLost: lostThere, restored: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _ := sentErasure(t, nil, c.onLost, c.selected)
			if c.restored {
				s.restore(s.sent)
			}
			syncAll(s.d, s.a, s.b, s.d)
			s.wantOnlyNoted()
			s.d.restart()
			syncAll(s.d, s.a, s.b)
			s.wantOnlyNoted()
			// Another change of branch, with d as an admin on both.
			v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
			if err != nil {
				t.Fatal(err)
			}
			s.d.sync()
			s.choose([]*acl.Version{v}, s.unchanged)
			syncAll(s.d, s.a, s.b, s.d)
			s.wantOnlyNoted()
			if t.Failed() {
				return
			}
			s.d.erase(s.erased, "Musterfrau")
			s.wantGone()
		})
	}
}

// While a value the erasure took cannot be read back, the scope cannot be rebuilt. The
// erasure stays applied here, also after a restart, and nothing goes out.
func TestSentPurgeExpiredNotPossible(t *testing.T) {
	openPurgeGate(t)
	for name, block := range map[string]func(s *notedErasure) (unblock func()){
		"own file missing": func(s *notedErasure) func() {
			return s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
		},
		"value in no file": func(s *notedErasure) func() {
			clock := hlcAt(time.Now().Add(-time.Hour), 1)
			s.d.exec(`INSERT INTO sync_history (scope, device_id, seq, tbl, pk, clock_epoch, hlc, op) VALUES (?1, ?2, 2, 'members', json_object('id', ?3), 1, ?4,
				json_object('t', 'members', 'pk', json_object('id', ?3), 'hlc', ?4, 'set', json_object('comment', NULL)))`, core, s.d.dev.ID, s.erased, clock)
			return func() { s.d.exec(`DELETE FROM sync_history WHERE hlc = ?`, clock) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _ := sentErasure(t, nil, lostThere, nil)
			unblock := block(s)
			for range 2 {
				rep := s.d.sync()
				if s.d.purgeOps() != 1 || s.d.unsent() != 0 || s.d.settled() || len(rep.Snapshots) != 0 {
					t.Errorf("%d erasures, %d unsent, settled %v, snapshots %v", s.d.purgeOps(), s.d.unsent(), s.d.settled(), rep.Snapshots)
				}
				if name == "value in no file" && !slices.Contains(rep.Incomplete, core) {
					t.Errorf("incomplete %v", rep.Incomplete)
				}
				s.a.sync()
				wantCount(t, 1, []*node{s.a}, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
				s.d.restart()
			}
			unblock()
			syncAll(s.d, s.a, s.b, s.d)
			s.wantOnlyNoted()
		})
	}
}

// The erasure is back in the outbox and d loses the right before it goes out.
func TestSentPurgeExpiresInOutbox(t *testing.T) {
	s, _ := sentErasure(t, nil, nil, nil)
	s.d.settleOnly(false)
	s.d.wantUndone()
	lostAndBack(s.branchClub)
	syncAll(s.d, s.a, s.b, s.d)
	s.wantOnlyNoted()
	s.d.erase(s.erased, "Musterfrau")
	s.wantGone()
}

// d was an admin all the time since. The erasure waits in the outbox with the version its
// segment names, and goes out, also if that segment does not count again.
func TestSentPurgeOfAdminIsSentAgain(t *testing.T) {
	openPurgeGate(t)
	for name, before := range map[string]func(s *branchClub){
		"always an admin": nil,
		"no admin on a branch left before": func(s *branchClub) {
			v := s.b.lowerRole(s.d, acl.RoleSecretary)
			s.d.sync()
			s.choose([]*acl.Version{v}, s.unchanged)
		},
	} {
		for then, next := range map[string]func(t *testing.T, s *notedErasure){
			"sent": func(*testing.T, *notedErasure) {},
			"void once more": func(t *testing.T, s *notedErasure) {
				syncAll(s.a, s.b)
				v, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil)
				if err != nil {
					t.Fatal(err)
				}
				if rep := s.d.sync(); rep.Written != 1 || s.d.toSend() != 0 {
					t.Fatalf("%d segments written, %d unsent", rep.Written, s.d.toSend())
				}
				s.choose([]*acl.Version{v}, s.unchanged)
				s.d.sync()
				if got := s.d.voids(s.d, core); got != "2-4 wrong_epoch" {
					t.Fatalf("void %q", got)
				}
			},
		} {
			t.Run(name+", "+then, func(t *testing.T) {
				t.Parallel()
				s, lost := sentErasure(t, before, nil, nil)
				s.d.settleOnly(false)
				if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE json_extract(op, '$.purge') IS NOT NULL AND purge_acl = ?`, lost.Hash()); n != 1 {
					t.Errorf("outbox: %s", s.d.rows(`SELECT op, purge_acl, purge_left FROM sync_outbox`))
				}
				s.d.wantUndone()
				next(t, s)
				s.wantGone()
			})
		}
	}
}

// Which version a void segment was written under, by what d knows.
func TestSentUnder(t *testing.T) {
	version := func(number, epoch uint64, role string, accepted bool) leftVersion {
		return leftVersion{version: number, accepted: accepted, ACL: &acl.ACL{Roles: acl.DefaultRoles(), Epochs: map[db.Scope]uint64{core: epoch},
			Devices: []acl.Device{{DeviceID: "x", Role: role, Status: acl.StatusActive}}}}
	}
	fits := version(4, 2, acl.RoleBoard, true)
	for name, c := range map[string]struct {
		left map[string]leftVersion
		want string
	}{
		"none known":         {nil, ""},
		"one":                {map[string]leftVersion{"v": fits}, "v"},
		"another number":     {map[string]leftVersion{"v": version(5, 2, acl.RoleBoard, true)}, ""},
		"another epoch":      {map[string]leftVersion{"v": version(4, 1, acl.RoleBoard, true)}, ""},
		"no admin there":     {map[string]leftVersion{"v": version(4, 2, acl.RoleSecretary, true)}, ""},
		"never accepted":     {map[string]leftVersion{"v": version(4, 2, acl.RoleBoard, false)}, ""},
		"two":                {map[string]leftVersion{"v": fits, "w": version(4, 2, acl.RoleBoard, false)}, ""},
		"one of two fits":    {map[string]leftVersion{"v": fits, "w": version(4, 1, acl.RoleBoard, true), "u": version(5, 2, acl.RoleBoard, true)}, "v"},
		"one cannot be read": {map[string]leftVersion{"v": fits, "w": {version: 4}}, ""},
		"another unreadable": {map[string]leftVersion{"v": fits, "w": {version: 3}}, "v"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := sentUnder(c.left, "x", core, segmentNames{4, 2}); got != c.want {
				t.Errorf("sent under %q, want %q", got, c.want)
			}
		})
	}
}

// The number the segment names tells the version only if d knows exactly one with it
// under which it can have written the segment.
func TestSentPurgeOfUnclearVersion(t *testing.T) {
	openPurgeGate(t)
	for name, change := range map[string]string{
		"unknown":        `DELETE FROM sync_acl_branches WHERE hash = ?`,
		"another one":    `INSERT INTO sync_acl_branches (hash, version, body, sig) SELECT 'sha256:other', version, body, sig FROM sync_acl_branches WHERE hash = ?`,
		"unreadable one": `INSERT INTO sync_acl_branches (hash, version, body, sig) SELECT 'sha256:other', version, x'00', sig FROM sync_acl_branches WHERE hash = ?`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, lost := sentErasure(t, nil, nil, nil)
			s.d.refresh()
			s.d.exec(change, lost.Hash())
			if _, err := s.d.eng.Sync(ctx); err != nil {
				t.Fatal(err)
			}
			s.d.exec(`DELETE FROM sync_acl_branches WHERE hash = 'sha256:other'`)
			syncAll(s.d, s.a, s.b, s.d)
			s.wantOnlyNoted()
			s.d.erase(s.erased, "Musterfrau")
			s.wantGone()
		})
	}
}
