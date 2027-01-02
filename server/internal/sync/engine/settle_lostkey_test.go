package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover own void segments whose changes the history
// lacks after a restore, and those written with a key the selected chain does
// not have (ADR 0010, section 2 "Reading").

// dropKey takes the key of an epoch of members.core away from n, on the device
// and in the folder, and returns what puts the files back.
func (s *branchClub) dropKey(n *node, epoch uint64) (putBack func()) {
	s.t.Helper()
	n.exec(`DELETE FROM sync_keys WHERE scope = ? AND epoch = ?`, core, epoch)
	n.exec(`DELETE FROM sync_key_drafts WHERE scope = ? AND epoch = ?`, core, epoch)
	files, err := s.mem.List(ctx, fmt.Sprintf("keys/%s/%d/", core, epoch))
	if err != nil {
		s.t.Fatal(err)
	}
	var back []func()
	for _, f := range files {
		if strings.Contains(f.Path, n.dev.ID) {
			back = append(back, s.remove(f.Path))
		}
	}
	if len(back) == 0 {
		s.t.Fatal("no key file")
	}
	return func() {
		for _, fn := range back {
			fn()
		}
	}
}

// lostHistory is ownVoid after b restored a backup from before the void segment:
// its history lacks the change, and only the lost branch has the key. With clock
// set that branch raised the clock epoch too.
func lostHistory(t *testing.T, clock bool) (s *branchClub, member string) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	s.b.member(5, "Before", "Decision")
	s.b.sync()
	backup := filepath.Join(t.TempDir(), "backup.db")
	s.b.exec(`VACUUM INTO ?`, backup)
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if clock {
		s.b.raiseClock(s.mem, core)
	}
	s.b.sync()
	member = s.b.member(2, "Raised", "Epoch").ID
	s.b.sync()
	s.choose(s.b.club.Chain()[before:], func() (*acl.Version, error) {
		if clock {
			if _, err := s.unchanged(); err != nil {
				return nil, err
			}
		}
		return s.unchanged()
	})
	s.b.mustRestore(backup)
	if s.b.has(member) {
		t.Fatal("the backup holds the change")
	}
	// A restore keeps the keys of the replaced database. Here only the folder
	// has the one of the lost branch, as on a new installation.
	s.b.exec(`DELETE FROM sync_keys WHERE scope = ? AND epoch = 2`, core)
	return s, member
}

// The changes come back from the void segment itself, wherever the key of the
// lost branch is, and reach the others with their original clocks.
func TestSettleReadsVoidSegmentWithLostKey(t *testing.T) {
	t.Parallel()
	const epoch = 2
	for _, where := range []string{"key file in the folder", "on the device", "draft on the device", "own copy in the folder", "clock epoch raised there"} {
		t.Run(where, func(t *testing.T) {
			s, member := lostHistory(t, where == "clock epoch raised there")
			path := layout.KeyPath(core, epoch, s.b.dev.ID)
			wrapped, err := s.mem.Get(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			insert := map[string]string{
				"on the device":       `INSERT INTO sync_keys (scope, epoch, wrapped) VALUES (?, ?, ?)`,
				"draft on the device": `INSERT INTO sync_key_drafts (scope, epoch, wrapped) VALUES (?, ?, ?)`,
			}[where]
			if insert != "" {
				s.dropKey(s.b, epoch)
				s.b.exec(insert, core, epoch, wrapped)
			}
			if where == "own copy in the folder" {
				k, err := keys.Unwrap(wrapped, s.b.dev.Age)
				if err != nil {
					t.Fatal(err)
				}
				sum, err := wire.ParseHash(keys.Check(core, epoch, k))
				if err != nil {
					t.Fatal(err)
				}
				s.dropKey(s.b, epoch)
				s.mem.Put(layout.KeyCopyPath(core, epoch, s.b.dev.ID, sum), wrapped)
			}
			rep := s.b.sync()
			if !s.b.settled() || !s.b.has(member) || len(rep.Incomplete) != 0 || len(rep.MissingKeys) != 0 || rep.Written != 1 || len(s.b.missing()) != 0 {
				t.Fatalf("settled %v, member %v, incomplete %v, keys %v, written %d", s.b.settled(), s.b.has(member), rep.Incomplete, rep.MissingKeys, rep.Written)
			}
			syncAll(s.a, s.b, s.d)
			for _, n := range []*node{s.a, s.b, s.d} {
				if !n.has(member) || n.raised() != 0 {
					t.Errorf("%s: member %v, %d of the lost clock epoch", n.name, n.has(member), n.raised())
				}
			}
			// The key serves for nothing else: the segment stays void, and no
			// new one names the epoch.
			if got := s.a.voids(s.b, core); got != "2-2 wrong_epoch" {
				t.Errorf("void segments %q", got)
			}
			if n := s.b.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ? AND pk LIKE ? AND tbl = 'members'`, s.b.dev.ID, "%"+member+"%"); n != 1 {
				t.Errorf("the change is %d times in the history", n)
			}
			converged(t, nil, s.a, s.b, s.d)
			if rep := s.b.sync(); rep.Written != 0 || !s.b.settled() {
				t.Errorf("written %d again, settled %v", rep.Written, s.b.settled())
			}
		})
	}
}

// Without the key nothing is dropped or guessed: the scope waits and names the
// key, new changes go on, and the key file from the folder's bin ends it. A file
// with another key does not.
func TestSettleNamesMissingLostKey(t *testing.T) {
	t.Parallel()
	s, member := lostHistory(t, false)
	putBack := s.dropKey(s.b, 2)
	later := s.b.member(3, "After", "Restore").ID
	want := []club.KeyRef{{Scope: core, Epoch: 2}}
	waits := func(when string) {
		t.Helper()
		rep := s.b.sync()
		if !slices.Equal(rep.MissingKeys, want) || !slices.Contains(rep.Incomplete, core) || s.b.settled() || s.b.has(member) || s.b.unsent() != 0 {
			t.Errorf("%s: keys %v, incomplete %v, settled %v, member %v, %d unsent", when, rep.MissingKeys, rep.Incomplete, s.b.settled(), s.b.has(member), s.b.unsent())
		}
	}
	waits("without the key")
	k, err := keys.New()
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := keys.Wrap(k, s.b.dev.AgeRecipient())
	if err != nil {
		t.Fatal(err)
	}
	s.mem.Put(layout.KeyPath(core, 2, s.b.dev.ID), wrapped)
	waits("with another key")
	putBack()
	if rep := s.b.sync(); len(rep.MissingKeys) != 0 || len(rep.Incomplete) != 0 || !s.b.settled() {
		t.Errorf("keys %v, incomplete %v, settled %v with the key", rep.MissingKeys, rep.Incomplete, s.b.settled())
	}
	syncAll(s.a, s.b, s.d)
	if !s.a.has(member) || !s.a.has(later) {
		t.Errorf("on a: member %v, later one %v", s.a.has(member), s.a.has(later))
	}
	converged(t, nil, s.a, s.b, s.d)
}

// failingPath is a folder in which one file cannot be read.
type failingPath struct {
	transport.Transport
	path string
}

func (f *failingPath) Get(ctx context.Context, path string) ([]byte, error) {
	if path == f.path {
		return nil, errors.New("not now")
	}
	return f.Transport.Get(ctx, path)
}

func (f *failingPath) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == f.path {
		return nil, errors.New("not now")
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

// A key file that is there but cannot be read now is not missing: nothing is
// decided for good, and nobody is told to look for it.
func TestSettleLostKeyUnreadable(t *testing.T) {
	s, member := lostHistory(t, false)
	s.b.tr = &failingPath{s.mem, layout.KeyPath(core, 2, s.b.dev.ID)}
	c, err := club.Open(ctx, s.b.conn, s.b.dev, s.b.tr)
	if err != nil {
		t.Fatal(err)
	}
	s.b.attach(c)
	if rep := s.b.sync(); len(rep.MissingKeys) != 0 || !slices.Contains(rep.Incomplete, core) || s.b.settled() || s.b.has(member) {
		t.Errorf("keys %v, incomplete %v, settled %v, member %v", rep.MissingKeys, rep.Incomplete, s.b.settled(), s.b.has(member))
	}
	own, err := func() (ownSent, error) {
		defer s.b.eng.withKeys()()
		return s.b.eng.ownOps(ctx, s.b.club.Chain(), core)
	}()
	if err != nil || own.read[2] || !own.unread {
		t.Errorf("the segment is given up for good: %+v, unread %v, %v", own.read, own.unread, err)
	}
}

// An error of the database is no key file that cannot be read: it ends the sync, and the
// next one makes up for it.
func TestSettleLostKeyDatabaseError(t *testing.T) {
	t.Parallel()
	s, member := lostHistory(t, false)
	s.b.refresh()
	// Of all the engine asks here, only the search for a key of a lost branch needs it.
	s.b.exec(`ALTER TABLE sync_spare_keys RENAME TO gone`)
	if rep, err := s.b.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "sync_spare_keys") || unreadable(ctx, err) {
		t.Errorf("sync: %+v, %v, want the error of the database", rep, err)
	}
	if s.b.has(member) || s.b.settled() {
		t.Errorf("member %v, settled %v", s.b.has(member), s.b.settled())
	}
	s.b.exec(`ALTER TABLE gone RENAME TO sync_spare_keys`)
	if rep := s.b.sync(); !s.b.settled() || !s.b.has(member) || len(rep.Incomplete) != 0 {
		t.Errorf("afterwards: settled %v, member %v, incomplete %v", s.b.settled(), s.b.has(member), rep.Incomplete)
	}
}

// Settling aborted at its last step leaves the restored data as it was.
func TestSettleLostHistoryAborted(t *testing.T) {
	t.Parallel()
	s, member := lostHistory(t, false)
	s.b.refresh()
	s.b.exec(`CREATE TRIGGER aborted BEFORE UPDATE OF own_checked ON sync_streams WHEN NEW.own_checked = 1 BEGIN SELECT RAISE(ABORT, 'aborted'); END`)
	if _, err := s.b.eng.Sync(ctx); err == nil {
		t.Fatal("sync succeeded")
	}
	if s.b.has(member) || s.b.unsent() != 0 || s.b.settled() {
		t.Errorf("member %v, %d unsent, settled %v", s.b.has(member), s.b.unsent(), s.b.settled())
	}
	s.b.exec(`DROP TRIGGER aborted`)
	syncAll(s.b, s.a, s.d)
	if !s.a.has(member) {
		t.Error("the member did not reach a")
	}
	converged(t, nil, s.a, s.b, s.d)
}

// The key of an epoch the selected chain uses is missing for good. A void
// segment holds up the stream only if the history lacks its changes. Otherwise
// they go back from there, and the entry names the segment, as that holds all of
// the change should a final erasure reduce it.
func TestSettleWithoutKeyOfUsedEpoch(t *testing.T) {
	t.Parallel()
	for name, restored := range map[string]bool{"history holds the change": false, "history lacks it": true} {
		t.Run(name, func(t *testing.T) {
			s := newBranchClub(t, acl.RoleCoach)
			backup := filepath.Join(t.TempDir(), "backup.db")
			s.d.exec(`VACUUM INTO ?`, backup)
			v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
			if err != nil {
				t.Fatal(err)
			}
			s.follow(s.b, s.d)
			member := s.d.member(2, "Sent", "There").ID
			s.d.sync()
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
			if restored {
				s.d.mustRestore(backup)
			}
			// The data of the others is checked first, with the key.
			putFile := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
			s.d.sync()
			putFile()
			putKey := s.dropKey(s.d, 1)
			rep := s.d.sync()
			if restored {
				if !slices.Equal(rep.MissingKeys, []club.KeyRef{{Scope: core, Epoch: 1}}) || s.d.settled() || !slices.Contains(rep.Incomplete, core) {
					t.Errorf("keys %v, settled %v, incomplete %v", rep.MissingKeys, s.d.settled(), rep.Incomplete)
				}
				putKey()
				rep = s.d.sync()
			}
			if len(rep.MissingKeys) != 0 || !s.d.settled() || !s.d.has(member) {
				t.Errorf("keys %v, settled %v, member %v", rep.MissingKeys, s.d.settled(), s.d.has(member))
			}
			if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back = 1 AND taken_from = 1`); n == 0 || n != s.d.unsent() {
				t.Errorf("%d of %d changes name the segment", n, s.d.unsent())
			}
			s.role(s.d, acl.RoleSecretary)
			syncAll(s.d, s.a, s.b)
			if !s.a.has(member) || s.d.unsent() != 0 {
				t.Errorf("member on a %v, %d unsent", s.a.has(member), s.d.unsent())
			}
			converged(t, nil, s.a, s.b, s.d)
		})
	}
}

// Like segments that count, void ones are not applied to a scope without a
// starting state.
func TestSettleLostHistoryWaitsForBase(t *testing.T) {
	s, member := lostHistory(t, false)
	s.b.refresh()
	s.b.exec(`CREATE TABLE test_scopes AS SELECT * FROM sync_scopes`)
	s.b.exec(`DELETE FROM sync_scopes WHERE scope = ?`, core)
	defer s.b.eng.withKeys()()
	lost, err := s.b.eng.lostBranches(ctx, s.b.club.Chain())
	if err != nil {
		t.Fatal(err)
	}
	s.b.eng.branches.due = lost.due // as if revalidate had checked them
	settle := func() bool {
		t.Helper()
		done, _, err := s.b.eng.settleScope(ctx, s.b.club.Chain(), core)
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	if settle() || s.b.has(member) || s.b.unsent() != 0 {
		t.Errorf("settled without a base: member %v, %d unsent", s.b.has(member), s.b.unsent())
	}
	s.b.exec(`INSERT INTO sync_scopes SELECT * FROM test_scopes WHERE scope = ?`, core)
	if !settle() || !s.b.has(member) {
		t.Errorf("not settled with a base: member %v", s.b.has(member))
	}
}

// A final erasure in a void segment the history lacks is only noted, also by an
// admin, and never applied here. The other changes of the segment go out, also
// from an app version that does not apply erasures.
func TestSettleLostHistoryWithPurge(t *testing.T) {
	for _, role := range []string{acl.RoleBoard, acl.RoleSecretary} {
		t.Run(role, func(t *testing.T) {
			openPurgeGate(t) // per subtest: one closes it for a while, so they never run in parallel
			s := newBranchClub(t, acl.RoleCoach)
			erased := s.d.former(2, "Musterfrau")
			syncAll(s.d, s.a, s.b)
			backup := filepath.Join(t.TempDir(), "backup.db")
			s.d.exec(`VACUUM INTO ?`, backup)
			v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
			if err != nil {
				t.Fatal(err)
			}
			s.follow(s.b, s.d)
			other := s.d.member(3, "Other", "Change").ID
			s.d.erase(erased, "Musterfrau")
			s.d.sync()
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
			s.role(s.d, role)
			s.d.mustRestore(backup)
			if role == acl.RoleBoard {
				applyPurges = false
				if rep := s.d.sync(); !s.d.settled() || s.d.named("Musterfrau") != 1 || s.d.unsent() != 0 || rep.Written != 1 || len(rep.Incomplete) != 0 {
					t.Errorf("gate closed: settled %v, %d named, %d unsent, written %d, incomplete %v", s.d.settled(), s.d.named("Musterfrau"), s.d.unsent(), rep.Written, rep.Incomplete)
				}
				applyPurges = true
			}
			syncAll(s.d, s.a, s.b)
			s.d.wantUndone(undoneMember(erased, true))
			if n := s.d.purgeOps(); n != 0 {
				t.Errorf("%d erasures sent without a new confirmation", n)
			}
			for _, n := range []*node{s.a, s.b, s.d} {
				if n.named("Musterfrau") != 1 || !n.has(other) {
					t.Errorf("%s: %d named, other member %v", n.name, n.named("Musterfrau"), n.has(other))
				}
			}
			if !s.d.settled() || s.d.unsent() != 0 {
				t.Errorf("settled %v, %d unsent", s.d.settled(), s.d.unsent())
			}
			converged(t, nil, s.a, s.b, s.d)
		})
	}
}

// The clock epoch of a change the history lacks is that of the lost version its
// segment names. Of several candidates the lowest counts, so that an old change
// never beats a newer one for that.
func TestLostClockEpoch(t *testing.T) {
	k, other := make([]byte, keys.Size), append(make([]byte, keys.Size-1), 1)
	version := func(n, clock uint64, key []byte, rw bool) *acl.ACL {
		p := acl.Read
		if rw {
			p = acl.ReadWrite
		}
		return &acl.ACL{Version: n,
			Roles:   map[string]acl.Role{"r": {core: p}},
			Devices: []acl.Device{{DeviceID: "self", Role: "r", Status: acl.StatusActive}},
			Epochs:  map[db.Scope]uint64{core: 1}, ClockEpochs: map[db.Scope]uint64{core: clock},
			KeyChecks: map[db.Scope][]string{core: {keys.Check(core, 1, key)}},
		}
	}
	lost := []*acl.ACL{version(5, 9, k, true), version(6, 4, k, true), version(6, 3, k, true), version(6, 1, other, true), version(6, 2, k, false)}
	for _, c := range []struct {
		named, want uint64
	}{{6, 3}, {5, 9}, {7, 7}} {
		if got := lostClockEpoch(lost, "self", core, c.named, 1, k, 7); got != c.want {
			t.Errorf("version %d: clock epoch %d, want %d", c.named, got, c.want)
		}
	}
}

// While the key is only missing, a sync with nothing to settle stays quiet.
func TestMissingKeysOnlyForLackingChanges(t *testing.T) {
	s, member := ownVoid(t)
	s.dropKey(s.b, 2)
	time.Sleep(2 * time.Millisecond)
	if rep := s.b.sync(); len(rep.MissingKeys) != 0 || !s.b.settled() {
		t.Errorf("keys %v, settled %v", rep.MissingKeys, s.b.settled())
	}
	syncAll(s.a, s.b, s.d)
	if !s.a.has(member) {
		t.Error("the member did not reach a")
	}
	converged(t, nil, s.a, s.b, s.d)
}
