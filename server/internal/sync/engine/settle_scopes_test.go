package engine

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file cover what changing clock epochs (settleEpochs) means
// for other scopes, for purges and for changes made at the same time.

// A purge needs the right to administer in the version it is sent under. With
// that right only in versions of other clock epochs it gets one of those, and
// it never goes out without the right in the head.
func TestOutboxEpochPurge(t *testing.T) {
	version := func(n, clock uint64, admin acl.Perm) *acl.Version {
		return &acl.Version{ACL: &acl.ACL{Version: n, ClockEpochs: map[db.Scope]uint64{core: clock}, Epochs: map[db.Scope]uint64{core: 1},
			Roles: map[string]acl.Role{"x": {core: acl.ReadWrite, db.ScopeAdmin: admin}}, Devices: []acl.Device{{DeviceID: "x", Role: "x", Status: acl.StatusActive}}}}
	}
	const rw, r = acl.ReadWrite, acl.Read
	for _, tc := range []struct {
		name       string
		chain      []*acl.Version
		clock      uint64
		beforeLeft bool
		want       uint64
		under      uint64 // version it is sent under, 0 if not at all
	}{
		{"admin throughout", []*acl.Version{version(1, 1, rw), version(2, 1, rw)}, 1, false, 1, 2},
		{"no admin at the time", []*acl.Version{version(1, 1, r), version(2, 2, rw)}, 1, false, 2, 2},
		{"no admin at the time, branch left", []*acl.Version{version(1, 1, r), version(2, 2, rw)}, 1, true, 2, 2},
		{"of the lost branch, no admin in between", []*acl.Version{version(1, 1, rw), version(2, 2, r), version(3, 4, rw)}, 3, true, 1, 1},
		{"admin only in the first version of its clock epoch", []*acl.Version{version(1, 1, rw), version(2, 1, r), version(3, 2, rw)}, 1, false, 1, 1},
		{"no admin any more", []*acl.Version{version(1, 1, rw), version(2, 2, r)}, 1, false, 1, 0},
	} {
		en := outboxEntry{scope: core, clockEpoch: tc.clock, beforeLeft: tc.beforeLeft, op: op.Op{T: "members", Purge: []string{"*"}}}
		en.clockEpoch = outboxEpoch(tc.chain, "x", en)
		if en.clockEpoch != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, en.clockEpoch, tc.want)
		}
		if again := outboxEpoch(tc.chain, "x", en); again != en.clockEpoch {
			t.Errorf("%s: changes again to %d", tc.name, again)
		}
		var under uint64
		if v := versionToSend(tc.chain, "x", en); v != nil {
			under = v.ACL.Version
		}
		if under != tc.under {
			t.Errorf("%s: sent under version %d, want %d", tc.name, under, tc.under)
		}
	}
}

// A final erasure in the outbox of a device that is no admin is only noted, and
// not sent once it is one, under another clock epoch. One confirmed from then on is
// sent with that clock epoch and applied, also if it still has the old one: the
// clock epochs are only taken over by the next sync.
func TestPurgeSentUnderAdminVersion(t *testing.T) {
	openPurgeGate(t)
	c := newVoidClub(t, acl.RoleSecretary)
	m := c.w.member(1, "Erika", "Musterfrau").ID
	syncAll(c.w, c.a)
	// Each confirmation is an erasure of its own, with its own HLC.
	counter := 8
	confirm := func() {
		t.Helper()
		counter++
		clock := hlcAt(time.Now(), counter)
		raw, err := json.Marshal(purgeOp("members", map[string]any{"id": m}, clock))
		if err != nil {
			t.Fatal(err)
		}
		c.w.exec(`INSERT INTO sync_outbox (scope, hlc, op, purge_acl) VALUES (?, ?, ?, (SELECT acl_hash FROM sync_club))`, core, clock, string(raw))
	}
	confirm()
	if rep := c.w.sync(); rep.Written != 0 || rep.Unwritten != 0 || c.w.unsent() != 0 {
		t.Fatalf("no admin: written %d, not written %d, %d unsent", rep.Written, rep.Unwritten, c.w.unsent())
	}
	c.w.wantUndone(undoneMember(m, true))
	c.a.raiseClock(c.mem, core)
	if _, err := c.a.club.ChangeRole(ctx, c.w.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	if rep := c.w.sync(); rep.Written != 0 || c.w.purgeOps() != 0 {
		t.Fatalf("admin again: written %d, %d erasures", rep.Written, c.w.purgeOps())
	}
	confirm()
	if rep := c.w.sync(); rep.Written != 1 || rep.Unwritten != 0 || c.w.unsent() != 0 {
		t.Fatalf("admin: written %d, not written %d, %d unsent", rep.Written, rep.Unwritten, c.w.unsent())
	}
	c.a.sync()
	if got := c.a.voids(c.w, core); got != "" || c.a.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`) != 0 {
		t.Errorf("void %q, or the values are still on a", got)
	}
	converged(t, nil, c.a, c.w)
}

// A void segment with a final erasure needs a rebuild also if only the erasure
// gets another clock epoch.
func TestOwnStreamNeedsEpochsForPurge(t *testing.T) {
	n := newNode(t, "n", transport.NewMemory())
	n.create()
	for _, h := range []struct{ seq, purge string }{{"1", ""}, {"2", `,"purge":["*"]`}} {
		n.exec(`INSERT INTO sync_history (scope, device_id, seq, tbl, pk, clock_epoch, hlc, op) VALUES (?, ?, ?, 'members', '{"id":"m"}', 1, ?, ?)`,
			core, n.dev.ID, h.seq, "0000019a1b2c-000"+h.seq, `{"t":"members","pk":{"id":"m"},"hlc":"0000019a1b2c-000`+h.seq+`","set":{"deleted_at":"x"}`+h.purge+`}`)
	}
	version := func(clock uint64, admin acl.Perm) *acl.Version {
		return &acl.Version{ACL: &acl.ACL{ClockEpochs: map[db.Scope]uint64{core: clock}, Epochs: map[db.Scope]uint64{core: 1},
			Roles: map[string]acl.Role{"x": {core: acl.ReadWrite, db.ScopeAdmin: admin}}, Devices: []acl.Device{{DeviceID: n.dev.ID, Role: "x", Status: acl.StatusActive}}}}
	}
	epochs, purges, err := n.eng.ownEpochs(ctx, core)
	if err != nil {
		t.Fatal(err)
	}
	o := &ownStream{epochs: epochs, purges: purges}
	for seq, want := range map[uint64]bool{1: false, 2: true} {
		o.check.voids = []voidSegment{{seq: seq}}
		if got := o.needsEpochs([]*acl.Version{version(1, acl.Read), version(2, acl.ReadWrite)}, n.dev.ID, core); got != want {
			t.Errorf("segment %d: %v, want %v", seq, got, want)
		}
	}
}

// A scope without a base holds back only itself, unless members.core has to be
// rebuilt as well.
func TestSettleClockEpochOtherScopeWithoutBase(t *testing.T) {
	s := newBranchClub(t, acl.RoleCoach)
	v := s.b.raiseClock(s.mem, db.ScopeFinance, db.ScopeInventory)
	s.follow(s.b, s.d)
	s.d.transaction("own")
	if _, err := s.d.store.CreateItem(ctx, store.ItemInput{Name: "Ball", Category: "C", Quantity: 1, Location: "L"}); err != nil {
		t.Fatal(err)
	}
	s.choose([]*acl.Version{v}, s.unchanged)
	s.d.refresh()
	// The check after the change of branch is done; d's data is fine.
	s.d.exec(`UPDATE sync_acl_branches SET recheck = 'done' WHERE recheck = 'due'`)
	putBack := s.remove(s.a.initialSnapshot(db.ScopeFinance))
	rep := s.d.sync()
	if !slices.Equal(rep.Rebuilt, []db.Scope{db.ScopeInventory}) || !slices.Equal(rep.Incomplete, []db.Scope{db.ScopeFinance}) || rep.Written != 1 || rep.Unwritten != 1 {
		t.Fatalf("rebuilt %v, incomplete %v, written %d, not written %d", rep.Rebuilt, rep.Incomplete, rep.Written, rep.Unwritten)
	}
	putBack()
	syncAll(s.d, s.a, s.b)
	if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox`); n != 0 || s.d.raised() != 0 {
		t.Errorf("%d waiting, %d of the lost clock epoch", n, s.d.raised())
	}
	converged(t, nil, s.a, s.b, s.d)
}

// An error while a scope gets its clock epochs is reported, but the changes of
// the others still arrive, in every scope.
func TestSettleClockEpochErrorStillReceives(t *testing.T) {
	t.Parallel()
	s, sent, _ := epochClub(t)
	s.a.sync()
	s.b.exec(`CREATE TRIGGER broken BEFORE UPDATE OF clock_epoch ON sync_outbox BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	for i := range 2 {
		s.a.transaction("Received")
		other := s.a.member(20+i, "Also", "Received").ID
		s.a.sync()
		s.b.refresh()
		if rep, err := s.b.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "broken") || rep != nil {
			t.Fatalf("sync: %v, %v", rep, err)
		}
		if n := s.b.count(`SELECT COUNT(*) FROM finance_transactions`); n != i+1 || !s.b.has(other) {
			t.Errorf("%d transactions received, member %v", n, s.b.has(other))
		}
		if s.b.settled() || s.b.unsent() == 0 {
			t.Errorf("settled %v, %d unsent", s.b.settled(), s.b.unsent())
		}
	}
	s.b.exec(`DROP TRIGGER broken`)
	syncAll(s.b, s.a, s.d)
	if s.b.first(sent) != "Newer" || s.b.raised() != 0 || s.b.unsent() != 0 {
		t.Errorf("name %s, %d of the lost clock epoch, %d unsent", s.b.first(sent), s.b.raised(), s.b.unsent())
	}
	converged(t, nil, s.a, s.b, s.d)
}

// Of two scopes handled together one cannot be settled: it is reported, on
// every sync, and the other one is settled.
func TestSettleClockEpochOneOfTwo(t *testing.T) {
	s := newBranchClub(t, acl.RoleBoard) // revoking c raises the epoch of every scope
	before := s.b.club.Head().ACL.Version
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.raiseClock(s.mem, core, db.ScopeFinance)
	s.b.sync()
	member := s.b.member(2, "Void", "Segment").ID
	s.b.transaction("void")
	s.b.sync()
	s.choose(s.b.club.Chain()[before:], func() (*acl.Version, error) {
		if _, err := s.unchanged(); err != nil {
			return nil, err
		}
		return s.unchanged()
	})
	// The change in finance is damaged: it cannot be sent again.
	s.b.exec(`UPDATE sync_history SET op = json_set(op, '$.pk.id', 'other', '$.set.type', 'unknown') WHERE scope = ? AND device_id = ?`, db.ScopeFinance, s.b.dev.ID)
	for i := range 2 {
		rep := s.b.sync()
		if !slices.Equal(rep.Incomplete, []db.Scope{db.ScopeFinance}) || !s.b.settled() || (i == 0 && !slices.Contains(rep.Rebuilt, core)) {
			t.Fatalf("sync %d: rebuilt %v, incomplete %v, settled %v", i, rep.Rebuilt, rep.Incomplete, s.b.settled())
		}
	}
	s.a.sync()
	if !s.a.has(member) {
		t.Error("the change of the settled scope did not arrive")
	}
}

// readHook calls fn before every file read.
type readHook struct {
	transport.Transport
	fn func()
}

func (h *readHook) Get(ctx context.Context, path string) ([]byte, error) {
	h.fn()
	return h.Transport.Get(ctx, path)
}

func (h *readHook) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	h.fn()
	return h.Transport.GetLimited(ctx, path, limit)
}

// Changes made on this device while settling reads files, up to the last one
// before its transaction, are in the rebuilt data and are sent.
func TestSettleClockEpochChangeMadeMeanwhile(t *testing.T) {
	t.Parallel()
	s, _, _ := epochClub(t)
	s.b.refresh()
	// The check after the change of branch is done; b's data is fine.
	s.b.exec(`UPDATE sync_acl_branches SET recheck = 'done' WHERE recheck = 'due'`)
	var made []string
	s.b.eng.Tr = &readHook{Transport: s.mem, fn: func() {
		made = append(made, s.b.member(100+len(made), "Made", "Meanwhile").ID)
	}}
	// The sync ends right after the rebuild, so that nothing repairs it.
	s.b.exec(`CREATE TRIGGER broken BEFORE UPDATE OF unread ON sync_scopes WHEN NEW.unread = 0 BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	if _, err := s.b.eng.Sync(ctx); err == nil || s.b.raised() != 0 || len(made) == 0 {
		t.Fatalf("sync: %v, %d of the lost clock epoch, %d changes made", err, s.b.raised(), len(made))
	}
	s.b.eng.Tr = s.mem
	for i, m := range made {
		if !s.b.has(m) {
			t.Errorf("change %d of %d is missing after the rebuild", i+1, len(made))
		}
	}
	s.b.exec(`DROP TRIGGER broken`)
	syncAll(s.b, s.a, s.d)
	for _, m := range made {
		if !s.a.has(m) {
			t.Error("a change made meanwhile was not sent")
		}
	}
	converged(t, nil, s.a, s.b, s.d)
}
