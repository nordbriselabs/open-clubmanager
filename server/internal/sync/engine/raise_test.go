package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club/clubtest"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover the new epoch that starts when a device gains
// write rights (§9, ADR 0011): what the device prepared before does not count,
// and nothing else is lost.

// oldRaise gives a device a larger role as earlier app versions did, without
// a new epoch (clubtest.RaiseRole).
func (n *node) oldRaise(device *node, role string) *acl.Version {
	n.t.Helper()
	v, err := clubtest.RaiseRole(ctx, n.club, n.tr, device.dev.ID, role)
	if err != nil {
		n.t.Fatalf("%s: role %s for %s: %v", n.name, role, device.name, err)
	}
	return v
}

// raise gives a device a larger role, as this app does or as an older one did.
func (n *node) raise(device *node, role string, olderApp bool) {
	n.t.Helper()
	if olderApp {
		n.oldRaise(device, role)
	} else if _, err := n.club.ChangeRole(ctx, device.dev.ID, role); err != nil {
		n.t.Fatal(err)
	}
}

// fileKey returns the key in n's key file of epoch e.
func (n *node) fileKey(s db.Scope, e uint64) []byte {
	n.t.Helper()
	raw, err := n.tr.Get(ctx, layout.KeyPath(s, e, n.dev.ID))
	if err != nil {
		n.t.Fatal(err)
	}
	k, err := keys.Unwrap(raw, n.dev.Age)
	if err != nil {
		n.t.Fatal(err)
	}
	return k
}

func randomKey(t *testing.T) []byte {
	t.Helper()
	k, err := keys.New()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// An ordinary raise from r to rw on members.core; the device stays active.
// Prepared segments name the version of the raise with the old epoch, or
// guess the new one without its key. None counts, a rightful one behind them
// does. If an older app gives the role, the first one counts: that cannot be
// refused, as existing chains hold such versions.
func TestPreparedSegmentsAfterRaise(t *testing.T) {
	t.Parallel()
	for _, olderApp := range []bool{false, true} {
		t.Run(fmt.Sprintf("older app %v", olderApp), func(t *testing.T) {
			c := newVoidClub(t, acl.RoleCoach)
			next := c.w.club.Head().ACL.Version + 1
			add := func(cr craft) {
				t.Helper()
				seq := len(c.hashes) + 1
				cr.scope, cr.seq = core, uint64(seq)
				cr.ops = []op.Op{memberOp(fmt.Sprintf("m%d", seq), fmt.Sprintf("0000019a1b2c-%04x", seq), seq)}
				if seq > 1 {
					cr.prev = &c.hashes[seq-2]
				}
				raw := c.w.craft(cr)
				c.mem.Put(c.path(seq), raw)
				c.hashes = append(c.hashes, wire.Hash(raw))
			}
			add(craft{aclVersion: next, epoch: 1})
			add(craft{aclVersion: next, epoch: 2, key: c.w.fileKey(core, 1)})
			add(craft{aclVersion: next, epoch: 2, key: randomKey(t)})
			c.r.sync()
			if st, seq := c.r.stream(c.w.dev.ID, core); st != StatusWaiting || seq != 0 {
				t.Fatalf("before the raise: %s at %d", st, seq)
			}

			c.a.raise(c.w, acl.RoleSecretary, olderApp)
			if !olderApp {
				// Without its key, r passes the first one and waits at the second.
				s := branchClub{t: t, mem: c.mem}
				putBack := s.remove(layout.KeyPath(core, 2, c.r.dev.ID))
				for range DefaultMaxAttempts + 1 {
					c.r.sync()
				}
				if st, seq := c.r.stream(c.w.dev.ID, core); st != StatusWaiting || seq != 0 || c.r.voids(c.w, core) != "1-1 "+VoidEpoch {
					t.Errorf("without the key: %s at %d, void segments %q", st, seq, c.r.voids(c.w, core))
				}
				putBack()
			}
			c.w.refresh()
			add(craft{})
			for _, n := range []*node{c.a, c.r} {
				n.sync()
				if olderApp {
					c.want(n, 4, "2-3 "+VoidEpoch, 1, 4)
				} else {
					c.want(n, 4, "1-3 "+VoidEpoch+"+"+VoidKey, 4)
				}
				if !n.warns(c.w) {
					t.Errorf("%s does not warn", n.name)
				}
			}
		})
	}
}

// A raise loses nothing: what another device wrote offline under the version
// before still counts, everybody who may reads the old data, and admitting a
// device starts no epoch.
func TestRaiseKeepsRightfulChanges(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, o, w, e := newNode(t, "a", mem), newNode(t, "o", mem), newNode(t, "w", mem), newNode(t, "e", mem)
	a.create()
	a.admit(o, acl.RoleBoard)
	a.admit(w, acl.RoleCoach)
	syncAll(a, o, w)
	want := []string{a.member(1, "Before", "Raise").ID}
	syncAll(a, o, w)
	if _, err := a.club.ChangeRole(ctx, w.dev.ID, acl.RoleSecretary); err != nil {
		t.Fatal(err)
	}
	if e := a.club.Head().Epochs[core]; e != 2 {
		t.Fatalf("epoch %d", e)
	}
	// o does not know the raise yet.
	want = append(want, o.member(2, "Offline", "Change").ID)
	if rep, err := o.eng.Sync(ctx); err != nil || rep.UploadErr != nil || o.club.Head().Epochs[core] != 1 {
		t.Fatalf("offline change: %+v, %v", rep, err)
	}
	syncAll(a, o, w)
	want = append(want, w.member(3, "With", "New role").ID)
	syncAll(w, a, o)
	epochs := fmt.Sprint(a.club.Head().Epochs)
	a.admit(e, acl.RoleBoard)
	if got := fmt.Sprint(a.club.Head().Epochs); got != epochs {
		t.Errorf("epochs %s after an admission, want %s", got, epochs)
	}
	e.sync()
	want = append(want, e.member(4, "New", "Device").ID)
	syncAll(e, a, o, w)
	for _, n := range []*node{a, o, w, e} {
		for _, id := range want {
			if !n.has(id) {
				t.Errorf("%s lacks a member", n.name)
			}
		}
	}
	converged(t, []db.Scope{core}, a, o, w, e)
	converged(t, nil, a, o, e)
}

// A secretary may write members.core already, but a purge and a snapshot also
// need rw on admin. What it prepared before it becomes a board member does
// not count. With a raise by an older app it does.
func TestPreparedPurgeAndSnapshotAfterRaise(t *testing.T) {
	for _, olderApp := range []bool{false, true} {
		t.Run(fmt.Sprintf("purge, older app %v", olderApp), func(t *testing.T) {
			openPurgeGate(t)
			c := newVoidClub(t, acl.RoleSecretary)
			m := c.a.member(1, "Erika", "Musterfrau")
			syncAll(c.a, c.r, c.w)
			c.mem.Put(c.path(1), c.w.craft(craft{scope: core, seq: 1, aclVersion: c.w.club.Head().ACL.Version + 1,
				ops: []op.Op{purgeOp("members", map[string]any{"id": m.ID}, hlcAt(time.Now(), 9))}}))
			c.a.raise(c.w, acl.RoleBoard, olderApp)
			for _, n := range []*node{c.a, c.r} {
				n.sync()
				purged := n.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`) == 0
				if purged != olderApp || (n.voids(c.w, core) == "1-1 "+VoidEpoch) == olderApp {
					t.Errorf("%s: purged %v, void segments %q", n.name, purged, n.voids(c.w, core))
				}
			}
		})
		t.Run(fmt.Sprintf("snapshot, older app %v", olderApp), func(t *testing.T) {
			c := newVoidClub(t, acl.RoleSecretary)
			c.a.member(1, "Erika", "Musterfrau")
			syncAll(c.a, c.r, c.w)
			forge := func(s *replica.Snapshot) {
				for i := range s.Rows {
					if cell, ok := s.Rows[i].Cells["last_name"]; ok {
						cell.V = "Forged"
						s.Rows[i].Cells["last_name"] = cell
					}
				}
			}
			// The oldest one, so that a joining device would take it first.
			path, raw := c.w.sealSnapshotFor(core, c.w.club.Head().ACL.Version+1, "000000000001-0000", forge, c.w.frontiers(core))
			c.a.raise(c.w, acl.RoleBoard, olderApp)
			en, _ := layout.Parse(path)
			c.a.sync()
			c.a.eng.keys = map[keyRef][]byte{}
			b, issue, err := c.a.eng.checkSnapshot(ctx, c.a.club.Chain(), en, raw)
			if err != nil || (b != nil) != olderApp || (issue == snapOK) != olderApp {
				t.Errorf("snapshot used %v, issue %d, %v", b != nil, issue, err)
			}
			e := newNode(t, "e", c.mem)
			c.a.admit(e, acl.RoleBoard)
			e.sync()
			if forged := e.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Forged'`) == 1; forged != olderApp {
				t.Errorf("the new device took the prepared snapshot: %v", forged)
			}
		})
	}
}

// noACL fails to write ACL versions while on is set, so that a change aborts
// after its key files were written.
type noACL struct {
	transport.Transport
	on bool
}

var errNoACL = errors.New("aborted")

func (n *noACL) Create(c context.Context, path string, data []byte) error {
	if n.on && strings.HasPrefix(path, layout.ACLDir) {
		return errNoACL
	}
	return n.Transport.Create(c, path, data)
}

// The key of an aborted attempt is known to devices before the raise, so a
// segment made with it does not count. It does not matter whether the device
// had a key file in the attempt or somebody passed the key on.
func TestPreparedSegmentWithKeyOfAbortedAttempt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		role   string
		scope  db.Scope
		passed bool // the key comes from another reader
		raise  bool // the aborted change is the raise itself, else a revocation
	}{
		{name: "aborted raise", role: acl.RoleSecretary, scope: core, raise: true},
		{name: "aborted revocation", role: acl.RoleSecretary, scope: core},
		{name: "aborted revocation, key passed on", role: acl.RoleTreasurer, scope: db.ScopeFinance, passed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			tr := &noACL{Transport: mem}
			a, r, x, w := newNode(t, "a", tr), newNode(t, "r", mem), newNode(t, "x", mem), newNode(t, "w", mem)
			a.create()
			a.admit(r, acl.RoleBoard)
			a.admit(x, acl.RoleBoard)
			a.admit(w, acl.RoleCoach)
			syncAll(a, r, x, w)

			tr.on = true
			var err error
			if tc.raise {
				_, err = a.club.ChangeRole(ctx, w.dev.ID, tc.role)
			} else {
				_, err = a.club.Revoke(ctx, x.dev.ID, nil)
			}
			if !errors.Is(err, errNoACL) {
				t.Fatalf("aborted change: %v", err)
			}
			tr.on = false

			from := w
			if tc.passed {
				from = r
			}
			key := from.fileKey(tc.scope, 2)
			if !tc.passed {
				// It hides that it read the file.
				if err := mem.Delete(ctx, layout.KeyPath(tc.scope, 2, w.dev.ID)); err != nil {
					t.Fatal(err)
				}
			}
			ops := []op.Op{memberOp("m1", "0000019a1b2c-0001", 1)}
			if tc.scope == db.ScopeFinance {
				ops = []op.Op{transactionOp("m1", "0000019a1b2c-0001", "income")}
			}
			mem.Put(layout.SegmentPath(w.dev.ID, tc.scope, 1),
				w.craft(craft{scope: tc.scope, seq: 1, aclVersion: w.club.Head().ACL.Version + 1, epoch: 2, key: key, ops: ops}))

			v, err := a.club.ChangeRole(ctx, w.dev.ID, tc.role)
			if err != nil {
				t.Fatal(err)
			}
			if v.Epochs[tc.scope] != 3 || keys.Verify(tc.scope, 3, key, v.KeyChecks[tc.scope][2]) == nil {
				t.Errorf("epoch %d", v.Epochs[tc.scope])
			}
			for _, n := range []*node{a, r} {
				n.sync()
				if got := n.voids(w, tc.scope); got != "1-1 "+VoidEpoch {
					t.Errorf("%s: void segments %q", n.name, got)
				}
				if got := n.count(`SELECT (SELECT COUNT(*) FROM members) + (SELECT COUNT(*) FROM finance_transactions)`); got != 0 {
					t.Errorf("%s: the prepared change counts", n.name)
				}
			}
		})
	}
}

// A raise on one branch of a fork, and a rightful change of d, whose rights
// are the same on both, written on the losing one. Its segment does not count
// after the decision, but d sends the change again, and new ones work
// everywhere.
func TestForkWithRaiseKeepsChangeOfAuthor(t *testing.T) {
	t.Parallel()
	for _, losing := range []bool{true, false} {
		t.Run(fmt.Sprintf("raise on the losing branch %v", losing), func(t *testing.T) {
			s := newBranchClub(t, acl.RoleCoach)
			raise := func(by *node) func() (*acl.Version, error) {
				return func() (*acl.Version, error) { return by.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleSecretary) }
			}
			lost, chosen := raise(s.b), s.unchanged
			if !losing {
				lost = func() (*acl.Version, error) { return s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard) }
				chosen = raise(s.a)
			}
			v, err := lost()
			if err != nil {
				t.Fatal(err)
			}
			s.follow(s.b, s.d)
			own := s.d.member(2, "Written", "There").ID
			s.follow(s.d, s.b)
			if !s.b.has(own) {
				t.Fatal("b did not apply d's member")
			}
			s.choose([]*acl.Version{v}, chosen)
			syncAll(s.a, s.b, s.d)
			later := s.d.member(3, "After", "Decision").ID
			syncAll(s.d, s.a, s.b)
			for _, n := range []*node{s.a, s.b, s.d} {
				if !n.has(own) || !n.has(later) {
					t.Errorf("%s: member of the lost branch %v, later one %v", n.name, n.has(own), n.has(later))
				}
			}
			if got := s.d.voids(s.d, core); got != "1-1 "+VoidEpoch {
				t.Errorf("d's own void segments %q", got)
			}
			converged(t, nil, s.a, s.b, s.d)
		})
	}
}

// Giving a role back and revoking the device with a waiting stream: the app
// asks, and with consent nothing prepared counts (§17.4).
func TestPreparedSegmentUnknownAtRevocation(t *testing.T) {
	c := newVoidClub(t, acl.RoleCoach)
	c.mem.Put(c.path(1), c.w.craft(craft{scope: core, seq: 1, aclVersion: c.w.club.Head().ACL.Version + 1,
		ops: []op.Op{memberOp("m1", "0000019a1b2c-0001", 1)}}))
	c.a.sync()
	if _, err := c.a.club.ChangeRole(ctx, c.w.dev.ID, acl.RoleSecretary); err != nil {
		t.Fatal(err)
	}
	if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, nil); !errors.Is(err, club.ErrRevokeLosesChanges) {
		t.Fatalf("revocation with a waiting stream: %v", err)
	}
	// Syncing first is safe now, and lifts the question.
	c.a.sync()
	if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	for _, n := range []*node{c.a, c.r} {
		n.sync()
		if n.has("m1") {
			t.Errorf("%s: the prepared change counts", n.name)
		}
	}
}
