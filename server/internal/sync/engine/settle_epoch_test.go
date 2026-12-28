package engine

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// The tests of this file cover changes this device ordered by a clock epoch
// that only the lost branch of the ACL has (ADR 0010, section 2 "Clock epoch of
// ops to send" and "Rebuild").

// raiseClock publishes an ACL version of n that raises the clock epoch of
// scopes. No function of the app does that.
func (n *node) raiseClock(mem interface{ Put(string, []byte) }, scopes ...db.Scope) *acl.Version {
	n.t.Helper()
	base := n.club.Head()
	next := base.Next(n.dev.ID, hlc.Timestamp{MS: 7})
	for _, s := range scopes {
		next.ClockEpochs[s]++
	}
	raw, sig, err := acl.Sign(next, n.dev.Sign)
	if err != nil {
		n.t.Fatal(err)
	}
	v, err := acl.Verify(n.club.Genesis(), base, raw, sig)
	if err != nil {
		n.t.Fatal(err)
	}
	mem.Put(layout.SigPath(v.Path()), sig)
	mem.Put(v.Path(), raw)
	n.refresh()
	return v
}

// raised returns how many clocks, history entries and waiting changes n holds
// with a clock epoch above 1.
func (n *node) raised() int {
	n.t.Helper()
	return n.count(`SELECT (SELECT COUNT(*) FROM sync_field_clock WHERE clock_epoch > 1)
		+ (SELECT COUNT(*) FROM sync_history WHERE clock_epoch > 1) + (SELECT COUNT(*) FROM sync_outbox WHERE clock_epoch > 1)`)
}

// first returns the first name of a member on n.
func (n *node) first(member string) string {
	n.t.Helper()
	var name string
	if err := n.conn.QueryRow(`SELECT first_name FROM members WHERE id = ?`, member).Scan(&name); err != nil {
		n.t.Fatalf("%s: %v", n.name, err)
	}
	return name
}

// everything is the whole local state a settlement may change.
func (n *node) everything() string {
	n.t.Helper()
	return n.dump() + n.rows(`SELECT * FROM sync_history ORDER BY id`) + n.rows(`SELECT * FROM sync_outbox ORDER BY seq`) +
		n.rows(`SELECT * FROM sync_scopes ORDER BY scope`) + n.rows(`SELECT * FROM sync_streams ORDER BY device_id, scope`) +
		n.rows(`SELECT * FROM sync_pending ORDER BY id`)
}

// epochClub is a club in which b wrote changes on a lost branch that raised the
// clock epoch of members.core: a sent one the others accept under the selected
// chain, and one that still waits. a changed both members later.
func epochClub(t *testing.T) (s *branchClub, sent, waiting string) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	sent, waiting = s.b.member(5, "Before", "Fork").ID, s.b.member(6, "Before", "Fork").ID
	syncAll(s.b, s.a, s.d)
	v := s.b.raiseClock(s.mem, core)
	s.follow(s.b, s.d)
	s.b.rename(sent, 5, "Older")
	s.follow(s.b, s.d)
	s.b.rename(waiting, 6, "Older")
	time.Sleep(2 * time.Millisecond)
	s.a.rename(sent, 5, "Newer")
	s.a.rename(waiting, 6, "Newer")
	if s.b.raised() == 0 || s.d.raised() == 0 {
		t.Fatal("no change with the raised clock epoch")
	}
	s.choose([]*acl.Version{v}, s.unchanged)
	return s, sent, waiting
}

// The changes of a void segment get the clock epoch of the selected chain on
// their way back into the outbox, and so do those that were never sent.
func TestSettleVoidWithOtherClockEpoch(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	both := s.b.member(5, "Before", "Fork").ID
	syncAll(s.b, s.a, s.d)
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.raiseClock(s.mem, core)
	s.b.sync()
	s.b.rename(both, 5, "Older")
	void := s.b.member(2, "Void", "Segment").ID
	s.b.sync()
	waiting := s.b.member(3, "Not", "Sent").ID
	time.Sleep(2 * time.Millisecond)
	s.a.rename(both, 5, "Newer")
	s.choose(s.b.club.Chain()[before:], func() (*acl.Version, error) {
		if _, err := s.unchanged(); err != nil {
			return nil, err
		}
		return s.unchanged()
	})
	if rep := s.b.sync(); rep.Written != 1 || rep.Unwritten != 0 || len(rep.Incomplete) != 0 || !s.b.settled() {
		t.Fatalf("written %d, not written %d, incomplete %v, settled %v", rep.Written, rep.Unwritten, rep.Incomplete, s.b.settled())
	}
	if got := s.b.voids(s.b, core); got != "2-2 wrong_epoch" {
		t.Errorf("void segments %q", got)
	}
	syncAll(s.a, s.b, s.d)
	for _, n := range []*node{s.a, s.b, s.d} {
		if !n.has(void) || !n.has(waiting) || n.first(both) != "Newer" || n.raised() != 0 {
			t.Errorf("%s: void change %v, waiting one %v, name %s, %d of the lost clock epoch", n.name, n.has(void), n.has(waiting), n.first(both), n.raised())
		}
	}
	converged(t, nil, s.a, s.b, s.d)
	if rep := s.b.sync(); rep.Written != 0 || len(rep.Rebuilt) != 0 {
		t.Errorf("written %d, rebuilt %v again", rep.Written, rep.Rebuilt)
	}
}

// Without a base to rebuild from nothing is changed at all: the change that
// waits stays in the outbox, the scope is incomplete, and new changes are still
// sent. Once the base is back, everything is sent.
func TestSettleClockEpochWaitsForBase(t *testing.T) {
	t.Parallel()
	s, sent, waiting := epochClub(t)
	s.b.refresh()
	// The check after the change of branch is done; b's data is fine.
	s.b.exec(`UPDATE sync_acl_branches SET recheck = 'done' WHERE recheck = 'due'`)
	putBack := s.remove(s.a.initialSnapshot(core))
	s.b.eng.SnapshotSegments = 1
	s.b.sync() // from here on new changes get the clock epoch of the head
	for i := range 2 {
		later := s.b.member(10+i, "After", "Decision").ID
		rep := s.b.sync()
		if rep.Written != 1 || rep.Unwritten != s.b.unsent() || s.b.unsent() == 0 || !slices.Contains(rep.Incomplete, core) || slices.Contains(rep.Snapshots, core) {
			t.Fatalf("written %d, not written %d of %d, incomplete %v, snapshots %v", rep.Written, rep.Unwritten, s.b.unsent(), rep.Incomplete, rep.Snapshots)
		}
		if s.b.settled() || !s.b.has(later) || s.b.first(waiting) != "Older" {
			t.Errorf("settled %v, later member %v, waiting change %s", s.b.settled(), s.b.has(later), s.b.first(waiting))
		}
		s.b.eng = New(s.b.conn, s.b.club, s.b.tr)
		s.b.eng.SnapshotSegments = 1
	}
	putBack()
	syncAll(s.b, s.a, s.d)
	if s.b.first(sent) != "Newer" || s.b.first(waiting) != "Newer" || s.b.raised() != 0 || s.b.unsent() != 0 {
		t.Errorf("names %s and %s, %d of the lost clock epoch, %d unsent", s.b.first(sent), s.b.first(waiting), s.b.raised(), s.b.unsent())
	}
	converged(t, nil, s.a, s.b, s.d)
}

// The clock epochs and the rebuild are one transaction. Aborted at any step it
// changed nothing, and other scopes are still sent.
func TestSettleClockEpochAborted(t *testing.T) {
	t.Parallel()
	for name, trigger := range map[string]string{
		"history":  `BEFORE UPDATE OF clock_epoch ON sync_history`,
		"outbox":   `BEFORE UPDATE OF clock_epoch ON sync_outbox`,
		"settled":  `BEFORE UPDATE OF own_checked ON sync_streams WHEN NEW.own_checked = 1`,
		"rebuild":  `BEFORE INSERT ON sync_scopes`,
		"clearing": `AFTER DELETE ON sync_rebuild_marks`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _, _ := epochClub(t)
			s.b.refresh()
			// The check after the change of branch is done; b's data is fine.
			s.b.exec(`UPDATE sync_acl_branches SET recheck = 'done' WHERE recheck = 'due'`)
			clock := hlcAt(time.Now(), 5)
			raw, err := json.Marshal(transactionOp("own", clock, "income"))
			if err != nil {
				t.Fatal(err)
			}
			s.b.exec(`CREATE TRIGGER aborted ` + trigger + ` BEGIN SELECT RAISE(ABORT, 'aborted'); END`)
			before := s.b.everything()
			s.b.exec(`INSERT INTO sync_outbox (scope, hlc, op) VALUES (?, ?, ?)`, db.ScopeFinance, clock, string(raw))
			if _, err := s.b.eng.Sync(ctx); err == nil {
				t.Fatal("sync succeeded")
			}
			if n := s.b.count(`SELECT COUNT(*) FROM sync_streams WHERE scope = ?`, db.ScopeFinance); n != 1 {
				t.Errorf("the change in finance was not sent")
			}
			s.b.exec(`DELETE FROM sync_streams WHERE scope = ?`, db.ScopeFinance)
			s.b.exec(`DELETE FROM sync_history WHERE scope = ?`, db.ScopeFinance)
			if s.b.everything() != before {
				t.Error("an aborted settlement changed data")
			}
		})
	}
}

// A device without any own segment, whose changes were all made on the lost
// branch and never sent. The scope is not members.core, and that one is fine.
func TestSettleClockEpochOnlyOutbox(t *testing.T) {
	s := newBranchClub(t, acl.RoleCoach)
	v := s.b.raiseClock(s.mem, db.ScopeFinance)
	s.follow(s.b, s.d)
	clock := hlcAt(time.Now(), 5)
	raw, err := json.Marshal(transactionOp("own", clock, "income"))
	if err != nil {
		t.Fatal(err)
	}
	s.d.exec(`INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES (?, ?, ?, 2)`, db.ScopeFinance, clock, string(raw))
	s.choose([]*acl.Version{v}, s.unchanged)
	rep := s.d.sync()
	if !slices.Equal(rep.Rebuilt, []db.Scope{db.ScopeFinance}) || rep.Written != 1 || rep.Unwritten != 0 {
		t.Fatalf("rebuilt %v, written %d, not written %d", rep.Rebuilt, rep.Written, rep.Unwritten)
	}
	syncAll(s.d, s.a, s.b)
	if n := s.a.count(`SELECT COUNT(*) FROM finance_transactions`); n != 1 {
		t.Errorf("%d transactions on a", n)
	}
	if s.d.raised() != 0 {
		t.Errorf("%d of the lost clock epoch", s.d.raised())
	}
	converged(t, nil, s.a, s.b, s.d)
}

// Without the right to write the changes stay, with the clock epoch of the
// selected chain, and reach the others once the device has it.
func TestSettleClockEpochWithoutWriteRight(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	v := s.b.raiseClock(s.mem, core)
	s.follow(s.b, s.d)
	member := s.d.member(2, "Not", "Sent").ID
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
	for range 2 {
		if rep := s.d.sync(); rep.Written != 0 || rep.Unwritten == 0 {
			t.Errorf("written %d, not written %d", rep.Written, rep.Unwritten)
		}
	}
	if s.d.unsent() == 0 || !s.d.has(member) || s.d.raised() != 0 {
		t.Errorf("%d unsent, member %v, %d of the lost clock epoch", s.d.unsent(), s.d.has(member), s.d.raised())
	}
	if _, err := s.a.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	syncAll(s.a, s.d, s.b)
	if s.d.unsent() != 0 || !s.a.has(member) {
		t.Errorf("%d unsent, member on a %v", s.d.unsent(), s.a.has(member))
	}
	converged(t, nil, s.a, s.b, s.d)
}

// While the own stream cannot be settled, here because a file is gone, the
// change that waits is not touched either: it would lose to the older one of the
// void segment on this device. Both are sent once the file is back.
func TestSettleClockEpochWaitsForOwnFile(t *testing.T) {
	t.Parallel()
	s, sent, waiting := epochClub(t)
	s.a.sync()
	putBack := s.remove(layout.SegmentPath(s.b.dev.ID, core, 2))
	for range 2 {
		if rep := s.b.sync(); len(rep.Rebuilt) != 0 || rep.Written != 0 || rep.Unwritten == 0 || s.b.settled() || s.b.first(waiting) != "Older" {
			t.Fatalf("rebuilt %v, written %d, not written %d, settled %v", rep.Rebuilt, rep.Written, rep.Unwritten, s.b.settled())
		}
	}
	putBack()
	syncAll(s.b, s.a, s.d)
	if s.b.first(sent) != "Newer" || s.b.raised() != 0 || s.b.unsent() != 0 {
		t.Errorf("name %s, %d of the lost clock epoch, %d unsent", s.b.first(sent), s.b.raised(), s.b.unsent())
	}
	converged(t, nil, s.a, s.b, s.d)
}

// Only a change made up to the time this device last left a branch counts as
// one from before it.
func TestOutboxBeforeLeft(t *testing.T) {
	n := newNode(t, "n", nil)
	insert := func(created string) {
		n.exec(`INSERT INTO sync_outbox (scope, hlc, op, created_at) VALUES (?, ?, '{"t":"members","pk":{"id":"m"},"hlc":"0000019a1b2c-0001","set":{"first_name":"X"}}', ?)`, core, "0000019a1b2c-0001", created)
	}
	insert("2026-01-01T10:00:00.000Z")
	insert("2026-01-01T12:00:00.001Z")
	check := func(want ...bool) {
		t.Helper()
		entries, err := readOutbox(ctx, n.conn)
		if err != nil || len(entries) != 2 {
			t.Fatal(entries, err)
		}
		if got := []bool{entries[0].beforeLeft, entries[1].beforeLeft}; !slices.Equal(got, want) {
			t.Errorf("before %v, want %v", got, want)
		}
	}
	check(false, false)
	for i, left := range []any{nil, "2026-01-01T09:00:00Z", "2026-01-01T12:00:00Z"} {
		n.exec(`INSERT INTO sync_acl_branches (hash, version, body, sig, left_at) VALUES (?, 2, x'00', x'00', ?)`, i, left)
	}
	check(true, false)
}

// Which clock epoch a waiting change gets.
func TestOutboxEpoch(t *testing.T) {
	version := func(clock, key uint64, perm acl.Perm) *acl.Version {
		return &acl.Version{ACL: &acl.ACL{ClockEpochs: map[db.Scope]uint64{core: clock}, Epochs: map[db.Scope]uint64{core: key},
			Roles: map[string]acl.Role{"x": {core: perm}}, Devices: []acl.Device{{DeviceID: "x", Role: "x", Status: acl.StatusActive}}}}
	}
	const rw, r = acl.ReadWrite, acl.Read
	purge := op.Op{T: "members", Purge: []string{"*"}}
	for _, tc := range []struct {
		name  string
		chain []*acl.Version
		entry outboxEntry
		want  uint64
	}{
		{"of the chain", []*acl.Version{version(1, 1, rw)}, outboxEntry{clockEpoch: 1, beforeLeft: true}, 1},
		{"of the lost branch", []*acl.Version{version(1, 1, rw)}, outboxEntry{clockEpoch: 2}, 1},
		{"between two of the chain", []*acl.Version{version(1, 1, rw), version(3, 1, rw)}, outboxEntry{clockEpoch: 2}, 1},
		{"older one of the chain, key unchanged", []*acl.Version{version(1, 1, rw), version(2, 1, rw)}, outboxEntry{clockEpoch: 1, beforeLeft: true}, 1},
		{"older one, only with an old key", []*acl.Version{version(1, 1, rw), version(2, 2, rw)}, outboxEntry{clockEpoch: 1, beforeLeft: true}, 2},
		{"the same without a branch left since", []*acl.Version{version(1, 1, rw), version(2, 2, rw)}, outboxEntry{clockEpoch: 1}, 1},
		{"no right yet at the time", []*acl.Version{version(1, 1, r), version(2, 1, rw)}, outboxEntry{clockEpoch: 1}, 2},
		{"no right, of the lost branch", []*acl.Version{version(1, 1, r)}, outboxEntry{clockEpoch: 2}, 1},
		{"no right, of the chain", []*acl.Version{version(1, 1, r), version(2, 1, r)}, outboxEntry{clockEpoch: 1, beforeLeft: true}, 1},
		{"purge that may not be sent", []*acl.Version{version(1, 1, rw)}, outboxEntry{clockEpoch: 2, op: purge}, 2},
	} {
		tc.entry.scope = core
		got := outboxEpoch(tc.chain, "x", tc.entry)
		if got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
		tc.entry.clockEpoch = got
		if again := outboxEpoch(tc.chain, "x", tc.entry); again != got {
			t.Errorf("%s: changes again to %d", tc.name, again)
		}
	}
}
