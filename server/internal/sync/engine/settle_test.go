package engine

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// The tests of this file cover an author whose own segments became void when
// the root key decided for another branch (ADR 0010, section 2).

// unsent returns the number of changes of members.core in n's outbox.
func (n *node) unsent() int {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM sync_outbox WHERE scope = ?`, core)
}

// settled reports whether n's own stream of members.core is.
func (n *node) settled() bool {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM sync_streams WHERE device_id = ? AND scope = ? AND own_checked = 1`, n.dev.ID, core) == 1
}

func (n *node) rename(member string, number int, name string) {
	n.t.Helper()
	if _, err := n.store.UpdateMember(ctx, member, store.MemberInput{Number: number, FirstName: name, LastName: "X"}); err != nil {
		n.t.Fatal(err)
	}
}

// The changes of a void segment reach the others under the next seq with their
// original clocks, together with one that was still waiting. The void file
// stays as it is, a value somebody else changed later wins, and the author may
// then vouch for its state again.
func TestSettleSendsVoidChangesAgain(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	both := s.b.member(5, "Before", "Fork").ID
	syncAll(s.b, s.a, s.d)
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.sync()
	s.b.rename(both, 5, "Older")
	member := s.b.member(2, "Raised", "Epoch").ID
	s.b.sync()
	time.Sleep(2 * time.Millisecond)
	s.a.rename(both, 5, "Newer")
	waiting := s.b.member(3, "Not", "Sent").ID
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	void := layout.SegmentPath(s.b.dev.ID, core, 2)
	file, err := s.mem.Get(ctx, void)
	if err != nil {
		t.Fatal(err)
	}
	clocks := `SELECT col, clock_epoch, hlc, device_id FROM sync_field_clock WHERE tbl = 'members' AND pk LIKE ? ORDER BY col`
	want := s.b.rows(clocks, "%"+member+"%")

	s.b.eng.SnapshotSegments = 1
	if rep := s.b.sync(); rep.Written != 1 || rep.Unwritten != 0 || len(rep.Incomplete) != 0 || !s.b.settled() {
		t.Fatalf("written %d, not written %d, incomplete %v, settled %v", rep.Written, rep.Unwritten, rep.Incomplete, s.b.settled())
	}
	if _, seq := s.b.stream(s.b.dev.ID, core); seq != 3 || s.b.unsent() != 0 || len(s.b.missing()) != 0 {
		t.Errorf("own stream at %d, %d unsent, missing %v", seq, s.b.unsent(), s.b.missing())
	}
	if n := s.b.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ? AND scope = ? AND seq = 2`, s.b.dev.ID, core); n != 0 {
		t.Errorf("%d changes of the void segment are left in the history", n)
	}
	syncAll(s.a, s.b, s.d)
	for _, n := range []*node{s.a, s.b, s.d} {
		if !n.has(member) || !n.has(waiting) || n.rows(clocks, "%"+member+"%") != want {
			t.Errorf("%s: member %v, waiting one %v, clocks %s", n.name, n.has(member), n.has(waiting), n.rows(clocks, "%"+member+"%"))
		}
		if n.count(`SELECT COUNT(*) FROM members WHERE id = ? AND first_name = 'Newer'`, both) != 1 {
			t.Errorf("%s: the later value of a did not win", n.name)
		}
	}
	converged(t, nil, s.a, s.b, s.d)
	if raw, err := s.mem.Get(ctx, void); err != nil || !bytes.Equal(raw, file) {
		t.Errorf("the void file changed: %v", err)
	}
	if got := s.a.voids(s.b, core); got != "2-2 wrong_epoch" {
		t.Errorf("a passed over %q", got)
	}
	if rep := s.b.sync(); rep.Written != 0 {
		t.Errorf("%d segments written again", rep.Written)
	}
	// b's snapshot covers the void segment; a proves it by a replay (§15.1).
	snaps := s.b.periodicOf(core, s.b.dev.ID)
	if len(snaps) == 0 {
		t.Fatal("b writes no snapshot of the settled scope")
	}
	if fr := s.a.validSnapshot(snaps[len(snaps)-1]).hdr.Streams[s.b.dev.ID]; fr.Seq != 3 {
		t.Errorf("frontier %+v", fr)
	}
	if fr := s.b.mustStart(core).Frontiers[s.b.dev.ID]; fr.Seq != 3 {
		t.Errorf("floor %+v", fr)
	}
}

// Without the right to write in the selected chain nothing is sent and nothing
// is dropped: the changes stay in the local data and in the outbox, the status
// names the scope, and they are sent once the device has the right.
func TestSettleWithoutWriteRight(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	member := s.d.member(2, "Written", "There").ID
	s.follow(s.d, s.b)
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	for range 2 {
		s.d.sync()
	}
	s.a.sync()
	if _, seq := s.d.stream(s.d.dev.ID, core); seq != 1 || !s.d.has(member) || s.d.unsent() == 0 || !s.d.settled() {
		t.Errorf("own stream at %d, member %v, %d unsent, settled %v", seq, s.d.has(member), s.d.unsent(), s.d.settled())
	}
	if s.a.has(member) || s.a.voids(s.d, core) != "1-1 no_write" {
		t.Errorf("a: member %v, void segments %q", s.a.has(member), s.a.voids(s.d, core))
	}
	areas := func() []UnsentArea {
		t.Helper()
		out, err := UnsentAreas(ctx, s.d.conn, s.d.club.Head(), s.d.dev.ID)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := areas(); !slices.Equal(got, []UnsentArea{{Scope: core, Changes: s.d.unsent()}}) {
		t.Errorf("unsent areas %+v", got)
	}
	if _, err := s.a.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	syncAll(s.a, s.d, s.b)
	if got := areas(); len(got) != 0 {
		t.Errorf("unsent areas %+v after the right came back", got)
	}
	if !s.a.has(member) || !s.b.has(member) || s.d.unsent() != 0 {
		t.Errorf("member on a %v, on b %v, %d unsent", s.a.has(member), s.b.has(member), s.d.unsent())
	}
	converged(t, nil, s.a, s.b, s.d)
}

// While the data applied on the branch left cannot be rebuilt, nothing is
// written in the scope. Its changes stay and are sent after the rebuild.
func TestSettleHoldsWritingUntilTheRebuild(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	v, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.c, s.d)
	bad := s.c.member(2, "Not", "Allowed").ID
	own := s.d.member(3, "Own", "There").ID
	s.follow(s.c, s.d, s.b)
	s.choose([]*acl.Version{v}, s.unchanged)
	later := s.d.member(4, "Own", "Later").ID
	putBack := s.remove(s.a.initialSnapshot(core))
	for range 2 {
		rep := s.d.sync()
		if rep.Written != 0 || rep.Unwritten != s.d.unsent() || s.d.unsent() == 0 || !slices.Contains(rep.Incomplete, core) {
			t.Fatalf("written %d, not written %d of %d, incomplete %v", rep.Written, rep.Unwritten, s.d.unsent(), rep.Incomplete)
		}
		if _, seq := s.d.stream(s.d.dev.ID, core); seq != 1 || !s.d.has(own) || !s.d.has(later) {
			t.Errorf("own stream at %d, members %v %v", seq, s.d.has(own), s.d.has(later))
		}
		s.d.eng = New(s.d.conn, s.d.club, s.d.tr)
	}
	putBack()
	syncAll(s.d, s.a, s.b)
	for _, n := range []*node{s.a, s.b, s.d} {
		if n.has(bad) || !n.has(own) || !n.has(later) {
			t.Errorf("%s: c's member %v, d's %v %v", n.name, n.has(bad), n.has(own), n.has(later))
		}
	}
	converged(t, nil, s.a, s.b, s.d)
}

// Settling is one transaction: aborted at its last step, it changed nothing,
// and after a restart it runs once more with the same result.
func TestSettleAborted(t *testing.T) {
	s, member := ownVoid(t)
	s.b.refresh()
	s.b.exec(`CREATE TRIGGER aborted BEFORE UPDATE OF own_checked ON sync_streams WHEN NEW.own_checked = 1 BEGIN SELECT RAISE(ABORT, 'aborted'); END`)
	state := func() string {
		return s.b.dump() + s.b.rows(`SELECT * FROM sync_history ORDER BY id`) + s.b.rows(`SELECT * FROM sync_outbox ORDER BY seq`) + s.b.rows(`SELECT * FROM sync_void_runs`)
	}
	before := state()
	if _, err := s.b.eng.Sync(ctx); err == nil {
		t.Fatal("sync succeeded")
	}
	if state() != before {
		t.Error("an aborted settlement changed data")
	}
	s.b.exec(`DROP TRIGGER aborted`)
	s.b.eng = New(s.b.conn, s.b.club, s.b.tr)
	// Then the app stops between settling and writing.
	s.b.exec(`CREATE TRIGGER aborted BEFORE INSERT ON sync_uploads BEGIN SELECT RAISE(ABORT, 'aborted'); END`)
	if _, err := s.b.eng.Sync(ctx); err == nil {
		t.Fatal("sync succeeded")
	}
	if !s.b.settled() || s.b.unsent() == 0 || !s.b.has(member) {
		t.Errorf("settled %v, %d unsent, member %v", s.b.settled(), s.b.unsent(), s.b.has(member))
	}
	s.b.exec(`DROP TRIGGER aborted`)
	s.b.eng = New(s.b.conn, s.b.club, s.b.tr)
	syncAll(s.b, s.a, s.d)
	if _, seq := s.b.stream(s.b.dev.ID, core); seq != 3 || !s.a.has(member) {
		t.Errorf("own stream at %d, member on a %v", seq, s.a.has(member))
	}
	converged(t, nil, s.a, s.b, s.d)
}

// A change of branch the device did not record (made by a very old app) is
// found as well: every own stream is checked once after the update.
func TestSettleUnrecordedBranch(t *testing.T) {
	s, member := ownVoid(t)
	s.b.refresh()
	s.b.exec(`DELETE FROM sync_acl_branches`)
	if rep := s.b.sync(); rep.Written != 1 || !s.b.settled() {
		t.Fatalf("written %d, settled %v", rep.Written, s.b.settled())
	}
	syncAll(s.a, s.b, s.d)
	if !s.a.has(member) {
		t.Error("the member did not reach a")
	}
	converged(t, nil, s.a, s.b, s.d)
}

// Segments the others accepted under the selected chain are not sent again.
func TestSettleNothingVoid(t *testing.T) {
	s := newBranchClub(t, acl.RoleCoach)
	v := s.b.oldRaise(s.c, acl.RoleBoard) // no new epoch, so b's change counts
	s.b.member(2, "Fine", "Everywhere")
	s.follow(s.b, s.d)
	s.choose([]*acl.Version{v}, s.unchanged)
	if rep := s.b.sync(); rep.Written != 0 || !s.b.settled() || s.b.unsent() != 0 {
		t.Errorf("written %d, settled %v, %d unsent", rep.Written, s.b.settled(), s.b.unsent())
	}
	syncAll(s.a, s.b, s.d)
	converged(t, nil, s.a, s.b, s.d)
}

// What cannot be settled yet stays exactly as it was, nothing is dropped, and
// new changes are still sent: the file of an own segment is gone, or a change
// is one the others would refuse and its segment cannot be read either.
func TestSettleNotPossible(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(s *branchClub){
		"file missing": func(s *branchClub) { s.remove(layout.SegmentPath(s.b.dev.ID, core, 2)) },
		"invalid change": func(s *branchClub) {
			s.dropKey(s.b, 2)
			s.b.exec(`UPDATE sync_history SET op = json_set(op, '$.set.unknown', 1) WHERE seq = 2 AND device_id = ?`, s.b.dev.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, member := ownVoid(t)
			damage(s)
			history := s.b.rows(`SELECT * FROM sync_history WHERE seq = 2 ORDER BY id`)
			later := s.b.member(3, "After", "Decision").ID
			s.b.eng.SnapshotSegments = 1
			for range 2 {
				if rep := s.b.sync(); len(rep.Snapshots) != 0 && slices.Contains(rep.Snapshots, core) {
					t.Error("b wrote a snapshot of a state with void changes")
				}
			}
			if s.b.settled() || !s.b.has(member) || s.b.rows(`SELECT * FROM sync_history WHERE seq = 2 ORDER BY id`) != history {
				t.Errorf("settled %v, member %v, or the history changed", s.b.settled(), s.b.has(member))
			}
			if _, seq := s.b.stream(s.b.dev.ID, core); seq != 3 || s.b.unsent() != 0 || !s.b.has(later) {
				t.Errorf("own stream at %d, %d unsent, later member %v", seq, s.b.unsent(), s.b.has(later))
			}
		})
	}
}

// A purge accepted only on the lost branch erased the values of a void change
// from the history. They come back from the void segment itself, and the
// change is sent with them.
func TestSettleSendsValuesOfUndonePurge(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	v := s.b.oldRaise(s.c, acl.RoleBoard)
	s.follow(s.b, s.c, s.d)
	m := s.d.member(2, "Erika", "Musterfrau")
	s.follow(s.d, s.c)
	s.mem.Put(layout.SegmentPath(s.c.dev.ID, core, 1), s.c.craft(craft{scope: core, seq: 1,
		ops: []op.Op{purgeOp("members", map[string]any{"id": m.ID}, hlcAt(time.Now(), 9))}}))
	s.d.sync()
	const named = `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`
	if s.d.count(named) != 0 {
		t.Fatal("the purge was not applied")
	}
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	if _, err := s.a.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	syncAll(s.d, s.a, s.b)
	if got := s.a.voids(s.d, core); got != "1-1 no_write" || s.a.count(named) != 1 || s.d.count(named) != 1 {
		t.Errorf("void %q, values on a %d, on d %d", got, s.a.count(named), s.d.count(named))
	}
	converged(t, nil, s.a, s.b, s.d)
}

// A final erasure needs the right to administer. Without it the device does
// not write one, which would make the whole segment void for the others, and takes
// it out of the outbox (unsentpurge.go); its other changes are sent.
func TestFlushHoldsPurgeWithoutAdmin(t *testing.T) {
	c := newVoidClub(t, acl.RoleBoard)
	m := c.w.member(1, "Still", "There").ID
	syncAll(c.w, c.a)
	if v := c.a.lowerRole(c.w, acl.RoleSecretary); v.IsAdmin(c.w.dev.ID) || !v.Perm(c.w.dev.ID, core).CanWrite() {
		t.Fatal("w should write members.core without rw on admin")
	}
	raw, err := json.Marshal(purgeOp("members", map[string]any{"id": m}, hlcAt(time.Now(), 1)))
	if err != nil {
		t.Fatal(err)
	}
	c.w.exec(`INSERT INTO sync_outbox (scope, hlc, op) VALUES (?, ?, ?)`, core, hlcAt(time.Now(), 1), string(raw))
	other := c.w.member(2, "Other", "Change").ID
	if rep := c.w.sync(); rep.Unwritten != 0 || rep.Written != 1 || c.w.unsent() != 0 || c.w.purgeOps() != 0 {
		t.Errorf("not written %d, written %d, %d unsent, %d erasures", rep.Unwritten, rep.Written, c.w.unsent(), c.w.purgeOps())
	}
	c.w.wantUndone(undoneMember(m, true))
	c.a.sync()
	if !c.a.has(other) || c.a.voids(c.w, core) != "" {
		t.Errorf("a: other change %v, void %q", c.a.has(other), c.a.voids(c.w, core))
	}
}

// Leaving another branch later checks a settled stream again: what was dealt
// with is not missing, also when the void segment cannot be opened, and a
// restore of an older backup changes nothing about that.
func TestSettleAgain(t *testing.T) {
	t.Parallel()
	s, member := ownVoid(t)
	syncAll(s.b, s.a, s.d)
	backup := filepath.Join(t.TempDir(), "backup.db")
	s.b.exec(`VACUUM INTO ?`, backup)
	s.b.exec(`UPDATE sync_acl_branches SET recheck = 'due' WHERE recheck = 'done'`)
	s.b.exec(`UPDATE sync_streams SET own_checked = 0`)
	for _, when := range []string{"another change of branch", "restore"} {
		if when == "restore" {
			s.b.mustRestore(backup)
		}
		if rep := s.b.sync(); rep.Written != 0 || len(rep.Incomplete) != 0 || !s.b.settled() || len(s.b.missing()) != 0 {
			t.Errorf("%s: written %d, incomplete %v, settled %v, missing %v", when, rep.Written, rep.Incomplete, s.b.settled(), s.b.missing())
		}
		if _, seq := s.b.stream(s.b.dev.ID, core); seq != 3 || !s.b.has(member) {
			t.Errorf("%s: own stream at %d, member %v", when, seq, s.b.has(member))
		}
	}
	converged(t, nil, s.a, s.b, s.d)
}
