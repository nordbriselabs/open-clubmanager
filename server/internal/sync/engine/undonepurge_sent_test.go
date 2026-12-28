package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// The tests of this file cover changes sent on a lost branch of the ACL whose
// row is erased for good, by this device or by another one, while they are on
// their way back into the outbox or wait there (takeBack).

// sentEdit lets d edit a member of former there, whose first name was Erika and
// whose membership was corrected by 5 years, on a branch that then loses: to
// Edited and 7. With clock set that branch raised the clock epoch. In the
// selected chain d may only read members.core, and nobody has synced yet.
func sentEdit(t *testing.T, clock bool, then func(s *branchClub, member string)) (s *branchClub, member string) {
	t.Helper()
	return sentChange(t, clock, func(s *branchClub, member string) {
		s.d.edit(member, 2, "Musterfrau", "Edited", nil)
		s.d.adjust(member, 7)
	}, then)
}

// sentChange is sentEdit with another change of d.
func sentChange(t *testing.T, clock bool, change, then func(s *branchClub, member string)) (s *branchClub, member string) {
	t.Helper()
	openPurgeGate(t)
	s = newBranchClub(t, acl.RoleCoach)
	member = s.b.former(2, "Musterfrau")
	s.b.adjust(member, 5)
	syncAll(s.b, s.a, s.d)
	var v *acl.Version
	if clock {
		v = s.b.raiseClock(s.mem, core)
	} else {
		var err error
		if v, err = s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard); err != nil {
			t.Fatal(err)
		}
	}
	s.follow(s.b, s.d)
	change(s, member)
	s.d.sync()
	if then != nil {
		then(s, member)
	}
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	return s, member
}

func (s *branchClub) role(n *node, role string) {
	s.t.Helper()
	if _, err := s.a.club.ChangeRole(ctx, n.dev.ID, role); err != nil {
		s.t.Fatal(err)
	}
}

const (
	hasName  = `SELECT COUNT(*) FROM members WHERE id = ? AND last_name = 'Musterfrau' AND first_name = ?`
	hasYears = `SELECT COUNT(*) FROM member_membership WHERE member_id = ? AND years_adjust = ?`
)

// The erasure was made offline after the edit was sent. As d is no admin any more,
// it is undone and only named (unsentpurge.go). The edit must not reach the others
// with the values it erased, also not once the erasure is gone.
func TestSettleSentEditWithWaitingOwnPurge(t *testing.T) {
	openPurgeGate(t)
	for name, clock := range map[string]bool{"same clock epoch": false, "other clock epoch": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member := sentEdit(t, clock, func(s *branchClub, member string) { s.d.erase(member, "Musterfrau") })
			s.role(s.d, acl.RoleSecretary)
			syncAll(s.d, s.a, s.b, s.d)
			nodes := []*node{s.a, s.b, s.d}
			wantCount(t, 1, nodes, hasName, member, "Erika")
			wantCount(t, 1, nodes, hasYears, member, 5)
			if !s.d.settled() || s.d.purgeOps() != 0 || s.d.unsent() != 0 || !slices.Contains(s.d.undone(), undoneMember(member, true)) {
				t.Errorf("settled %v, %d erasures, %d unsent, undone %+v", s.d.settled(), s.d.purgeOps(), s.d.unsent(), s.d.undone())
			}
			converged(t, nil, nodes...)
			// Nothing of the edit keeps the erased values here.
			if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE op LIKE '%Edited%'`); n != 0 {
				t.Errorf("%d waiting changes hold erased values", n)
			}
		})
	}
}

// A change that was sent and taken back waits, because d may not write. Then the
// final erasure of another admin takes its values. If that one stops counting
// later, the change is complete again: nothing of it is lost.
func TestTakenBackChangeSurvivesUndonePurge(t *testing.T) {
	openPurgeGate(t)
	// erased lets b erase the member, which d applies and a does not see, and
	// returns what makes a decide against it.
	revoked := func(s *branchClub, member string) func() {
		s.b.erase(member, "Musterfrau")
		syncAll(s.b, s.d)
		return func() {
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
				s.t.Fatal(err)
			}
		}
	}
	otherFork := func(s *branchClub, member string) func() {
		v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
		if err != nil {
			s.t.Fatal(err)
		}
		s.follow(s.b, s.d)
		s.b.erase(member, "Musterfrau")
		syncAll(s.b, s.d)
		return func() {
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.b, acl.RoleCoach), nil })
		}
	}
	for name, c := range map[string]struct {
		erase func(s *branchClub, member string) func()
		// sends: d may write while the erasure counts, so that what is left of
		// its changes goes out.
		sends bool
	}{
		"author revoked":              {revoked, false},
		"second fork":                 {otherFork, false},
		"author revoked, sent before": {revoked, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member := sentEdit(t, false, nil)
			syncAll(s.d, s.a, s.b)
			if !s.d.settled() || s.d.unsent() == 0 || s.d.first(member) != "Edited" {
				t.Fatalf("settled %v, %d unsent, name %s", s.d.settled(), s.d.unsent(), s.d.first(member))
			}
			undo := c.erase(s, member)
			if s.d.named("Musterfrau") != 0 || s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE op LIKE '%Edited%'`) != 0 {
				t.Fatal("the erasure was not applied")
			}
			if c.sends {
				s.role(s.d, acl.RoleSecretary)
				if rep := s.d.sync(); rep.Written != 1 {
					t.Fatalf("%d segments written", rep.Written)
				}
			}
			undo()

			// While d cannot read its own segment, the values would be lost: the
			// scope waits.
			putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
			for range 2 {
				if rep := s.d.sync(); !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 || s.d.named("Musterfrau") != 0 {
					t.Errorf("incomplete %v, rebuilt %v, %d named", rep.Incomplete, rep.Rebuilt, s.d.named("Musterfrau"))
				}
			}
			putBack()
			s.d.sync()
			wantCount(t, 1, []*node{s.d}, hasName, member, "Edited")
			wantCount(t, 1, []*node{s.d}, hasYears, member, 7)

			s.role(s.d, acl.RoleSecretary)
			syncAll(s.d, s.a)
			nodes := []*node{s.d, s.a}
			wantCount(t, 1, nodes, hasName, member, "Edited")
			wantCount(t, 1, nodes, hasYears, member, 7)
			if s.d.unsent() != 0 || len(s.d.missing()) != 0 {
				t.Errorf("%d unsent, missing %v", s.d.unsent(), s.d.missing())
			}
			converged(t, nil, nodes...)
		})
	}
}

// While the erasure counts, a taken-back change with nothing left is no change
// that waits: it is not counted and holds no snapshot back.
func TestTakenBackChangeWithNothingLeft(t *testing.T) {
	s, member := sentEdit(t, false, nil)
	syncAll(s.d, s.a, s.b)
	s.b.erase(member, "Musterfrau")
	syncAll(s.b, s.a, s.d)
	empty := func(want int) {
		t.Helper()
		if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE op LIKE '%"set":{}%'`); n != want {
			t.Fatalf("%d entries with nothing left, want %d: %s", n, want, s.d.rows(`SELECT op FROM sync_outbox`))
		}
	}
	// The correction of the membership years also set created_at, which stays.
	empty(1)
	if areas, err := UnsentAreas(ctx, s.d.conn, s.d.club.Head(), s.d.dev.ID); err != nil || !slices.Equal(areas, []UnsentArea{{core, 1}}) {
		t.Errorf("unsent areas %+v, %v", areas, err)
	}
	s.role(s.d, acl.RoleBoard)
	s.d.eng.SnapshotSegments = 1
	rep := s.d.sync()
	if rep.Written != 1 || rep.Unwritten != 0 || !slices.Contains(rep.Snapshots, core) {
		t.Errorf("written %d, not written %d, snapshots %v", rep.Written, rep.Unwritten, rep.Snapshots)
	}
	empty(2)
	if rep := s.d.sync(); rep.Written != 0 || rep.Unwritten != 0 {
		t.Errorf("written %d, not written %d again", rep.Written, rep.Unwritten)
	}
	syncAll(s.a, s.b)
	converged(t, nil, s.a, s.b, s.d)
}

// A backup made before the first sync holds changes that were sent since. If
// their row is erased after the restore, before they are recognised as sent,
// they are recognised without the erased values and not sent twice.
func TestRestoredOutboxOfErasedRowNotSentTwice(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	syncAll(s.d, s.a)
	m, err := s.d.store.CreateMember(ctx, store.MemberInput{Number: 2, FirstName: "Erika", LastName: "Musterfrau", Comment: ptrTo("Synthetic"),
		ExitDate: ptrTo(time.Now().AddDate(0, 0, -2))})
	if err != nil {
		t.Fatal(err)
	}
	backup := s.d.backupOf()
	syncAll(s.d, s.a)
	s.d.mustRestore(backup)
	s.d.erase(m.ID, "Musterfrau")
	syncAll(s.d, s.a, s.b, s.d)
	if twice := s.d.rows(`SELECT hlc, group_concat(op, ' ') FROM sync_history WHERE device_id = ? GROUP BY hlc HAVING COUNT(*) > 1`, s.d.dev.ID); twice != "" {
		t.Errorf("sent twice: %s", twice)
	}
	if s.d.unsent() != 0 || s.a.named("Musterfrau") != 0 {
		t.Errorf("%d unsent, %d named on a", s.d.unsent(), s.a.named("Musterfrau"))
	}
	converged(t, nil, s.d, s.a, s.b)
}

// What an own segment that counts holds is what the others have, also if an
// earlier void one holds the same change with more: the history gets the values
// of its own segment only.
func TestOwnOpsBySegment(t *testing.T) {
	s, member := sentEdit(t, false, nil)
	syncAll(s.d, s.a, s.b)
	s.role(s.d, acl.RoleSecretary)
	s.d.exec(`UPDATE sync_outbox SET op = json_remove(op, '$.set.first_name') WHERE json_extract(op, '$.t') = 'members'`)
	s.d.sync()
	own, err := func() (ownSent, error) {
		defer s.d.eng.withKeys()()
		return s.d.eng.ownOps(ctx, s.d.club.Chain(), core)
	}()
	if err != nil {
		t.Fatal(err)
	}
	pk := op.EncodePK(map[string]any{"id": member})
	seen := 0
	for ref, o := range own.at {
		if o.T != "members" || op.EncodePK(o.PK) != pk {
			continue
		}
		seen++
		if _, ok := o.Set["first_name"]; ok != (ref.seq == 1) {
			t.Errorf("segment %d: %v", ref.seq, o.Set)
		}
		// Whichever copy waits, only the segment it was taken back from has all.
		if whole, ok := takenBackOp(outboxEntry{op: o, from: 1}, own); !ok || whole.Set["first_name"] != "Edited" {
			t.Errorf("taken back: %v, %v", whole.Set, ok)
		}
		if _, ok := takenBackOp(outboxEntry{op: o, from: 3}, own); ok || own.read[3] {
			t.Error("complete without its segment")
		}
	}
	if seen != 2 {
		t.Errorf("%d copies, want 2", seen)
	}
}

// A change taken back by an app version that did not mark it yet is marked when
// the stream is settled again (migration 56).
func TestTakenBackChangeMarkedLater(t *testing.T) {
	s, _ := sentEdit(t, false, nil)
	syncAll(s.d, s.a, s.b)
	waiting := s.d.unsent()
	s.d.exec(`UPDATE sync_outbox SET taken_back = 0`)
	s.d.exec(`UPDATE sync_streams SET own_checked = 0`)
	before := s.d.rows(`SELECT seq, op, clock_epoch FROM sync_outbox ORDER BY seq`)
	s.d.sync()
	if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back = 1`); n != waiting || n == 0 || !s.d.settled() {
		t.Errorf("%d of %d marked, settled %v", n, waiting, s.d.settled())
	}
	if s.d.rows(`SELECT seq, op, clock_epoch FROM sync_outbox ORDER BY seq`) != before {
		t.Error("the changes themselves changed")
	}
}

// A new row whose key somebody else used too: d corrected the membership years on
// the lost branch, and b did on the selected one before it erased the member. The
// correction waits without the years, not with an empty value (issue #747). It is
// complete again if the erasure stops counting, also if what was left of it was
// sent meanwhile.
func TestTakenBackNewRow(t *testing.T) {
	openPurgeGate(t)
	for name, sends := range map[string]bool{"waited": false, "sent in between": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleCoach)
			member := s.b.former(2, "Musterfrau")
			syncAll(s.b, s.a, s.d)
			v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
			if err != nil {
				t.Fatal(err)
			}
			s.follow(s.b, s.d)
			s.d.adjust(member, 7)
			s.d.sync()
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
			syncAll(s.d, s.a, s.b)
			s.b.adjust(member, 3)
			s.b.erase(member, "Musterfrau")
			syncAll(s.b, s.d)
			if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back = 2 AND json_type(op, '$.set.years_adjust') IS NULL`); n != 1 {
				t.Fatalf("outbox: %s", s.d.rows(`SELECT taken_back, op FROM sync_outbox`))
			}
			if sends {
				s.role(s.d, acl.RoleSecretary)
				if rep := s.d.sync(); rep.Written != 1 {
					t.Fatalf("%d segments written", rep.Written)
				}
			}
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			s.d.sync()
			if !sends {
				s.role(s.d, acl.RoleSecretary)
			}
			syncAll(s.d, s.a)
			nodes := []*node{s.d, s.a}
			wantCount(t, 1, nodes, hasYears, member, 7)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_pending`)
			converged(t, nil, nodes...)
		})
	}
}

// If the segment of a void change opens neither with a key of the selected chain
// nor with one of the lost branch, only the history holds the change. It goes
// back unmarked: no rebuild waits for a file that cannot help. With the key the
// entry names the segment.
func TestTakenBackChangeOfUnreadableSegment(t *testing.T) {
	t.Parallel()
	for name, key := range map[string]bool{"no key": false, "key of the lost branch": true} {
		t.Run(name, func(t *testing.T) { testUnreadableSegment(t, key) })
	}
}

func testUnreadableSegment(t *testing.T, key bool) {
	t.Helper()
	s := newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.sync()
	member := s.b.member(2, "Other", "Key").ID
	s.b.sync()
	s.choose(s.b.club.Chain()[before:], func() (*acl.Version, error) { return s.a.lowerRole(s.b, acl.RoleCoach), nil })
	marked := s.b.unsent
	if !key {
		s.dropKey(s.b, 2)
		marked = func() int { return 0 }
	}
	s.b.sync()
	if !s.b.settled() || s.b.unsent() == 0 || !s.b.has(member) || s.b.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back != 0`) != marked() {
		t.Errorf("settled %v, outbox %s", s.b.settled(), s.b.rows(`SELECT taken_back, op FROM sync_outbox`))
	}
}
