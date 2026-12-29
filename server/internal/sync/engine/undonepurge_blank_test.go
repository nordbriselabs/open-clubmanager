package engine

import (
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// The tests of this file cover what is sent again of a row whose final erasure
// on a lost branch of the ACL does not count: the erasure took the values of the
// changes that were still waiting (scrubTraces), and the erased ones must not
// overwrite what the others have.

// lostErasure creates a club and lets d, an admin on the lost branch only, run
// before (synced to everybody) and onBranch, which may publish further versions
// and returns them. In the selected chain d gets role.
func lostErasure(t *testing.T, role string, before func(s *branchClub), onBranch func(s *branchClub) []*acl.Version) *branchClub {
	t.Helper()
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	before(s)
	syncAll(s.d, s.a, s.b)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	lost := append([]*acl.Version{v}, onBranch(s)...)
	s.d.sync()
	s.choose(lost, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	if _, err := s.a.club.ChangeRole(ctx, s.d.dev.ID, role); err != nil {
		t.Fatal(err)
	}
	syncAll(s.d, s.a, s.b)
	return s
}

// edit changes the first name and the comment of a member of former.
func (n *node) edit(member string, number int, last, first string, comment *string) {
	n.t.Helper()
	in := store.MemberInput{Number: number, FirstName: first, LastName: last, Comment: comment, ExitDate: ptrTo(time.Now().AddDate(0, 0, -2))}
	if _, err := n.store.UpdateMember(ctx, member, in); err != nil {
		n.t.Fatal(err)
	}
}

func (n *node) adjust(member string, years int) {
	n.t.Helper()
	if err := n.store.SetMembershipAdjust(ctx, member, years); err != nil {
		n.t.Fatal(err)
	}
}

// wantCount fails unless the query counts want rows on each of the nodes.
func wantCount(t *testing.T, want int, nodes []*node, query string, args ...any) {
	t.Helper()
	for _, n := range nodes {
		if got := n.count(query, args...); got != want {
			t.Errorf("%s: %d rows, want %d: %s", n.name, got, want, query)
		}
	}
}

// An edit and the erasure can wait together and still end up in different
// segments: if they belong to different versions of the ACL, or if one segment
// would be too large. The edit without its values overwrites nothing then either.
func TestSettleOwnPurgeEditInEarlierSegment(t *testing.T) {
	openPurgeGate(t)
	for name, between := range map[string]func(s *branchClub, other string) []*acl.Version{
		"other acl version": func(s *branchClub, _ string) []*acl.Version {
			v := s.b.raiseClock(s.mem, core)
			// A sync that stops before it writes the outbox does this much.
			s.d.refresh()
			if err := s.d.eng.setClockEpochs(ctx, s.d.club.Head()); err != nil {
				s.t.Fatal(err)
			}
			return []*acl.Version{v}
		},
		"segment full": func(s *branchClub, other string) []*acl.Version {
			s.d.rename(other, 3, "Large")
			s.d.exec(`UPDATE sync_outbox SET op = json_set(op, '$.set.comment', hex(zeroblob(?))) WHERE json_extract(op, '$.pk.id') = ?`, maxSegmentPlain/2, other)
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var erased, other string
			s := lostErasure(t, acl.RoleSecretary, func(s *branchClub) {
				erased, other = s.d.former(2, "Musterfrau"), s.d.member(3, "Old", "X").ID
			}, func(s *branchClub) []*acl.Version {
				s.d.edit(erased, 2, "Musterfrau", "Edited", nil)
				more := between(s, other)
				s.d.erase(erased, "Musterfrau")
				return more
			})
			nodes := []*node{s.a, s.b, s.d}
			wantCount(t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND first_name = 'Erika' AND last_name = 'Musterfrau' AND deleted_at IS NOT NULL`, erased)
			if !s.d.settled() {
				t.Error("not settled")
			}
			s.d.wantUndone(undoneMember(erased, true))
			converged(t, nil, nodes...)
		})
	}
}

// The segment of such an edit may even count, if it names a version from before
// the fork. Then it is applied by everybody and nothing can be taken back, so the
// edit must not carry the erased values in the first place.
func TestOwnPurgeEditInSegmentThatCounts(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	erased := s.d.former(2, "Musterfrau")
	syncAll(s.d, s.a, s.b)
	s.d.edit(erased, 2, "Musterfrau", "Edited", nil)
	other := s.d.member(3, "New", "Member").ID
	v := s.b.raiseClock(s.mem, core)
	s.d.refresh()
	if err := s.d.eng.setClockEpochs(ctx, s.d.club.Head()); err != nil {
		t.Fatal(err)
	}
	s.d.erase(erased, "Musterfrau")
	s.d.sync()
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	if _, err := s.a.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleSecretary); err != nil {
		t.Fatal(err)
	}
	syncAll(s.d, s.a, s.b)
	if got := s.a.voids(s.d, core); got != "3-3 no_write" {
		t.Errorf("void segments %q, want only that of the erasure", got)
	}
	nodes := []*node{s.a, s.b, s.d}
	wantCount(t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND first_name = 'Erika' AND last_name = 'Musterfrau'`, erased)
	wantCount(t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ?`, other)
	converged(t, nil, nodes...)
}

// The store writes created_at with every correction of the membership years, so
// that column does not tell a new row from an existing one.
func TestSettleOwnPurgeEditOfExistingAdjustment(t *testing.T) {
	var erased string
	s := lostErasure(t, acl.RoleSecretary, func(s *branchClub) {
		erased = s.d.former(2, "Musterfrau")
		s.d.adjust(erased, 5)
	}, func(s *branchClub) []*acl.Version {
		s.d.adjust(erased, 7)
		s.d.erase(erased, "Musterfrau")
		return nil
	})
	nodes := []*node{s.a, s.b, s.d}
	wantCount(t, 1, nodes, `SELECT COUNT(*) FROM member_membership WHERE member_id = ? AND years_adjust = 5 AND deleted_at IS NOT NULL`, erased)
	converged(t, nil, nodes...)
}

// A row made and erased only on the lost branch goes out with the columns it
// cannot exist without, whichever way the store wrote it. Otherwise it and its
// tombstone would wait on every device for good.
func TestSettleOwnPurgeOfNewRow(t *testing.T) {
	openPurgeGate(t)
	for table, c := range map[string]struct {
		role     string
		required string
		write    func(s *branchClub, member, event string) error
	}{
		"event_attendance": {acl.RoleSecretary, "status", func(s *branchClub, member, event string) error {
			present := store.AttendancePresent
			return s.d.store.SetAttendance(ctx, event, eventDay, []store.AttendanceEntry{{MemberID: member, Status: &present}})
		}},
		"member_sepa_mandates": {acl.RoleTreasurer, "mandate_reference", func(s *branchClub, member, _ string) error {
			return s.d.store.SetMandateReference(ctx, member, ptrTo("M-1"))
		}},
		"member_membership": {acl.RoleSecretary, "years_adjust", func(s *branchClub, member, _ string) error {
			return s.d.store.SetMembershipAdjust(ctx, member, 3)
		}},
	} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			var erased, event string
			s := lostErasure(t, c.role, func(s *branchClub) {
				erased = s.d.former(2, "Musterfrau")
				ev, err := s.d.store.CreateEvent(ctx, store.EventInput{Title: "Training", Category: store.EventTraining, Start: eventDay.Add(17 * time.Hour),
					End: eventDay.Add(18 * time.Hour), TimeZone: "Europe/Berlin", Recurrence: store.RecurNone})
				if err != nil {
					t.Fatal(err)
				}
				event = ev.ID
			}, func(s *branchClub) []*acl.Version {
				if err := c.write(s, erased, event); err != nil {
					t.Fatal(err)
				}
				s.d.erase(erased, "Musterfrau")
				return nil
			})
			nodes := []*node{s.a, s.b, s.d}
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_pending`)
			wantCount(t, 1, nodes, `SELECT COUNT(*) FROM `+table+` WHERE member_id = ? AND deleted_at IS NOT NULL`, erased)
			// Not converged: created_at of a row whose insert does not name it is
			// the time each device wrote it.
			state := func(n *node) string {
				return n.rows(`SELECT pk, col, clock_epoch, hlc, device_id FROM sync_field_clock WHERE tbl = ? ORDER BY pk, col`, table) +
					n.rows(`SELECT `+c.required+`, deleted_at, updated_at FROM `+table)
			}
			for _, n := range nodes[1:] {
				if got, want := state(n), state(s.a); got != want {
					t.Errorf("a:%s%s:%s", want, n.name, got)
				}
			}
		})
	}
}

// eventDay is the day of an event, at midnight UTC.
var eventDay = time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)

// The limit of ADR 0010, section 2: a change that was still waiting when its row
// was erased is lost, whatever it set, so the others keep the older value. One
// that was sent before arrives in full, also a field cleared or set to 0 on
// purpose, although it looks like an erased one.
func TestSettleOwnPurgeWaitingAndSentClearing(t *testing.T) {
	for name, c := range map[string]struct {
		sent    bool
		comment string
		years   int
	}{
		"waiting": {false, "Old", 5},
		"sent":    {true, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			var erased string
			s := lostErasure(t, acl.RoleSecretary, func(s *branchClub) {
				erased = s.d.former(2, "Musterfrau")
				s.d.edit(erased, 2, "Musterfrau", "Erika", ptrTo("Old"))
				s.d.adjust(erased, 5)
			}, func(s *branchClub) []*acl.Version {
				s.d.edit(erased, 2, "Musterfrau", "Erika", nil)
				s.d.adjust(erased, 0)
				if c.sent {
					s.d.sync()
				}
				s.d.erase(erased, "Musterfrau")
				return nil
			})
			nodes := []*node{s.a, s.b, s.d}
			wantCount(t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND first_name = 'Erika' AND COALESCE(comment, '') = ?`, erased, c.comment)
			wantCount(t, 1, nodes, `SELECT COUNT(*) FROM member_membership WHERE member_id = ? AND years_adjust = ?`, erased, c.years)
			converged(t, nil, nodes...)
		})
	}
}

// Only rows that exist here and that the device may read are named. An entry
// left out for that stays, as the row or the right may come back.
func TestUndonePurgesOnlyOfRowsHere(t *testing.T) {
	s := newBranchClub(t, acl.RoleCoach)
	member := s.a.member(2, "Erika", "Musterfrau").ID
	syncAll(s.a, s.c)
	want := undoneMember(member, false)
	missing := undoneMember("missing", false)
	for _, u := range []UndonePurge{want, missing, {Table: "member_bank_details", PK: `{"member_id":"` + member + `"}`, Scope: db.ScopeMembersBank}} {
		s.c.exec(`INSERT INTO sync_undone_purges (tbl, pk, scope) VALUES (?, ?, ?)`, u.Table, u.PK, u.Scope)
	}
	// As if the data of an area the coach may no longer read were still there.
	s.c.exec(`INSERT INTO member_bank_details (member_id) VALUES (?)`, member)
	s.c.wantUndone(want)
	s.c.exec(`INSERT INTO members (id, number, first_name, last_name) VALUES ('missing', 9, 'Late', 'Row')`)
	s.c.wantUndone(want, missing)
	if n := s.c.count(`SELECT COUNT(*) FROM sync_undone_purges`); n != 3 {
		t.Errorf("%d entries kept, want 3", n)
	}
}
