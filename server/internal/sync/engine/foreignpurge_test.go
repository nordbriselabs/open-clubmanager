package engine

import (
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// The tests of this file cover a change of d that was not sent yet when d applied
// the final erasure of its row by another device (issue #747). If the erasure stops
// counting, because it was made on a branch of the ACL that lost, the change must
// not carry erased values to the others.

// sharedKeyTables are the tables on the purge list in which two devices can make
// the same row, and that have a column the row cannot exist without (required).
// a writes older, and d writes newer without knowing a's row. role may read the
// table and is no admin.
var sharedKeyTables = map[string]struct {
	role, required string
	older, newer   any
	write          func(n *node, member, event string, value any) error
}{
	"event_attendance": {acl.RoleSecretary, "status", store.AttendancePresent, store.AttendanceExcused, func(n *node, member, event string, value any) error {
		status := value.(string)
		return n.store.SetAttendance(ctx, event, eventDay, []store.AttendanceEntry{{MemberID: member, Status: &status}})
	}},
	"member_sepa_mandates": {acl.RoleTreasurer, "mandate_reference", "M-older", "M-newer", func(n *node, member, _ string, value any) error {
		ref := value.(string)
		return n.store.SetMandateReference(ctx, member, &ref)
	}},
	"member_membership": {acl.RoleSecretary, "years_adjust", 5, 7, func(n *node, member, _ string, value any) error {
		return n.store.SetMembershipAdjust(ctx, member, value.(int))
	}},
}

// receive applies what the others sent, as a sync does after it has sent the own
// changes: one made in between goes on waiting.
func (n *node) receive() {
	n.t.Helper()
	n.refresh()
	defer n.eng.withKeys()()
	chain := n.club.Chain()
	if err := n.eng.setClockEpochs(ctx, chain[len(chain)-1]); err != nil {
		n.t.Fatal(err)
	}
	if err := n.eng.pull(ctx, chain, nil, &Report{}); err != nil {
		n.t.Fatal(err)
	}
}

// newEvent creates an event on eventDay and returns its id.
func (n *node) newEvent() string {
	n.t.Helper()
	ev, err := n.store.CreateEvent(ctx, store.EventInput{Title: "Training", Category: store.EventTraining, Start: eventDay.Add(17 * time.Hour),
		End: eventDay.Add(18 * time.Hour), TimeZone: "Europe/Berlin", Recurrence: store.RecurNone})
	if err != nil {
		n.t.Fatal(err)
	}
	return ev.ID
}

// erasedByOther lets b erase a member on a branch of the ACL, on which d applies
// that while its own changes wait. With sent set d sends what is left of them there.
// It returns what makes that branch lose; b then has role, which must be none of an
// admin, or it would send the erasure again.
func (s *branchClub) erasedByOther(member string, sent bool, role string) (lose func()) {
	s.t.Helper()
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		s.t.Fatal(err)
	}
	s.b.erase(member, "Musterfrau")
	s.b.sync()
	if s.d.receive(); s.d.named("Musterfrau") != 0 || s.d.count(`SELECT COUNT(*) FROM sync_outbox`) == 0 {
		s.t.Fatalf("d did not apply the erasure, or nothing waits: %s", s.d.takenBack())
	}
	if sent {
		if s.d.sync(); s.d.count(`SELECT COUNT(*) FROM sync_outbox`) != 0 {
			s.t.Fatalf("d sent nothing: %s", s.d.takenBack())
		}
	}
	return func() {
		s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.b, acl.RoleCoach), nil })
		s.role(s.b, role)
	}
}

// d made a row a had made too, and b's final erasure of it reaches d before d sent
// its own one. If the erasure is on a branch that loses, a's row is back on every
// device: d's value is lost, but no empty one takes its place, whether d still had
// to send its row then or had done so on the branch. If the branch wins, the
// erasure counts on every device, and nothing waits for the row.
func TestForeignPurgeOfUnsentRow(t *testing.T) {
	openPurgeGate(t)
	for table, c := range sharedKeyTables {
		for name, when := range map[string]struct{ sent, counts bool }{
			"waiting":            {},
			"sent on the branch": {sent: true},
			"erasure counts":     {sent: true, counts: true},
		} {
			t.Run(table+"/"+name, func(t *testing.T) {
				t.Parallel()
				s := newBranchClub(t, acl.RoleCoach)
				member, event := s.a.former(2, "Musterfrau"), s.a.newEvent()
				syncAll(s.a, s.b, s.d)
				if err := c.write(s.a, member, event, c.older); err != nil {
					t.Fatal(err)
				}
				syncAll(s.a, s.b)
				if err := c.write(s.d, member, event, c.newer); err != nil {
					t.Fatal(err)
				}
				lose := s.erasedByOther(member, when.sent, c.role)
				if !when.counts {
					lose()
				}
				syncAll(s.d, s.a, s.b)

				nodes := []*node{s.a, s.b, s.d}
				value := `SELECT COUNT(*) FROM ` + table + ` WHERE member_id = ? AND ` + c.required + ` = ?`
				if when.counts {
					wantCount(t, 1, nodes, `SELECT COUNT(*) FROM `+table+` WHERE member_id = ? AND deleted_at IS NOT NULL`, member)
					wantCount(t, 0, nodes, value, member, c.older)
				} else {
					wantCount(t, 1, nodes, value, member, c.older)
				}
				wantCount(t, 0, nodes, value, member, c.newer)
				wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_pending`)
				wantCount(t, 0, []*node{s.d}, `SELECT COUNT(*) FROM sync_outbox`)
				// Not converged: created_at of a row whose insert does not name it is
				// the time each device wrote it.
				state := func(n *node) string {
					return n.rows(`SELECT pk, col, clock_epoch, hlc, device_id, purged FROM sync_field_clock WHERE tbl = ? ORDER BY pk, col`, table) +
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
}

// The row exists only on the branch that lost: d made it, or c did too, which may
// not write on the selected one. b is still an admin there and sends its erasure
// again, which counts then. d has to make the row for everybody, or the erasure
// waits for it on every other device for good. The value itself is lost.
func TestForeignPurgeOfRowOnLostBranchOnly(t *testing.T) {
	openPurgeGate(t)
	for name, by := range map[string]struct{ third, sent, later bool }{
		"d alone":                         {},
		"d alone, may write later":        {later: true},
		"third device":                    {third: true},
		"third device, d may write later": {third: true, later: true},
		// d leaves the years out, as c's row counts there, and that segment goes on
		// counting when c's does not.
		"third device, sent on the branch": {third: true, sent: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleSecretary)
			member := s.b.former(2, "Musterfrau")
			syncAll(s.b, s.a, s.d)
			v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
			if err != nil {
				t.Fatal(err)
			}
			s.follow(s.b, s.c, s.d)
			s.d.adjust(member, 7)
			if by.third {
				s.c.adjust(member, 5)
				syncAll(s.c, s.b)
			} else {
				syncAll(s.d, s.b)
			}
			s.b.erase(member, "Musterfrau")
			s.b.sync()
			if by.third {
				s.d.receive()
			}
			if by.sent {
				s.d.sync()
				wantCount(t, 0, []*node{s.d}, `SELECT COUNT(*) FROM sync_outbox`)
			}
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) {
				// The first version is the one the segments of the lost branch name.
				if by.third {
					s.a.lowerRole(s.c, acl.RoleCoach)
				}
				if by.later {
					s.a.lowerRole(s.d, acl.RoleCoach)
				}
				return s.unchanged()
			})
			if by.later {
				syncAll(s.d, s.a, s.b)
				s.d.sync()
				if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE json_type(op, '$.set.years_adjust') IS NULL`); n != 1 {
					t.Fatalf("outbox: %s", s.d.takenBack())
				}
				s.role(s.d, acl.RoleSecretary)
			}
			syncAll(s.d, s.a, s.b)

			nodes := []*node{s.a, s.b, s.d}
			wantCount(t, 1, nodes, `SELECT COUNT(*) FROM member_membership WHERE member_id = ? AND deleted_at IS NOT NULL`, member)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_pending`)
			wantCount(t, 0, []*node{s.d}, `SELECT COUNT(*) FROM sync_outbox WHERE taken_back != 3`)
			converged(t, nil, nodes...)
		})
	}
}

// d sent its row without the years, as c's row made it and b's erasure counts. Then
// a revokes c, whose row does not count any more. d sends its own once more, with an
// empty value, or b's erasure would wait for the row on every device. With taken set
// a void segment holds the complete change, and an entry of the outbox names it.
func TestForeignPurgeOfRowOfRevokedDevice(t *testing.T) {
	openPurgeGate(t)
	for name, taken := range map[string]bool{"sent once": false, "taken back before": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleSecretary)
			member := s.b.former(2, "Musterfrau")
			syncAll(s.b, s.a, s.c, s.d)
			if taken {
				v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
				if err != nil {
					t.Fatal(err)
				}
				s.follow(s.b, s.d)
				s.d.adjust(member, 7)
				s.d.sync()
				s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
				syncAll(s.d, s.a, s.b)
			} else {
				s.d.adjust(member, 7)
			}
			s.c.adjust(member, 3)
			syncAll(s.c, s.b)
			s.b.erase(member, "Musterfrau")
			s.b.sync()
			s.d.receive()
			if taken {
				s.role(s.d, acl.RoleSecretary)
			}
			if rep := s.d.sync(); rep.Written != 1 || s.d.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ? AND tbl = 'member_membership' AND json_type(op, '$.set.years_adjust') IS NULL`, s.d.dev.ID) != 1 {
				t.Fatalf("%d segments written, %s", rep.Written, s.d.rows(`SELECT op FROM sync_history`))
			}
			if _, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				syncAll(s.d, s.a, s.b)
			}

			nodes := []*node{s.a, s.b, s.d}
			wantCount(t, 1, nodes, `SELECT COUNT(*) FROM member_membership WHERE member_id = ? AND deleted_at IS NOT NULL`, member)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_pending`)
			wantCount(t, 0, []*node{s.d}, `SELECT COUNT(*) FROM sync_outbox WHERE taken_back != 3`)
			converged(t, nil, nodes...)
			if rep := s.d.sync(); rep.Written != 0 {
				t.Errorf("%d segments written again", rep.Written)
			}
		})
	}
}

// d knows c's row only from a snapshot, and c is revoked meanwhile: its clocks do not
// tell that the row counts, so d sends an empty value. d has the row all the same,
// and must take that value itself, or it would keep c's while all others lose it. If
// the erasure counts, it has replaced the clocks, and d's change must not undo it.
func TestForeignPurgeOfSnapshotRow(t *testing.T) {
	openPurgeGate(t)
	for name, counts := range map[string]bool{"erasure on a lost branch": false, "erasure counts": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleSecretary)
			member := s.a.former(2, "Musterfrau")
			syncAll(s.a, s.b, s.c, s.d)
			s.c.adjust(member, 5)
			syncAll(s.c, s.a, s.b)
			// As after a snapshot: the row and its clocks, but not the change.
			forget := func() { s.d.exec(`DELETE FROM sync_history WHERE device_id = ?`, s.c.dev.ID) }
			s.d.adjust(member, 7)
			lose := s.erasedByOther(member, false, acl.RoleTreasurer)
			forget()
			deleted := 1
			if !counts {
				deleted = 0
				lose()
				s.a.lowerRole(s.d, acl.RoleCoach) // it may not send its change yet
				syncAll(s.d, s.a, s.b)
				forget()
				if _, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
					t.Fatal(err)
				}
				syncAll(s.d, s.a, s.b)
				wantCount(t, 1, []*node{s.a, s.b, s.d}, hasYears, member, 5)
				s.role(s.d, acl.RoleSecretary)
			}
			for range 2 {
				syncAll(s.d, s.a, s.b)
			}

			wantCount(t, 1, []*node{s.a, s.b, s.d}, hasYears, member, 0)
			nodes := []*node{s.a, s.d} // b keeps its deletion, which it may not send
			wantCount(t, deleted, nodes, `SELECT COUNT(*) FROM member_membership WHERE member_id = ? AND deleted_at IS NOT NULL`, member)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_pending`)
			wantCount(t, 0, []*node{s.d}, `SELECT COUNT(*) FROM sync_outbox`)
			converged(t, nil, nodes...)
			if counts {
				return
			}

			s.a.adjust(member, 9)
			syncAll(s.a, s.b, s.d)
			wantCount(t, 1, nodes, hasYears, member, 9)
			converged(t, nil, nodes...)
		})
	}
}

// The limit of ADR 0010, section 2: b and d made the row only on the branch that
// lost, and the erasure does not count. Nobody has a value of it, so d makes it with
// the empty one: nothing waits for good, and a new entry replaces it.
func TestForeignPurgeOfRowNobodyElseHas(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	member := s.a.former(2, "Musterfrau")
	syncAll(s.a, s.b, s.d)
	s.b.adjust(member, 5)
	s.d.adjust(member, 7)
	s.erasedByOther(member, false, acl.RoleTreasurer)()
	syncAll(s.d, s.a, s.b)
	nodes := []*node{s.a, s.d}
	wantCount(t, 1, nodes, hasYears, member, 0)
	wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_pending`)
	converged(t, nil, nodes...)

	s.a.adjust(member, 9)
	syncAll(s.a, s.d)
	wantCount(t, 1, nodes, hasYears, member, 9)
	converged(t, nil, nodes...)
}

// An edit of a row everybody has goes out without the columns the erasure took, and
// the others keep their values.
func TestForeignPurgeOfUnsentEdit(t *testing.T) {
	openPurgeGate(t)
	for name, sent := range map[string]bool{"waiting": false, "sent on the branch": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleCoach)
			member := s.a.former(2, "Musterfrau")
			s.a.edit(member, 2, "Musterfrau", "Erika", ptrTo("Old"))
			s.a.adjust(member, 5)
			syncAll(s.a, s.b, s.d)
			s.d.edit(member, 2, "Musterfrau", "Edited", nil)
			s.d.adjust(member, 7)
			s.erasedByOther(member, sent, acl.RoleSecretary)()
			syncAll(s.d, s.a, s.b)

			nodes := []*node{s.a, s.b, s.d}
			wantCount(t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND first_name = 'Erika' AND last_name = 'Musterfrau' AND comment = 'Old'`, member)
			wantCount(t, 1, nodes, hasYears, member, 5)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_pending`)
			wantCount(t, 0, []*node{s.d}, `SELECT COUNT(*) FROM sync_outbox`)
			converged(t, nil, nodes...)
		})
	}
}
