package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// The tests of this file cover values the person erased for good before they went
// out on the selected branch of the ACL, with an erasure that was never sent (#829).
// They reach nobody any more, wherever the change comes from later.

// holding returns the own segments of members.core after the first ones whose
// changes hold a value of sentEdit.
func (n *node) holding(after uint64) (out []uint64) {
	n.t.Helper()
	defer n.eng.withKeys()()
	own, err := n.eng.ownOps(ctx, n.club.Chain(), core)
	if err != nil {
		n.t.Fatal(err)
	}
	if _, last := n.stream(n.dev.ID, core); len(own.read) != last {
		n.t.Fatalf("%d of %d own segments read", len(own.read), last)
	}
	for ref, o := range own.at {
		raw, err := json.Marshal(o)
		if err != nil {
			n.t.Fatal(err)
		}
		if ref.seq > after && (strings.Contains(string(raw), "Edited") || strings.Contains(string(raw), `"years_adjust":7`)) {
			out = append(out, ref.seq)
		}
	}
	slices.Sort(out)
	return out
}

// restart opens the club of n again, as after a start of the app.
func (n *node) restart() {
	n.t.Helper()
	c, err := club.Open(ctx, n.conn, n.dev, n.tr)
	if err != nil {
		n.t.Fatal(err)
	}
	n.attach(c)
}

// forkAgain is another change of branch: b's version, which d takes over and may
// write on, loses against the one of a.
func (s *branchClub) forkAgain(onBranch func()) {
	s.t.Helper()
	syncAll(s.a, s.b)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		s.t.Fatal(err)
	}
	s.d.sync()
	if onBranch != nil {
		onBranch()
		s.d.sync()
	}
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	s.role(s.d, acl.RoleSecretary)
}

const (
	heldInHistory = `SELECT COUNT(*) FROM sync_history WHERE op LIKE '%Edited%' OR json_extract(op, '$.set.years_adjust') = 7`
	heldInOutbox  = `SELECT COUNT(*) FROM sync_outbox WHERE op LIKE '%Edited%' OR json_extract(op, '$.set.years_adjust') = 7`
)

// wantHeld fails unless no segment of d after the first ones holds a value the person
// erased, all devices have the older ones, and that stays so. backup is one of d, or "".
func (s *branchClub) wantHeld(member string, after uint64, backup string) {
	s.t.Helper()
	nodes := []*node{s.a, s.b, s.d}
	check := func(when string) {
		s.t.Helper()
		syncAll(s.d, s.a, s.b, s.d)
		if got := s.d.holding(after); len(got) != 0 {
			s.t.Errorf("%s: segments %v hold erased values", when, got)
		}
		wantCount(s.t, 1, nodes, hasName, member, "Erika")
		wantCount(s.t, 1, nodes, hasYears, member, 5)
		wantCount(s.t, 0, nodes, heldInHistory)
		wantCount(s.t, 0, []*node{s.d}, heldInOutbox)
		if !s.d.settled() || s.d.unsent() != 0 || s.d.purgeOps() != 0 || len(s.d.missing()) != 0 {
			s.t.Errorf("%s: settled %v, %d unsent, %d erasures, missing %v", when, s.d.settled(), s.d.unsent(), s.d.purgeOps(), s.d.missing())
		}
		converged(s.t, nil, nodes...)
		if rep := s.d.sync(); rep.Written != 0 || len(rep.Rebuilt) != 0 || len(rep.Incomplete) != 0 {
			s.t.Errorf("%s: %d written, %v rebuilt again, incomplete %v", when, rep.Written, rep.Rebuilt, rep.Incomplete)
		}
		if s.t.Failed() {
			s.t.FailNow()
		}
	}
	check("at first")
	s.d.restart()
	check("restarted")
	s.forkAgain(nil)
	check("another branch")
	if backup != "" {
		s.d.mustRestore(backup)
		check("restored again")
	}
}

// copyBackup keeps a backup as it is, as restoring one changes the file.
func (s *branchClub) copyBackup(backup string) string {
	return (&notedErasure{branchClub: s}).copyOf(backup)
}

// Case 1: the segment with the rest gets void too, without any restore. What is sent
// again is the rest, and not the whole change of the first segment.
func TestErasedValuesHeldRestVoidToo(t *testing.T) {
	openPurgeGate(t)
	for name, clock := range map[string]bool{"same clock epoch": false, "other clock epoch": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member := sentEdit(t, clock, func(s *branchClub, member string) { s.d.erase(member, "Musterfrau") })
			s.role(s.d, acl.RoleSecretary)
			s.b.refresh()
			v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
			if err != nil {
				t.Fatal(err)
			}
			if rep := s.d.sync(); rep.Written != 1 || s.d.purgeOps() != 0 {
				t.Fatalf("%d segments with the rest written, %d erasures", rep.Written, s.d.purgeOps())
			}
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
			s.role(s.d, acl.RoleSecretary)
			syncAll(s.d, s.a)
			if got := s.a.voids(s.d, core); got != "1-2 no_write" {
				t.Fatalf("void segments %q", got)
			}
			s.wantHeld(member, 1, "")
		})
	}
}

// Case 2: after a restore no segment that counts and no entry of the outbox knows the
// rest: the erasure had left nothing, or the rest was not sent yet.
func TestErasedValuesHeldAfterRestore(t *testing.T) {
	openPurgeGate(t)
	changes := map[string]func(s *branchClub, member string){
		"nothing left":  func(s *branchClub, member string) { s.d.edit(member, 2, "Musterfrau", "Edited", nil) },
		"rest not sent": func(s *branchClub, member string) { s.d.adjust(member, 7) },
	}
	for name, change := range changes {
		for when, c := range map[string]struct{ clock, changed, erased bool }{
			"backup before the change":                   {},
			"backup after the change":                    {changed: true},
			"backup after the change, other clock epoch": {clock: true, changed: true},
			"backup after the erasure":                   {changed: true, erased: true},
		} {
			t.Run(name+", "+when, func(t *testing.T) {
				t.Parallel()
				var backup string
				s, member := sentChange(t, c.clock, func(s *branchClub, member string) {
					if !c.changed {
						backup = s.d.backupOf()
					}
					change(s, member)
				}, func(s *branchClub, member string) {
					if c.changed {
						backup = s.d.backupOf()
					}
					s.d.erase(member, "Musterfrau")
					if c.erased {
						backup = s.d.backupOf()
					}
				})
				again := s.copyBackup(backup)
				s.d.sync() // d may only read: it undoes the erasure and sends nothing
				if _, last := s.d.stream(s.d.dev.ID, core); last != 1 || s.d.purgeOps() != 0 {
					t.Fatalf("%d segments, %d erasures", last, s.d.purgeOps())
				}
				s.d.mustRestore(backup)
				s.role(s.d, acl.RoleSecretary)
				s.wantHeld(member, 1, again)
			})
		}
	}
}

// Case 3: the backup has the change in its outbox, never sent, and the erasure came
// after it. The erasure removed what had nothing left from the outbox at once.
func TestErasedValuesHeldInRestoredOutbox(t *testing.T) {
	openPurgeGate(t)
	for name, synced := range map[string]bool{"rest sent": true, "rest not sent": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleCoach)
			member := s.b.former(2, "Musterfrau")
			s.b.adjust(member, 5)
			syncAll(s.b, s.a, s.d)
			s.d.edit(member, 2, "Musterfrau", "Edited", nil)
			s.d.adjust(member, 7)
			backup := s.d.backupOf()
			again := s.copyBackup(backup)
			s.d.erase(member, "Musterfrau")
			role := acl.RoleCoach
			if synced {
				role = acl.RoleSecretary
			}
			s.a.lowerRole(s.d, role)
			s.d.sync()
			if s.d.purgeOps() != 0 || s.d.named("Musterfrau") != 1 {
				t.Fatalf("%d erasures, %d named", s.d.purgeOps(), s.d.named("Musterfrau"))
			}
			s.d.mustRestore(backup)
			if s.d.count(heldInOutbox) != 2 {
				t.Fatalf("restored outbox: %s", s.d.takenBack())
			}
			s.role(s.d, acl.RoleSecretary)
			s.wantHeld(member, 0, again)
		})
	}
}

// onDeleted lets fn change the member, who is still deleted after the erasure was
// undone. The app offers that nowhere today, but the protocol does not exclude it.
func (n *node) onDeleted(member string, fn func()) {
	n.t.Helper()
	var at string
	if err := n.conn.QueryRowContext(ctx, `SELECT deleted_at FROM members WHERE id = ?`, member).Scan(&at); err != nil {
		n.t.Fatal(err)
	}
	set := func(at any) {
		n.exec(`UPDATE members SET deleted_at = ? WHERE id = ?`, at, member)
		n.exec(`UPDATE member_membership SET deleted_at = ? WHERE member_id = ?`, at, member)
	}
	set(nil)
	fn()
	set(at)
}

// Other changes are not held back: those of other rows, and those of the same row made
// after the erasure was undone. They go out in full, also from a void segment and after
// a restore.
func TestErasureHoldsNoOtherChangeBack(t *testing.T) {
	var other, backup string
	s, member := sentChange(t, false, func(s *branchClub, member string) {
		backup = s.d.backupOf()
		other = s.d.member(3, "Other", "Change").ID
		s.d.adjust(member, 7)
	}, func(s *branchClub, member string) { s.d.erase(member, "Musterfrau") })
	s.role(s.d, acl.RoleSecretary)
	syncAll(s.d, s.a, s.b)
	s.forkAgain(func() {
		s.d.onDeleted(member, func() {
			s.d.adjust(member, 9)
			s.d.edit(member, 2, "Musterfrau", "Later", nil)
		})
	})
	s.d.mustRestore(backup)
	nodes := []*node{s.a, s.b, s.d}
	syncAll(s.d, s.a, s.b, s.d)
	wantCount(t, 1, nodes, hasName, member, "Later")
	wantCount(t, 1, nodes, hasYears, member, 9)
	wantCount(t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND first_name = 'Other'`, other)
	if got := s.d.holding(1); len(got) != 0 {
		t.Errorf("segments %v hold erased values", got)
	}
	converged(t, nil, nodes...)
}

// An erasure that was in a void segment is another matter: the values are back and go
// out in full, also after a restore of any backup and another change of branch.
func TestVoidErasureHoldsNothingBack(t *testing.T) {
	openPurgeGate(t)
	for _, name := range []string{"not restored", "before the change", "after the change", "erasure waits", "erasure sent"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			backups := map[string]string{}
			s, member := sentChange(t, false, func(s *branchClub, member string) {
				backups["before the change"] = s.d.backupOf()
				s.d.edit(member, 2, "Musterfrau", "Edited", nil)
				s.d.adjust(member, 7)
			}, func(s *branchClub, member string) {
				backups["after the change"] = s.d.backupOf()
				s.d.erase(member, "Musterfrau")
				backups["erasure waits"] = s.d.backupOf()
				s.d.sync()
				backups["erasure sent"] = s.d.backupOf()
			})
			s.role(s.d, acl.RoleSecretary)
			if name != "erasure waits" {
				s.d.sync() // notes the erasure
			}
			nodes := []*node{s.a, s.b, s.d}
			check := func(when string) {
				t.Helper()
				syncAll(s.d, s.a, s.b, s.d)
				wantCount(t, 1, nodes, hasName, member, "Edited")
				wantCount(t, 1, nodes, hasYears, member, 7)
				if s.d.purgeOps() != 0 || s.d.unsent() != 0 {
					t.Errorf("%s: %d erasures, %d unsent", when, s.d.purgeOps(), s.d.unsent())
				}
				converged(t, nil, nodes...)
			}
			backup := backups[name]
			for i, when := range []string{"at first", "another branch"} {
				if i > 0 {
					s.forkAgain(nil)
				}
				if backup != "" {
					s.d.mustRestore(s.copyBackup(backup))
				}
				check(when)
			}
		})
	}
}

// Two erasures of the row that were never sent, one after the other: the second note
// does not replace the first, and the values of both stay erased.
func TestTwoUnsentErasuresOfOneRow(t *testing.T) {
	var before, between string
	s, member := sentChange(t, false, func(s *branchClub, member string) {
		before = s.d.backupOf()
		s.d.adjust(member, 7)
	}, func(s *branchClub, member string) { s.d.erase(member, "Musterfrau") })
	s.d.sync()
	s.role(s.d, acl.RoleBoard)
	s.d.sync()
	s.d.onDeleted(member, func() { s.d.edit(member, 2, "Musterfrau", "Edited", nil) })
	between = s.d.backupOf()
	s.d.erase(member, "Musterfrau")
	s.a.lowerRole(s.d, acl.RoleSecretary)
	s.d.sync()
	if n := s.d.count(`SELECT COUNT(*) FROM sync_undone_purges WHERE tbl = 'members' AND own = 1`); n != 2 {
		t.Fatalf("%d erasures noted, want 2", n)
	}
	for _, backup := range []string{before, between} {
		s.d.mustRestore(s.copyBackup(backup))
		s.wantHeld(member, 1, backup)
	}
}

// While the rebuild is not possible, nothing changes and the values are not sent. The
// next sync tries again.
func TestErasedValuesHeldWhileNoRebuild(t *testing.T) {
	openPurgeGate(t)
	for name, outbox := range map[string]bool{"void segment": false, "restored outbox": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleCoach)
			first := s.d.member(3, "First", "Segment").ID
			member := s.b.former(2, "Musterfrau")
			s.b.adjust(member, 5)
			syncAll(s.b, s.d, s.a, s.b, s.d)
			var lost []*acl.Version
			if !outbox {
				v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
				if err != nil {
					t.Fatal(err)
				}
				s.d.refresh()
				lost = append(lost, v)
			}
			s.d.edit(member, 2, "Musterfrau", "Edited", nil)
			s.d.adjust(member, 7)
			if !outbox {
				s.d.sync()
			}
			backup := s.d.backupOf()
			s.d.erase(member, "Musterfrau")
			if outbox {
				s.a.lowerRole(s.d, acl.RoleCoach)
			} else {
				s.choose(lost, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
			}
			s.d.sync()
			s.d.mustRestore(backup)
			s.role(s.d, acl.RoleSecretary)
			putBack := s.remove(layout.SegmentPath(s.b.dev.ID, core, 1))
			state := func() string { return s.d.rows(heldInHistory) + s.d.rows(heldInOutbox) }
			before := state()
			for range 2 {
				rep := s.d.sync()
				if !slices.Contains(rep.Incomplete, core) || len(rep.Snapshots) != 0 || state() != before {
					t.Errorf("incomplete %v, snapshots %v, %s, before %s", rep.Incomplete, rep.Snapshots, state(), before)
				}
				if got := s.d.holding(uint64(len(lost) + 1)); len(got) != 0 {
					t.Errorf("segments %v hold erased values", got)
				}
			}
			putBack()
			s.wantHeld(member, uint64(len(lost)+1), "")
			wantCount(t, 1, []*node{s.a, s.b, s.d}, `SELECT COUNT(*) FROM members WHERE id = ?`, first)
		})
	}
}

// A member made only on the lost branch and erased there before that was sent. The row
// goes out with what it cannot exist without, and no value of it with it.
func TestErasedValuesOfNewRowHeld(t *testing.T) {
	openPurgeGate(t)
	for name, changed := range map[string]bool{"backup before the change": false, "backup after the change": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var backup, made string
			s, _ := sentChange(t, false, func(s *branchClub, _ string) {
				if !changed {
					backup = s.d.backupOf()
				}
				made = s.d.former(5, "Synthetic")
				s.d.adjust(made, 3)
			}, func(s *branchClub, _ string) {
				if changed {
					backup = s.d.backupOf()
				}
				s.d.erase(made, "Synthetic")
			})
			s.d.sync()
			s.d.mustRestore(backup)
			s.role(s.d, acl.RoleSecretary)
			syncAll(s.d, s.a, s.b, s.d)
			s.forkAgain(nil)
			syncAll(s.d, s.a, s.b, s.d)
			nodes := []*node{s.a, s.b, s.d}
			wantCount(t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND first_name = '' AND last_name = ''`, made)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM member_membership WHERE member_id = ? AND years_adjust != 0`, made)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_history WHERE op LIKE '%Synthetic%'`)
			wantCount(t, 0, nodes, `SELECT COUNT(*) FROM sync_pending`)
			if s.d.unsent() != 0 || !s.d.settled() {
				t.Errorf("%d unsent, settled %v", s.d.unsent(), s.d.settled())
			}
			converged(t, nil, nodes...)
		})
	}
}

// No key opens the void segment any more when d takes its changes back while the
// erasure still waits: nothing is left of the change then. It is noted all the same, as a
// backup has it in the history.
func TestErasedValuesHeldOfUnreadableSegment(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleBoard)
	member := s.b.former(2, "Musterfrau")
	s.b.adjust(member, 5)
	syncAll(s.b, s.a, s.c, s.d)
	start := s.a.club.Head().ACL.Version
	// Selected at the end. Nobody sees it before.
	v := s.c.lowerRole(s.d, acl.RoleSecretary)
	body, sig := s.remove(v.Path()), s.remove(layout.SigPath(v.Path()))
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.a.sync()
	s.d.sync()
	s.d.edit(member, 2, "Musterfrau", "Edited", nil)
	s.d.sync()
	backup := s.d.backupOf()
	s.d.erase(member, "Musterfrau")
	body()
	sig()
	s.selects(s.c, slices.Clone(s.a.club.Chain()[start:]))
	s.dropKey(s.d, 2)
	s.d.sync()
	s.d.sync() // undoes the erasure, once the history holds the change no more
	if s.d.purgeOps() != 0 || s.d.unsent() != 0 || !s.d.settled() {
		t.Fatalf("%d erasures, %d unsent, settled %v", s.d.purgeOps(), s.d.unsent(), s.d.settled())
	}
	s.d.mustRestore(backup)
	wantCount(t, 1, []*node{s.d}, heldInHistory)
	s.dropStoredKey(2)
	syncAll(s.d, s.c, s.d)
	nodes := []*node{s.c, s.d}
	wantCount(t, 1, nodes, hasName, member, "Erika")
	wantCount(t, 0, nodes, heldInHistory)
	converged(t, nil, nodes...)
}

// dropStoredKey takes a key from the database of d that a backup brought back.
func (s *branchClub) dropStoredKey(epoch uint64) {
	s.t.Helper()
	for _, table := range []string{"sync_keys", "sync_key_drafts"} {
		s.d.exec(`DELETE FROM `+table+` WHERE scope = ? AND epoch = ?`, core, epoch)
	}
}

// Whether the values may come back depends on whether the erasure was sent. While the
// segment that may hold it is not in the folder, the erasure stays applied and waits.
func TestRestoredErasureWaitsForItsSegment(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	member := s.b.former(2, "Musterfrau")
	syncAll(s.b, s.a, s.d)
	s.d.edit(member, 2, "Musterfrau", "Edited", nil)
	s.d.erase(member, "Musterfrau")
	backup := s.d.backupOf()
	syncAll(s.d, s.a, s.b)
	unread := func(want bool) {
		t.Helper()
		defer s.d.eng.withKeys()()
		own, err := s.d.eng.ownOps(ctx, s.d.club.Chain(), core)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := s.d.eng.unreadOwn(ctx, core, own); err != nil || got != want {
			t.Errorf("a segment that is not known: %v, %v, want %v", got, err, want)
		}
	}
	_, last := s.d.stream(s.d.dev.ID, core)
	s.a.lowerRole(s.d, acl.RoleSecretary)
	s.d.mustRestore(backup)
	// As if the stream was settled and the file went away before it was read back.
	putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, uint64(last)))
	s.d.exec(`UPDATE sync_streams SET own_checked = 1 WHERE device_id = ?`, s.d.dev.ID)
	unread(true)
	for range 2 {
		rep := s.d.sync()
		if s.d.named("Musterfrau") != 0 || !slices.Contains(rep.Incomplete, core) || s.d.count(`SELECT COUNT(*) FROM sync_undone_purges WHERE tbl = 'members'`) != 0 {
			t.Errorf("%d named, incomplete %v", s.d.named("Musterfrau"), rep.Incomplete)
		}
	}
	putBack()
	unread(false)
	syncAll(s.d, s.a, s.b, s.d)
	unread(false)
	nodes := []*node{s.a, s.b, s.d}
	wantCount(t, 0, nodes, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
	if s.d.unsent() != 0 || len(s.d.missing()) != 0 {
		t.Errorf("%d unsent, missing %v", s.d.unsent(), s.d.missing())
	}
	converged(t, nil, nodes...)
}
