package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// The tests of this file cover final erasures of a branch of the ACL the root
// key decided against (ADR 0010, section 2, "Purges").

// former creates a member who has left the club.
func (n *node) former(number int, last string) string {
	n.t.Helper()
	m := n.member(number, "Erika", last)
	in := store.MemberInput{Number: number, FirstName: "Erika", LastName: last, ExitDate: ptrTo(time.Now().AddDate(0, 0, -2))}
	if _, err := n.store.UpdateMember(ctx, m.ID, in); err != nil {
		n.t.Fatal(err)
	}
	return m.ID
}

// erase erases a member of former for good.
func (n *node) erase(member, last string) {
	n.t.Helper()
	if _, err := n.store.EraseMember(ctx, member, store.EraseInput{ConfirmLastName: last, Today: time.Now()},
		func(db.Scope) bool { return true }, replica.PurgeOwn); err != nil {
		n.t.Fatal(err)
	}
}

// named returns the number of members with the last name.
func (n *node) named(last string) int {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM members WHERE last_name = ?`, last)
}

// purgeOps returns the number of final erasures n has sent or would send.
func (n *node) purgeOps() int {
	n.t.Helper()
	return n.count(`SELECT (SELECT COUNT(*) FROM sync_outbox WHERE json_extract(op, '$.purge') IS NOT NULL)
		+ (SELECT COUNT(*) FROM sync_history WHERE json_extract(op, '$.purge') IS NOT NULL)`)
}

func (n *node) undone() []UndonePurge {
	n.t.Helper()
	out, err := UndonePurges(ctx, n.conn, n.club.Chain(), n.dev.ID)
	if err != nil {
		n.t.Fatal(err)
	}
	return out
}

func (n *node) wantUndone(want ...UndonePurge) {
	n.t.Helper()
	if got := n.undone(); !slices.Equal(got, want) {
		n.t.Errorf("%s: undone erasures %+v, want %+v", n.name, got, want)
	}
}

func undoneMember(id string, own bool) UndonePurge {
	return UndonePurge{Table: "members", PK: op.EncodePK(map[string]any{"id": id}), Scope: core, Own: own}
}

// erasedOnBranch lets d, still an admin on the lost branch, erase a member
// there and rename another one. In the selected chain d may still write
// members.core, but is no admin.
func erasedOnBranch(t *testing.T) (s *branchClub, erased, renamed string) {
	t.Helper()
	openPurgeGate(t)
	s = newBranchClub(t, acl.RoleCoach)
	erased = s.d.former(2, "Musterfrau")
	renamed = s.d.member(3, "Old", "Name").ID
	syncAll(s.d, s.a, s.b)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	s.d.rename(renamed, 3, "New")
	s.d.erase(erased, "Musterfrau")
	s.follow(s.d, s.b)
	if s.d.named("Musterfrau") != 0 || s.b.named("Musterfrau") != 0 {
		t.Fatal("the member was not erased on the lost branch")
	}
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleSecretary), nil })
	return s, erased, renamed
}

// A final erasure in a void segment, whose author is no admin any more, does
// not hold up the changes next to it: it is left out of the rebuild, the
// values are back, everybody ends with the same data, and the erasure is never
// sent by itself, also not once the device is an admin again.
func TestSettleOwnPurgeWithoutAdmin(t *testing.T) {
	s, erased, renamed := erasedOnBranch(t)
	syncAll(s.d, s.a, s.b, s.d)
	// b is an admin and had applied the erasure, a never did.
	own, foreign := []UndonePurge{undoneMember(erased, true)}, []UndonePurge{undoneMember(erased, false)}
	s.d.wantUndone(own...)
	s.b.wantUndone(foreign...)
	s.a.wantUndone()
	if !s.d.settled() || s.d.unsent() != 0 || s.d.purgeOps() != 0 {
		t.Errorf("settled %v, %d unsent, %d erasures kept", s.d.settled(), s.d.unsent(), s.d.purgeOps())
	}
	for _, n := range []*node{s.a, s.b, s.d} {
		if n.named("Musterfrau") != 1 || n.count(`SELECT COUNT(*) FROM members WHERE id = ? AND first_name = 'New'`, renamed) != 1 {
			t.Errorf("%s: %s", n.name, n.rows(`SELECT first_name, last_name FROM members`))
		}
	}
	converged(t, nil, s.a, s.b, s.d)

	if _, err := s.a.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	syncAll(s.d, s.a, s.b)
	if s.a.named("Musterfrau") != 1 || s.d.purgeOps() != 0 {
		t.Error("the member was erased without a new confirmation")
	}
	s.d.wantUndone(own...)

	// Once an admin repeats the deletion, nobody names the row any more.
	s.a.erase(erased, "Musterfrau")
	syncAll(s.a, s.b, s.d)
	s.b.wantUndone()
	s.d.wantUndone()
	if s.d.named("Musterfrau") != 0 {
		t.Error("the repeated erasure did not reach d")
	}
	converged(t, nil, s.a, s.b, s.d)
}

// An admin sends its own final erasure of a void segment only with a new confirmation if
// it was no admin in between on the selected branch. See resentpurge_test.go, also for one
// that was an admin all the time.
func TestSettleOwnPurgeAsAdmin(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	erased := s.d.former(2, "Musterfrau")
	syncAll(s.d, s.a, s.b)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	s.d.erase(erased, "Musterfrau")
	s.d.sync()
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	if _, err := s.a.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	syncAll(s.d, s.a, s.b)
	if got := s.a.voids(s.d, core); got != "2-2 no_write" || s.a.named("Musterfrau") != 1 || s.d.purgeOps() != 0 {
		t.Errorf("void %q, %d members named on a, %d erasures", got, s.a.named("Musterfrau"), s.d.purgeOps())
	}
	s.d.wantUndone(undoneMember(erased, true))
	converged(t, nil, s.a, s.b, s.d)

	s.d.erase(erased, "Musterfrau")
	syncAll(s.d, s.a, s.b)
	if s.a.named("Musterfrau") != 0 {
		t.Error("the confirmed erasure did not reach a")
	}
	for _, n := range []*node{s.a, s.b, s.d} {
		n.wantUndone()
	}
	converged(t, nil, s.a, s.b, s.d)
}

// The scope stays as it was, with nothing recorded, while a value the erasure
// took from the history cannot be read back, and after an interruption. A new
// change is still sent, and the next sync that can do it settles the stream.
func TestSettleOwnPurgeNotPossible(t *testing.T) {
	openPurgeGate(t)
	for name, block := range map[string]func(s *branchClub, erased string) (unblock func()){
		"own file missing": func(s *branchClub, _ string) func() {
			return s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
		},
		"change not in any file": func(s *branchClub, erased string) func() {
			clock := hlcAt(time.Now().Add(-time.Hour), 1)
			s.d.exec(`INSERT INTO sync_history (scope, device_id, seq, tbl, pk, clock_epoch, hlc, op) VALUES (?1, ?2, 2, 'members', json_object('id', ?3), 1, ?4,
				json_object('t', 'members', 'pk', json_object('id', ?3), 'hlc', ?4, 'set', json_object('comment', NULL)))`, core, s.d.dev.ID, erased, clock)
			return func() { s.d.exec(`DELETE FROM sync_history WHERE hlc = ?`, clock) }
		},
		"interrupted": func(s *branchClub, _ string) func() {
			s.d.exec(`CREATE TRIGGER broken BEFORE INSERT ON sync_undone_purges BEGIN SELECT RAISE(ABORT, 'broken'); END`)
			return func() { s.d.exec(`DROP TRIGGER broken`) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, erased, _ := erasedOnBranch(t)
			unblock := block(s, erased)
			own := s.d.rows(`SELECT * FROM sync_history WHERE device_id = ? ORDER BY id`, s.d.dev.ID)
			for range 2 {
				s.d.refresh()
				if _, err := s.d.eng.Sync(ctx); (err != nil) != (name == "interrupted") {
					t.Fatal(err)
				}
			}
			s.d.wantUndone()
			if s.d.settled() || s.d.unsent() != 0 || s.d.purgeOps() != 1 || s.d.rows(`SELECT * FROM sync_history WHERE device_id = ? ORDER BY id`, s.d.dev.ID) != own {
				t.Errorf("settled %v, %d unsent, %d erasures, or the history changed", s.d.settled(), s.d.unsent(), s.d.purgeOps())
			}
			unblock()
			syncAll(s.d, s.a, s.b)
			s.d.wantUndone(undoneMember(erased, true))
			if !s.d.settled() || s.d.named("Musterfrau") != 1 {
				t.Errorf("settled %v, %d members named", s.d.settled(), s.d.named("Musterfrau"))
			}
			converged(t, nil, s.a, s.b, s.d)
		})
	}
}

// An edit that was still waiting when the member was erased lost its values
// for good. It does not overwrite those of the others with empty ones. An edit
// sent before the erasure, in an earlier void segment, arrives with its values,
// and a member made only there is kept.
func TestSettleOwnPurgeWithWaitingEdit(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	erased, sent := s.d.member(2, "Erika", "Musterfrau").ID, s.d.former(5, "Before")
	syncAll(s.d, s.a, s.b)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	if _, err := s.d.store.UpdateMember(ctx, sent, store.MemberInput{Number: 5, FirstName: "Erika", LastName: "Sent",
		ExitDate: ptrTo(time.Now().AddDate(0, 0, -2))}); err != nil {
		t.Fatal(err)
	}
	s.d.sync()
	s.d.erase(sent, "Sent")
	in := store.MemberInput{Number: 2, FirstName: "Edited", LastName: "Musterfrau", ExitDate: ptrTo(time.Now().AddDate(0, 0, -2))}
	if _, err := s.d.store.UpdateMember(ctx, erased, in); err != nil {
		t.Fatal(err)
	}
	s.d.erase(erased, "Musterfrau")
	onlyThere := s.d.former(4, "Synthetic")
	s.d.erase(onlyThere, "Synthetic")
	s.d.sync()
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	if _, err := s.a.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleSecretary); err != nil {
		t.Fatal(err)
	}
	syncAll(s.d, s.a, s.b)
	if got := s.a.voids(s.d, core); got != "2-3 no_write" {
		t.Errorf("void segments %q", got)
	}
	const kept = `SELECT COUNT(*) FROM members WHERE first_name = 'Erika' AND last_name = 'Musterfrau' AND deleted_at IS NOT NULL`
	if !s.d.settled() || s.a.count(kept) != 1 || s.d.count(kept) != 1 || s.a.named("Sent") != 1 || s.d.named("Sent") != 1 || !s.a.has(onlyThere) {
		t.Errorf("settled %v, a: %s", s.d.settled(), s.a.rows(`SELECT first_name, last_name, deleted_at FROM members`))
	}
	if got := s.d.undone(); len(got) != 3 {
		t.Errorf("%+v, want all three members", got)
	}
	converged(t, nil, s.a, s.b, s.d)
}

// After a restore the database still names the row whose deletion has to be
// repeated, also if the backup knows nothing about it, and if it is one from
// the lost branch, with the erasure applied.
func TestUndonePurgeKeptByRestore(t *testing.T) {
	s, erased, _ := erasedOnBranch(t)
	branch := s.b.backupOf()
	syncAll(s.d, s.a, s.b)
	want := undoneMember(erased, false)
	s.b.exec(`DELETE FROM sync_undone_purges`)
	without := s.b.backupOf()
	s.b.exec(`INSERT INTO sync_undone_purges (tbl, pk, scope) VALUES (?, ?, ?)`, want.Table, want.PK, want.Scope)
	for _, backup := range []string{without, branch} {
		s.b.mustRestore(backup)
		s.b.sync()
		s.b.wantUndone(want)
		converged(t, nil, s.a, s.b, s.d)
	}
}

// Back on the branch the erasure was made on, it counts: the device reads it
// back from its own segment, and nothing has to be repeated.
func TestUndonePurgeCountsAgain(t *testing.T) {
	s, erased, _ := erasedOnBranch(t)
	fork := s.b.club.Head().ACL.Version - 1
	s.d.sync()
	s.d.wantUndone(undoneMember(erased, true))
	s.outvote(s.b, s.a.club.Chain()[fork:])
	syncAll(s.d, s.b, s.d)
	if !s.d.settled() || s.d.named("Musterfrau") != 0 {
		t.Errorf("settled %v, %d members named", s.d.settled(), s.d.named("Musterfrau"))
	}
	s.d.wantUndone()
	converged(t, nil, s.b, s.d)
}
