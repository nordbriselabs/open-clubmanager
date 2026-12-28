package engine

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// The tests of this file cover final erasures that were confirmed on this device
// and never sent, because it lost the right to administer before (#746).

// unsentErasure returns a club in which d, an admin, has erased a member that
// everybody knows, and not synced since. An edit of the member and a new other
// member wait too.
func unsentErasure(t *testing.T) (s *branchClub, erased, other string) {
	t.Helper()
	openPurgeGate(t)
	s = newBranchClub(t, acl.RoleCoach)
	erased = s.d.former(2, "Musterfrau")
	in := store.MemberInput{Number: 2, FirstName: "Erika", LastName: "Musterfrau", ExitDate: ptrTo(time.Now().AddDate(0, 0, -2)),
		Contact: store.MemberContact{Phone: ptrTo("0123")}}
	if _, err := s.d.store.UpdateMember(ctx, erased, in); err != nil {
		t.Fatal(err)
	}
	syncAll(s.d, s.a, s.b)
	in.FirstName, in.Comment, in.Contact.Phone = "Edited", ptrTo("Waiting"), ptrTo("0999")
	if _, err := s.d.store.UpdateMember(ctx, erased, in); err != nil {
		t.Fatal(err)
	}
	other = s.d.member(3, "Other", "Change").ID
	s.d.erase(erased, "Musterfrau")
	if s.d.purgeOps() != 2 || s.d.named("Musterfrau") != 0 {
		t.Fatalf("%d erasures wait: %s", s.d.purgeOps(), s.d.takenBack())
	}
	return s, erased, other
}

// undoneRows are the entries the sync status has for the member of unsentErasure.
func undoneRows(member string) []UndonePurge {
	return []UndonePurge{
		{Table: "member_contacts", PK: `{"member_id":"` + member + `"}`, Scope: db.ScopeMembersContact, Own: true},
		undoneMember(member, true),
	}
}

func (s *branchClub) admin(n *node) {
	s.t.Helper()
	if _, err := s.a.club.ChangeRole(ctx, n.dev.ID, acl.RoleBoard); err != nil {
		s.t.Fatal(err)
	}
}

// wantNotSent fails unless d has sent no erasure, but everything else, all have
// the same data with the values from before the erasure, and the status of d names
// the rows. Then a new confirmation is sent.
func (s *branchClub) wantNotSent(erased, other string) {
	s.t.Helper()
	nodes := []*node{s.a, s.b, s.d}
	if s.d.purgeOps() != 0 || s.d.count(`SELECT COUNT(*) FROM sync_outbox`) != 0 {
		s.t.Errorf("%d erasures sent or to send, waiting: %s", s.d.purgeOps(), s.d.takenBack())
	}
	wantCount(s.t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND first_name = 'Erika' AND last_name = 'Musterfrau' AND comment IS NULL`, erased)
	wantCount(s.t, 1, nodes, `SELECT COUNT(*) FROM member_contacts WHERE member_id = ? AND phone = '0123'`, erased)
	wantCount(s.t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND first_name = 'Other'`, other)
	wantCount(s.t, 0, nodes, `SELECT COUNT(*) FROM sync_field_clock WHERE purged = 1`)
	s.d.wantUndone(undoneRows(erased)...)
	converged(s.t, nil, nodes...)

	// Nor does a snapshot carry the erasure to the others.
	s.d.eng.SnapshotSegments = 1
	s.d.member(8, "One", "More")
	s.d.sync()
	s.d.member(9, "One", "More")
	s.d.sync()
	snaps := s.d.periodicOf(core, s.d.dev.ID)
	if len(snaps) == 0 {
		s.t.Fatal("d writes no snapshot")
	}
	if s.a.sync(); s.a.validSnapshot(snaps[len(snaps)-1]).state.HasPurges() {
		s.t.Error("the snapshot of d holds the erasure")
	}

	s.d.erase(erased, "Musterfrau")
	syncAll(s.d, s.a, s.b)
	wantCount(s.t, 0, nodes, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
	wantCount(s.t, 0, nodes, `SELECT COUNT(*) FROM member_contacts WHERE phone = '0123'`)
	s.d.wantUndone()
	converged(s.t, nil, nodes...)
}

// d loses the right to administer before it sends the erasure, and gets it back.
// Whether it synced in between or not, the erasure needs a new confirmation.
func TestUnsentPurgeAfterAdminLoss(t *testing.T) {
	openPurgeGate(t)
	for name, c := range map[string]struct {
		role   string
		synced bool
	}{
		"synced in between":    {acl.RoleSecretary, true},
		"no right to write":    {acl.RoleCoach, true},
		"loss seen afterwards": {acl.RoleSecretary, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, erased, other := unsentErasure(t)
			s.a.lowerRole(s.d, c.role)
			if c.synced {
				syncAll(s.d, s.a, s.b)
				if c.role == acl.RoleSecretary {
					s.d.wantUndone(undoneRows(erased)...)
				} else {
					s.d.wantUndone(undoneMember(erased, true)) // it may not read the contacts
				}
				if s.d.named("Musterfrau") != 1 {
					t.Error("the values are not back")
				}
			}
			s.admin(s.d)
			syncAll(s.d, s.a, s.b, s.d)
			s.wantNotSent(erased, other)
		})
	}
}

// As before, but only on a branch of the ACL that lost: in the selected chain d
// is an admin all the time. That does not depend on the clock of d, which may have
// run ahead when the erasure was confirmed.
func TestUnsentPurgeAdminLossOnLostBranch(t *testing.T) {
	openPurgeGate(t)
	for name, clock := range map[string]time.Duration{"clock right": 0, "clock set back": -time.Hour} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, erased, other := unsentErasure(t)
			s.d.club.Now = func() time.Time { return time.Now().Add(clock) }
			v := s.b.lowerRole(s.d, acl.RoleSecretary)
			putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
			s.d.sync()
			if s.d.purgeOps() == 0 {
				t.Fatal("the erasure was undone although a value cannot be read back")
			}
			s.d.wantUndone(undoneRows(erased)...)
			putBack()
			s.choose([]*acl.Version{v}, s.unchanged)
			syncAll(s.d, s.a, s.b, s.d)
			s.wantNotSent(erased, other)
		})
	}
}

// d was no admin on a branch it left before it confirms the erasure. That does not
// spend the confirmation, also if its clock ran ahead when it left the branch.
func TestUnsentPurgeConfirmedAfterLostBranch(t *testing.T) {
	openPurgeGate(t)
	for name, clock := range map[string]time.Duration{"clock right": 0, "clock set back": time.Hour} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleCoach)
			erased := s.d.former(2, "Musterfrau")
			syncAll(s.d, s.a, s.b)
			s.d.club.Now = func() time.Time { return time.Now().Add(clock) }
			v := s.b.lowerRole(s.d, acl.RoleSecretary)
			s.d.sync()
			s.choose([]*acl.Version{v}, s.unchanged)
			syncAll(s.d, s.a, s.b)
			if n := s.d.count(`SELECT COUNT(*) FROM sync_acl_branches WHERE left_at IS NOT NULL`); n != 1 {
				t.Fatalf("d left %d versions", n)
			}
			s.d.club.Now = time.Now
			s.d.erase(erased, "Musterfrau")
			syncAll(s.d, s.a, s.b)
			wantCount(t, 0, []*node{s.a, s.b, s.d}, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
			s.d.wantUndone()
			converged(t, nil, s.a, s.b, s.d)
		})
	}
}

// An admin that never lost the right sends the erasure it confirmed, also after a
// change of branch and after a restore.
func TestUnsentPurgeOfAdminIsSent(t *testing.T) {
	openPurgeGate(t)
	for name, between := range map[string]func(s *branchClub){
		"rights unchanged": func(s *branchClub) {
			if _, err := s.unchanged(); err != nil {
				s.t.Fatal(err)
			}
		},
		"lost branch": func(s *branchClub) {
			v := s.b.oldRaise(s.c, acl.RoleBoard)
			s.d.refresh()
			s.choose([]*acl.Version{v}, s.unchanged)
		},
		"restored": func(s *branchClub) { s.d.mustRestore(s.d.backupOf()) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _, other := unsentErasure(t)
			between(s)
			syncAll(s.d, s.a, s.b)
			for _, n := range []*node{s.a, s.b, s.d} {
				if n.named("Musterfrau") != 0 || !n.has(other) {
					t.Errorf("%s: %d named, other member %v", n.name, n.named("Musterfrau"), n.has(other))
				}
				n.wantUndone()
			}
			converged(t, nil, s.a, s.b, s.d)
		})
	}
}

// A backup made while the erasure waited is restored later. It holds the erasure
// in its outbox once more.
func TestUnsentPurgeFromBackup(t *testing.T) {
	openPurgeGate(t)
	for name, history := range map[string]func(s *branchClub, restore func()){
		"admin again before the restore": func(s *branchClub, restore func()) {
			s.a.lowerRole(s.d, acl.RoleSecretary)
			syncAll(s.d, s.a, s.b)
			s.admin(s.d)
			syncAll(s.d, s.a, s.b)
			restore()
		},
		"admin again after the restore": func(s *branchClub, restore func()) {
			s.a.lowerRole(s.d, acl.RoleSecretary)
			syncAll(s.d, s.a, s.b)
			restore()
			s.d.sync()
			s.d.sync()
			s.admin(s.d)
		},
		"never synced as an admin again": func(s *branchClub, restore func()) {
			s.a.lowerRole(s.d, acl.RoleSecretary)
			s.d.sync()
			restore()
			s.admin(s.d)
		},
		"loss on a lost branch": func(s *branchClub, restore func()) {
			v := s.b.lowerRole(s.d, acl.RoleSecretary)
			s.d.sync()
			s.choose([]*acl.Version{v}, s.unchanged)
			syncAll(s.d, s.a, s.b)
			restore()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, erased, other := unsentErasure(t)
			backup := s.d.backupOf()
			history(s, func() { s.d.mustRestore(backup) })
			syncAll(s.d, s.a, s.b, s.d)
			s.wantNotSent(erased, other)
		})
	}
}

// The same backup, but the erasure was sent while d was still an admin. It counts
// for everybody, also after d lost the right and restored the backup: d reads it
// back from its own segment, and nothing has to be repeated.
func TestSentPurgeFromBackupCounts(t *testing.T) {
	openPurgeGate(t)
	for name, back := range map[string]bool{"no admin any more": false, "admin again": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _, other := unsentErasure(t)
			backup := s.d.backupOf()
			syncAll(s.d, s.a, s.b)
			s.a.lowerRole(s.d, acl.RoleSecretary)
			s.d.sync()
			if back {
				s.admin(s.d)
			}
			s.d.mustRestore(backup)
			syncAll(s.d, s.a, s.b)
			for _, n := range []*node{s.a, s.b, s.d} {
				if n.named("Musterfrau") != 0 || !n.has(other) {
					t.Errorf("%s: %d named, other member %v", n.name, n.named("Musterfrau"), n.has(other))
				}
				n.wantUndone()
			}
			if twice := s.d.sentTwice(); twice != "" {
				t.Errorf("sent twice: %s", twice)
			}
			converged(t, nil, s.a, s.b, s.d)
		})
	}
}

// The waiting erasure does not hold up the own stream, a segment of which became
// void, nor the changes that have to get another clock epoch.
func TestUnsentPurgeHoldsNothingUp(t *testing.T) {
	s, erased, other := unsentErasure(t)
	// The outbox so far waits until the void segment is written.
	s.d.exec(`CREATE TABLE kept AS SELECT * FROM sync_outbox`)
	s.d.exec(`DELETE FROM sync_outbox`)
	v := s.b.raiseClock(s.mem, core)
	s.d.sync()
	void := s.d.member(4, "Void", "Segment").ID
	s.d.sync()
	s.d.exec(`UPDATE kept SET clock_epoch = 2 WHERE scope = ?`, core)
	s.d.exec(`INSERT INTO sync_outbox SELECT * FROM kept`)
	s.d.exec(`DROP TABLE kept`)
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	if _, err := s.a.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleSecretary); err != nil {
		t.Fatal(err)
	}
	rep := s.d.sync()
	if !s.d.settled() || s.d.raised() != 0 || s.d.unsent() != 0 || rep.Unwritten != 0 || len(rep.Incomplete) != 0 {
		t.Errorf("settled %v, %d of the lost clock epoch, %d unsent, incomplete %v", s.d.settled(), s.d.raised(), s.d.unsent(), rep.Incomplete)
	}
	if got := s.d.voids(s.d, core); got == "" {
		t.Error("no void segment")
	}
	s.a.sync()
	if !s.a.has(void) || !s.a.has(other) {
		t.Errorf("a: change of the void segment %v, waiting one %v", s.a.has(void), s.a.has(other))
	}
	s.admin(s.d)
	syncAll(s.d, s.a, s.b)
	s.wantNotSent(erased, other)
}

// While the values the erasure took cannot be read back, it stays applied on d,
// but is not sent, and the status names the rows. Other changes are sent, also one
// that has to get another clock epoch, and it is undone once that is possible.
func TestUnsentPurgeWaitsForOwnFile(t *testing.T) {
	s, erased, other := unsentErasure(t)
	// A base that covers the file, so that d can rebuild without it.
	s.a.eng.SnapshotSegments = 1
	if rep := s.a.sync(); !slices.Contains(rep.Snapshots, core) {
		t.Fatalf("a wrote snapshots of %v", rep.Snapshots)
	}
	putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
	s.a.lowerRole(s.d, acl.RoleSecretary)
	s.d.exec(`UPDATE sync_outbox SET clock_epoch = 9 WHERE json_extract(op, '$.pk.id') = ?`, other)
	for i := range 3 {
		if i == 2 {
			s.admin(s.d)
		}
		rep := s.d.sync()
		if s.d.named("Musterfrau") != 0 || !slices.Contains(rep.Incomplete, core) || len(rep.Snapshots) != 0 {
			t.Errorf("sync %d: %d named, incomplete %v, snapshots %v", i, s.d.named("Musterfrau"), rep.Incomplete, rep.Snapshots)
		}
		s.d.wantUndone(undoneRows(erased)...)
	}
	s.a.sync()
	if !s.a.has(other) || s.a.named("Musterfrau") != 1 {
		t.Errorf("a: other member %v, %d named", s.a.has(other), s.a.named("Musterfrau"))
	}
	putBack()
	syncAll(s.d, s.a, s.b, s.d)
	s.wantNotSent(erased, other)
}

// When the confirmation of a waiting erasure is spent.
func TestConfirmationSpent(t *testing.T) {
	n := newNode(t, "n", nil)
	hashes := byte(0)
	version := func(role string, prev *acl.Version) *acl.Version {
		a := &acl.ACL{Roles: acl.DefaultRoles(), Devices: []acl.Device{{DeviceID: "x", Role: role, Status: acl.StatusActive}}}
		if role == "" {
			a.Devices = nil
		}
		if prev != nil {
			h := prev.Hash()
			a.Prev = &h
		}
		hashes++
		return &acl.Version{ACL: a, Sum: [32]byte{hashes}}
	}
	const admin, other = acl.RoleBoard, acl.RoleSecretary
	none := version("", nil)
	joined := version(other, none)
	raised := version(admin, joined)
	same := version(admin, raised)
	lowered := version(other, raised)
	again := version(admin, lowered)
	branch := version(other, raised)
	branchAdmin := version(admin, branch)
	unreadable := version(admin, raised)
	type left struct {
		*acl.Version
		then, at any // left_at at the confirmation ("" if not left yet) and now
	}
	// By a clock set back before the confirmation.
	const early, late = "2001-01-02T11:00:00.000Z", "2001-01-02T13:00:00.000Z"
	for name, c := range map[string]struct {
		chain     []*acl.Version
		confirmed string
		left      []left
		want      bool
	}{
		"admin since":                    {[]*acl.Version{none, joined, raised, same}, raised.Hash(), nil, false},
		"no admin now":                   {[]*acl.Version{none, joined, raised, lowered}, raised.Hash(), nil, true},
		"no admin in between":            {[]*acl.Version{none, joined, raised, lowered, again}, raised.Hash(), nil, true},
		"confirmed after that":           {[]*acl.Version{none, joined, raised, lowered, again}, again.Hash(), nil, false},
		"not known when, always admin":   {[]*acl.Version{none, version(admin, none)}, "", nil, false},
		"not known when":                 {[]*acl.Version{none, joined, raised}, "", nil, true},
		"unknown version":                {[]*acl.Version{none, joined, raised}, same.Hash(), nil, true},
		"on a branch left":               {[]*acl.Version{none, joined, raised, version(admin, raised)}, same.Hash(), []left{{same, "", early}}, false},
		"on a branch left, no admin now": {[]*acl.Version{none, joined, raised, lowered, again}, same.Hash(), []left{{same, "", early}}, true},
		"loss on a branch left":          {[]*acl.Version{none, joined, raised, same}, raised.Hash(), []left{{branch, "", early}}, true},
		"loss on a branch left before":   {[]*acl.Version{none, joined, raised, same}, raised.Hash(), []left{{branch, early, early}}, false},
		"left before and again":          {[]*acl.Version{none, joined, raised, same}, raised.Hash(), []left{{branch, late, early}}, true},
		"loss on another branch left":    {[]*acl.Version{none, joined, raised, same}, raised.Hash(), []left{{branch, early, early}, {lowered, "", early}}, true},
		"loss on a branch, not known when": {
			[]*acl.Version{none, joined, raised, same}, raised.Hash(), []left{{branch, "", nil}}, true},
		"left before, not known when": {
			[]*acl.Version{none, joined, raised, same}, raised.Hash(), []left{{branch, nil, nil}}, false},
		"left before, but not recorded": {
			[]*acl.Version{none, version(admin, none)}, "", []left{{branch, early, early}}, true},
		"confirmed on that branch later": {[]*acl.Version{none, joined, raised, same}, branchAdmin.Hash(), []left{{branch, "", early}, {branchAdmin, "", early}}, false},
		"branch that cannot be read":     {[]*acl.Version{none, joined, raised, same}, raised.Hash(), []left{{unreadable, "", early}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			n.exec(`DELETE FROM sync_acl_branches`)
			n.exec(`DELETE FROM sync_outbox`)
			n.exec(`INSERT INTO sync_acl_branches (hash, version, body, sig) VALUES ('competitor', 9, x'00', x'00')`) // never accepted
			leave := func(l left, at any) {
				body, err := l.Encode()
				if err != nil {
					t.Fatal(err)
				}
				if l.Version == unreadable {
					body = []byte("{")
				}
				n.exec(`INSERT INTO sync_acl_branches (hash, version, body, sig, left_at, recheck) VALUES (?, 3, ?, x'00', ?, 'due')
					ON CONFLICT (hash) DO UPDATE SET left_at = excluded.left_at`, l.Hash(), body, at)
			}
			for _, l := range c.left {
				if l.then != "" {
					leave(l, l.then)
				}
			}
			n.exec(`INSERT INTO sync_outbox (scope, hlc, op, purge_acl, purge_left) VALUES
				(?1, '0000019a1b2c-0001', '{"t":"members","pk":{"id":"m"},"hlc":"0000019a1b2c-0001","set":{"deleted_at":"x"},"purge":["*"]}', NULLIF(?2, ''),
				 CASE WHEN ?2 != '' THEN `+db.LeftVersions+` END),
				(?1, '0000019a1b2c-0002', '{"t":"members","pk":{"id":"m"},"hlc":"0000019a1b2c-0002","set":{"first_name":"X"}}', NULL, NULL)`, core, c.confirmed)
			for _, l := range c.left {
				leave(l, l.at)
			}
			entries, err := readMarkedOutbox(ctx, n.conn, c.chain, "x")
			if err != nil || len(entries) != 2 {
				t.Fatal(entries, err)
			}
			if entries[0].spent != c.want || entries[1].spent {
				t.Errorf("spent %v, want %v; other change %v", entries[0].spent, c.want, entries[1].spent)
			}
		})
	}
}

// Undoing the erasure is one transaction: aborted, it changed nothing, and the
// erasure is still not sent.
func TestUnsentPurgeUndoAborted(t *testing.T) {
	s, erased, other := unsentErasure(t)
	s.a.lowerRole(s.d, acl.RoleSecretary)
	s.d.exec(`CREATE TRIGGER broken BEFORE INSERT ON sync_undone_purges BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	for i := range 2 {
		if i == 1 {
			s.admin(s.d)
		}
		s.d.refresh()
		if _, err := s.d.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "broken") {
			t.Fatalf("sync: %v", err)
		}
		if s.d.named("Musterfrau") != 0 || s.d.purgeOps() == 0 || s.d.count(`SELECT COUNT(*) FROM sync_history WHERE json_extract(op, '$.purge') IS NOT NULL`) != 0 {
			t.Errorf("%d named, %d erasures: %s", s.d.named("Musterfrau"), s.d.purgeOps(), s.d.takenBack())
		}
		s.d.wantUndone(undoneRows(erased)...)
	}
	s.d.exec(`DROP TRIGGER broken`)
	syncAll(s.d, s.a, s.b, s.d)
	s.wantNotSent(erased, other)
}
