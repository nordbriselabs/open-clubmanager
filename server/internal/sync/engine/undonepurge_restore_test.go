package engine

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// The tests of this file cover a final erasure this device had only noted
// (sync_undone_purges), and that a backup from before brings back, in the history
// or in the outbox (#788). It still needs a new confirmation.

// notedErasure is a club in which d, an admin, has renamed a member and erased it for
// good on a branch of the ACL that lost, and then only noted the erasure. d is an admin
// in the selected chain now.
type notedErasure struct {
	*branchClub
	erased, other string
	// waiting and sent are backups of d from before and after it sent the erasure.
	waiting, sent string
}

// newNotedErasure returns such a club. In the selected chain d first had role. Without
// the right to write, it sends the other changes of the lost branch only later. As an
// admin (acl.RoleBoard) it noted the erasure because a backup lacked it.
func newNotedErasure(t *testing.T, role string) *notedErasure {
	t.Helper()
	openPurgeGate(t)
	s := &notedErasure{branchClub: newBranchClub(t, acl.RoleCoach)}
	s.erased = s.d.former(2, "Musterfrau")
	syncAll(s.d, s.a, s.b)
	revoke := func(n *node) (*acl.Version, error) { return n.club.Revoke(ctx, s.c.dev.ID, nil) }
	onLost := func() (*acl.Version, error) { return s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard) }
	selected := func() (*acl.Version, error) { return s.a.lowerRole(s.d, role), nil }
	if role == acl.RoleBoard {
		onLost = func() (*acl.Version, error) { return revoke(s.b) }
		selected = func() (*acl.Version, error) { return revoke(s.a) }
	}
	v, err := onLost()
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	s.d.edit(s.erased, 2, "Musterfrau", "Edited", nil)
	s.d.sync()
	s.other = s.d.member(3, "Other", "Change").ID
	before := s.d.backupOf()
	s.d.erase(s.erased, "Musterfrau")
	s.waiting = s.d.backupOf()
	s.d.sync()
	s.sent = s.d.backupOf()
	s.choose([]*acl.Version{v}, selected)
	if role == acl.RoleBoard {
		s.d.mustRestore(before)
	}
	syncAll(s.d, s.a, s.b, s.d)
	s.d.wantUndone(undoneMember(s.erased, true))
	if s.d.purgeOps() != 0 || s.d.named("Musterfrau") != 1 {
		t.Fatalf("%d erasures, %d named", s.d.purgeOps(), s.d.named("Musterfrau"))
	}
	if role != acl.RoleBoard {
		s.admin(s.d)
	}
	return s
}

// restore restores a copy of backup on d, which has the erasure applied then.
func (s *notedErasure) restore(backup string) {
	s.t.Helper()
	s.d.mustRestore(s.copyOf(backup))
	if s.d.purgeOps() != 1 || s.d.named("Musterfrau") != 0 {
		s.t.Fatalf("the backup has %d erasures, %d named", s.d.purgeOps(), s.d.named("Musterfrau"))
	}
}

// copyOf keeps the backup as it is: restoring one changes the file.
func (s *notedErasure) copyOf(backup string) string {
	s.t.Helper()
	path := filepath.Join(s.t.TempDir(), "copy.db")
	s.d.exec(`ATTACH ? AS b`, backup)
	s.d.exec(`VACUUM b INTO ?`, path)
	s.d.exec(`DETACH b`)
	return path
}

// wantOnlyNoted fails unless d has sent no erasure but everything else, once, and all
// have the same data with the values from before the erasure.
func (s *notedErasure) wantOnlyNoted() {
	s.t.Helper()
	nodes := []*node{s.a, s.b, s.d}
	if s.d.purgeOps() != 0 || s.d.unsent() != 0 || !s.d.settled() || len(s.d.missing()) != 0 {
		s.t.Errorf("%d erasures sent or to send, %d changes unsent, settled %v, missing %v", s.d.purgeOps(), s.d.unsent(), s.d.settled(), s.d.missing())
	}
	wantCount(s.t, 1, nodes, hasName, s.erased, "Edited")
	wantCount(s.t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND first_name = 'Other'`, s.other)
	wantCount(s.t, 0, nodes, `SELECT COUNT(*) FROM sync_field_clock WHERE purged = 1`)
	s.d.wantUndone(undoneMember(s.erased, true))
	converged(s.t, nil, nodes...)
	if rep := s.d.sync(); rep.Written != 0 || len(rep.Rebuilt) != 0 || len(rep.Incomplete) != 0 {
		s.t.Errorf("%d segments written, %v rebuilt again, incomplete %v", rep.Written, rep.Rebuilt, rep.Incomplete)
	}
}

// wantGone fails unless the member is erased everywhere.
func (s *notedErasure) wantGone() {
	s.t.Helper()
	nodes := []*node{s.a, s.b, s.d}
	syncAll(s.d, s.a, s.b, s.d)
	wantCount(s.t, 0, nodes, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
	s.d.wantUndone()
	converged(s.t, nil, nodes...)
}

// eachBackup runs fn for both backups of a club of newNotedErasure, for each role.
func eachBackup(t *testing.T, fn func(t *testing.T, s *notedErasure, backup string)) {
	openPurgeGate(t)
	for name, role := range map[string]string{
		"no admin before":              acl.RoleSecretary,
		"no right to write before":     acl.RoleCoach,
		"admin before, only from file": acl.RoleBoard,
	} {
		for place, of := range map[string]func(s *notedErasure) string{
			"in the history": func(s *notedErasure) string { return s.sent },
			"in the outbox":  func(s *notedErasure) string { return s.waiting },
		} {
			t.Run(name+", "+place, func(t *testing.T) {
				t.Parallel()
				s := newNotedErasure(t, role)
				fn(t, s, of(s))
			})
		}
	}
}

// d restores a backup that still has the erasure, as an admin. Repeated with a new
// confirmation, it is sent.
func TestNotedPurgeNotSentAfterRestore(t *testing.T) {
	eachBackup(t, func(t *testing.T, s *notedErasure, backup string) {
		for range 2 {
			s.restore(backup)
			s.d.wantUndoneWaiting(s.erased)
			syncAll(s.d, s.a, s.b, s.d)
			s.wantOnlyNoted()
			if twice := s.d.sentTwice(); twice != "" {
				t.Errorf("sent twice: %s", twice)
			}
		}
		s.d.erase(s.erased, "Musterfrau")
		s.wantGone()
		// The first erasure is still noted, and the second one counts, also for d
		// itself after the same restore.
		s.restore(backup)
		s.wantGone()
	})
}

// wantUndoneWaiting fails unless the status names the member if its erasure is in the
// outbox, though it is still applied.
func (n *node) wantUndoneWaiting(member string) {
	n.t.Helper()
	if n.count(`SELECT COUNT(*) FROM sync_outbox WHERE json_extract(op, '$.purge') IS NOT NULL`) == 1 {
		n.wantUndone(undoneMember(member, true))
	}
}

// Notes from before migration 60 do not tell which erasure it was. An own one holds
// back what the backup brings, and one of another device does not.
func TestNoteWithoutClock(t *testing.T) {
	const clocks = `SELECT COUNT(*) FROM sync_undone_purges WHERE own = 1 AND hlc = ?`
	eachBackup(t, func(t *testing.T, s *notedErasure, backup string) {
		clock := s.d.rows(`SELECT hlc FROM sync_undone_purges WHERE hlc != ''`)
		s.d.exec(`UPDATE sync_undone_purges SET hlc = ''`)
		s.restore(backup)
		syncAll(s.d, s.a, s.b, s.d)
		s.wantOnlyNoted()
		// Now it is known which one it was, and the old note stays too.
		if got := s.d.rows(`SELECT hlc FROM sync_undone_purges WHERE hlc != ''`); got != clock || clock == "" || s.d.count(clocks, "") != 1 {
			t.Errorf("noted %q, want %q; %d without a clock", got, clock, s.d.count(clocks, ""))
		}
		s.d.erase(s.erased, "Musterfrau")
		s.wantGone()
	})
}

func TestForeignNoteHoldsNothingBack(t *testing.T) {
	openPurgeGate(t)
	for name, of := range map[string]func(s *notedErasure) string{
		"in the history": func(s *notedErasure) string { return s.sent },
		"in the outbox":  func(s *notedErasure) string { return s.waiting },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newNotedErasure(t, acl.RoleBoard)
			s.d.exec(`UPDATE sync_undone_purges SET hlc = '', own = 0`)
			s.restore(of(s))
			s.wantGone()
		})
	}
}

// Two erasures of the row, each on a branch that lost: the second note does not
// replace the first, and neither is sent from its backup.
func TestTwoNotedPurgesOfOneRow(t *testing.T) {
	s := newNotedErasure(t, acl.RoleSecretary)
	syncAll(s.d, s.a, s.b)
	s.b.refresh()
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	s.d.erase(s.erased, "Musterfrau")
	s.d.sync()
	second := s.d.backupOf()
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleSecretary), nil })
	syncAll(s.d, s.a, s.b, s.d)
	s.admin(s.d)
	if n := s.d.count(`SELECT COUNT(*) FROM sync_undone_purges WHERE own = 1 AND hlc != ''`); n != 2 {
		t.Errorf("%d erasures noted, want 2", n)
	}
	for _, backup := range []string{s.waiting, s.sent, second} {
		s.restore(backup)
		syncAll(s.d, s.a, s.b, s.d)
		s.wantOnlyNoted()
	}
	s.d.erase(s.erased, "Musterfrau")
	s.wantGone()
}

// The note also outlives a database without a club in between, where only the marks
// remember it, also those of an app version that stored no clock.
func TestNotedPurgeInRememberedMarks(t *testing.T) {
	for name, old := range map[string]bool{"with its clock": false, "from an older version": true} {
		t.Run(name, func(t *testing.T) {
			eachBackup(t, func(t *testing.T, s *notedErasure, backup string) {
				prev, err := club.ReadPreviousSyncState(ctx, s.d.conn)
				if err != nil {
					t.Fatal(err)
				}
				s.d.conn = newNode(t, "p", s.mem).conn
				if _, err := club.CarryOverSyncState(ctx, s.d.conn, prev); err != nil {
					t.Fatal(err)
				}
				marks := s.d.rows(`SELECT json_extract(marks, '$.undone_purges') FROM sync_restore_marks`)
				if !strings.Contains(marks, `"hlc":"`) || strings.Contains(marks, "Musterfrau") {
					t.Fatalf("marks: %s", marks)
				}
				if old {
					s.d.exec(`UPDATE sync_restore_marks SET marks = json_remove(marks, '$.undone_purges[0].hlc')`)
				}
				s.restore(backup)
				syncAll(s.d, s.a, s.b, s.d)
				s.wantOnlyNoted()
			})
		})
	}
}

// The erasure was noted, but its segment counts again since another change of branch.
// A backup then takes nothing back from it: it stays erased, and it is sent only once.
func TestNotedPurgeThatCountsAgain(t *testing.T) {
	openPurgeGate(t)
	for name, sent := range map[string]bool{"in the history": true, "in the outbox": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleCoach)
			erased := s.d.former(2, "Musterfrau")
			syncAll(s.d, s.a, s.b)
			v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
			if err != nil {
				t.Fatal(err)
			}
			s.follow(s.b, s.d)
			s.d.erase(erased, "Musterfrau")
			backup := s.d.backupOf()
			s.follow(s.d, s.b)
			if sent {
				backup = s.d.backupOf()
			}
			fork := s.b.club.Head().ACL.Version - 1
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleSecretary), nil })
			s.d.sync()
			s.d.wantUndone(undoneMember(erased, true))
			s.outvote(s.b, s.a.club.Chain()[fork:])
			s.d.mustRestore(backup)
			syncAll(s.d, s.b, s.d)
			if !s.d.settled() || s.d.unsent() != 0 || s.d.purgeOps() != 1 || len(s.d.missing()) != 0 {
				t.Errorf("settled %v, %d unsent, %d erasures, missing %v", s.d.settled(), s.d.unsent(), s.d.purgeOps(), s.d.missing())
			}
			wantCount(t, 0, []*node{s.b, s.d}, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
			s.d.wantUndone()
			converged(t, nil, s.b, s.d)
		})
	}
}

// While a value the erasure took from the history cannot be read back, nothing
// changes: it stays applied here and is not sent, and the next sync tries again. Other
// changes the backup had not sent may go out twice then (readBack).
func TestNotedPurgeWaitsForOwnFile(t *testing.T) {
	eachBackup(t, func(t *testing.T, s *notedErasure, backup string) {
		s.restore(backup)
		putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
		for range 2 {
			rep := s.d.sync()
			if s.d.purgeOps() != 1 || s.d.named("Musterfrau") != 0 || s.d.settled() || len(rep.Snapshots) != 0 {
				t.Errorf("%d erasures, %d named, settled %v, snapshots %v", s.d.purgeOps(), s.d.named("Musterfrau"), s.d.settled(), rep.Snapshots)
			}
			s.a.sync()
			wantCount(t, 1, []*node{s.a}, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
		}
		putBack()
		syncAll(s.d, s.a, s.b, s.d)
		s.wantOnlyNoted()
	})
}
