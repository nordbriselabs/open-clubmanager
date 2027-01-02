package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A file of the folder that is there but cannot be read does not stop the check of old
// bases, nor the sync (§8.3, "Bases from before the rule"). What another action of the
// device finds out meanwhile is not lost either.

// The base, or a file its check needs, cannot be read for a while: the sync goes on, the
// other scopes are up to date, and the scope is reported incomplete and receives. The
// check is made up for later.
func TestBaseCheckReadError(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"base", "segment at its frontier", "first snapshot"} {
		for _, known := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, positions stored %v", file, known), func(t *testing.T) {
				t.Parallel()
				s, path, members := lacking(t)
				s.d.update()
				if !known {
					s.d.exec(`UPDATE sync_scopes SET assumed = NULL WHERE scope = ?`, core)
				}
				if n := s.d.count(`SELECT COUNT(*) FROM sync_scopes WHERE scope = ? AND (assumed IS NOT NULL) = ?`, core, known); n != 1 {
					t.Fatal("the positions are not as the test wants them")
				}
				unread := map[string]string{"base": path, "segment at its frontier": layout.SegmentPath(s.c.dev.ID, core, 2), "first snapshot": s.a.initialSnapshot(core)}[file]
				s.d.eng.Tr = &failingGet{Transport: s.mem, path: unread}
				for i := range 2 {
					s.a.transaction("Other scope")
					arrives(t, s.a, s.d)
					if n := s.d.count(`SELECT COUNT(*) FROM finance_transactions`); n != i+1 {
						t.Errorf("%d changes of another scope arrived, want %d", n, i+1)
					}
					rep := s.d.sync()
					if !slices.Equal(rep.Incomplete, []db.Scope{core}) || len(rep.Rebuilt)+len(s.d.pending()) != 0 || s.d.basesDue() != 1 || s.d.coreBase() != path {
						t.Fatalf("incomplete %v, rebuilt %v, pending %+v, %d due, base %s", rep.Incomplete, rep.Rebuilt, s.d.pending(), s.d.basesDue(), s.d.coreBase())
					}
				}
				s.d.eng.Tr = s.mem
				if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.d.basesDue() != 0 || !s.d.has(members[0]) {
					t.Errorf("rebuilt %v, incomplete %v, %d due, member %v", rep.Rebuilt, rep.Incomplete, s.d.basesDue(), s.d.has(members[0]))
				}
			})
		}
	}
}

// A base once shown to lack changes keeps its scopes waiting, and that is all it does
// while its file cannot be read.
func TestLackingBaseUnreadableWhilePending(t *testing.T) {
	t.Parallel()
	s, own := blocked(t)
	waits := len(s.d.pending())
	s.d.eng.Tr = &failingGet{Transport: s.mem, path: s.d.coreBase()}
	for _, known := range []bool{true, false} {
		if !known {
			s.d.exec(`UPDATE sync_scopes SET assumed = NULL WHERE scope = ?`, core)
		}
		if rep := s.d.sync(); !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 || len(s.d.pending()) != waits || s.d.basesDue() != 1 || !s.d.has(own) {
			t.Errorf("positions stored %v: incomplete %v, rebuilt %v, pending %+v, %d due", known, rep.Incomplete, rep.Rebuilt, s.d.pending(), s.d.basesDue())
		}
	}
}

// cancelAt ends the sync when the file at path is read.
type cancelAt struct {
	transport.Transport
	path   string
	cancel func()
}

func (f *cancelAt) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == f.path {
		f.cancel()
		return nil, ctx.Err()
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

// The end of the sync is no read error, and neither is an error of the database.
func TestBaseCheckStopped(t *testing.T) {
	t.Parallel()
	s, path, _ := lacking(t)
	s.d.update()
	s.d.refresh()
	for _, known := range []bool{true, false} {
		if !known {
			s.d.exec(`UPDATE sync_scopes SET assumed = NULL WHERE scope = ?`, core)
		}
		canceled, cancel := context.WithCancel(ctx)
		s.d.eng.Tr = &cancelAt{s.mem, path, cancel}
		if _, err := s.d.eng.Sync(canceled); !errors.Is(err, context.Canceled) || s.d.basesDue() == 0 {
			t.Errorf("positions stored %v: %v, %d due", known, err, s.d.basesDue())
		}
		cancel()
	}
	s.d.eng.Tr = s.mem
	chain := s.d.club.Chain()
	defer s.d.eng.withKeys()()
	lost, err := s.d.eng.lostBranches(ctx, chain)
	if err != nil {
		t.Fatal(err)
	}
	repair := s.d.breakAfter(path)
	_, _, err = s.d.eng.recheckBase(ctx, chain, lost, core)
	repair()
	if err == nil || unreadable(ctx, err) {
		t.Errorf("error of the database: %v", err)
	}
}

// Without any lost version nothing has to be read.
func TestBaseCheckNoLostBranchUnreadable(t *testing.T) {
	t.Parallel()
	a := newBranchClub(t, acl.RoleCoach).a
	a.exec(`UPDATE sync_scopes SET base_due = 1, assumed = NULL WHERE scope = ?`, core)
	a.eng.Tr = &failingGet{Transport: a.tr, path: a.coreBase()}
	defer a.eng.withKeys()()
	if got, _, err := a.eng.recheckBase(ctx, a.club.Chain(), lostBranches{}, core); err != nil || got != baseFine {
		t.Errorf("verdict %d, %v", got, err)
	}
}

// What an earlier app version stored about the positions a base covers does not decide
// while its file can be read.
func TestBaseCheckStoredPositionsWrong(t *testing.T) {
	t.Parallel()
	s, path, members := lacking(t)
	s.d.update()
	s.d.exec(`UPDATE sync_scopes SET assumed = '{}' WHERE scope = ?`, core)
	if n := s.d.count(`SELECT COUNT(*) FROM sync_scopes WHERE scope = ? AND accepted = 'accepted' AND base_due = 1`, core); n != 1 {
		t.Fatal("the base is not as the test wants it")
	}
	if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) || s.d.basesDue() != 0 || !s.d.has(members[0]) || s.d.coreBase() == path {
		t.Errorf("rebuilt %v, %d due, member %v, base %s", rep.Rebuilt, s.d.basesDue(), s.d.has(members[0]), s.d.coreBase())
	}
}

// foundAt calls found before the file at path is read.
type foundAt struct {
	transport.Transport
	path  string
	found func()
}

func (f *foundAt) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == f.path {
		f.found()
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

// A lost version that another action stores while a base is checked, or between the
// choice of a base and the rebuild, keeps the base due: it was judged without it.
func TestBaseCheckVersionFoundMeanwhile(t *testing.T) {
	t.Parallel()
	// The base of d holds a made-up value, which only the second lost version shows.
	start := func(t *testing.T) (s *lostAdminClub, found func()) {
		s = newLostAdminClub(t, admittedLater, true, oldHLC)
		syncAll(s.d)
		s.d.rebuildFrom(s.taken)
		s.d.exec(`CREATE TABLE kept AS SELECT * FROM sync_acl_branches`)
		s.d.exec(`DELETE FROM sync_acl_branches WHERE version = (SELECT MAX(version) FROM sync_acl_branches)`)
		if n := s.d.count(`SELECT COUNT(*) FROM sync_acl_branches`); n != 1 || !s.d.isForged() {
			t.Fatalf("%d lost versions left, forged value %v", n, s.d.isForged())
		}
		return s, s.d.refresh
	}
	wantDue := func(t *testing.T, s *lostAdminClub) {
		t.Helper()
		if n := s.d.count(`SELECT COUNT(*) FROM sync_acl_branches`); n != 2 || !s.d.isForged() {
			t.Fatalf("%d lost versions, forged value %v: nothing was tested", n, s.d.isForged())
		}
		if s.d.count(`SELECT base_due FROM sync_scopes WHERE scope = ?`, core) != 1 {
			t.Error("the base is not due any more")
		}
		if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) || s.d.isForged() || s.d.basesDue() != 0 {
			t.Errorf("rebuilt %v, forged value %v, %d due", rep.Rebuilt, s.d.isForged(), s.d.basesDue())
		}
	}
	for name, recheck := range map[string]any{"check of the base": nil, "check after a branch was left": "due"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, found := start(t)
			s.d.exec(`UPDATE sync_scopes SET base_due = 1`)
			s.d.exec(`UPDATE sync_scopes SET assumed = NULL WHERE scope = ?`, db.ScopeFinance)
			s.d.exec(`UPDATE sync_acl_branches SET recheck = ?`, recheck)
			defer s.d.eng.withKeys()()
			// The base of finance is looked at when that of members.core has passed.
			s.d.eng.Tr = &foundAt{Transport: s.mem, path: s.a.initialSnapshot(db.ScopeFinance), found: found}
			rep := &Report{}
			if err := s.d.eng.revalidate(ctx, s.d.club.Chain(), nil, rep); err != nil || len(rep.Rebuilt) != 0 {
				t.Fatalf("rebuilt %v, %v", rep.Rebuilt, err)
			}
			s.d.eng.Tr = s.mem
			wantDue(t, s)
		})
	}
	t.Run("rebuild", func(t *testing.T) {
		t.Parallel()
		s, found := start(t)
		wipe := s.d.eng.withKeys()
		chain := s.d.club.Chain()
		b, _, err := s.d.eng.chooseBase(ctx, chain, nil, core, chain[len(chain)-1])
		if err != nil || b == nil || b.path != s.taken || b.stillDue {
			t.Fatalf("base %+v, %v", b, err)
		}
		found()
		if err := s.d.eng.inTx(ctx, func(tx *sql.Tx) error {
			return s.d.eng.rebuildScopes(ctx, tx, chain[len(chain)-1], []db.Scope{core}, map[db.Scope]*base{core: b})
		}); err != nil {
			t.Fatal(err)
		}
		wipe()
		wantDue(t, s)
	})
}

// A rebuild from another base that is interrupted changes nothing. The next sync makes
// up for it.
func TestReplaceBaseInterrupted(t *testing.T) {
	t.Parallel()
	for name, trigger := range map[string]string{
		"reset":      `BEFORE DELETE ON members`,
		"base":       `BEFORE INSERT ON sync_scopes`,
		"mark":       `BEFORE UPDATE OF base_due ON sync_scopes`,
		"own change": `AFTER INSERT ON members WHEN NEW.last_name = 'Change'`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newDueClub(t, false, false)
			own := s.a.member(20, "Own", "Change").ID
			s.wantDue()
			s.wantDue()
			s.putSecond()
			s.a.refresh()
			before := s.a.everything()
			s.a.exec(`CREATE TRIGGER aborted ` + trigger + ` BEGIN SELECT RAISE(ABORT, 'aborted'); END`)
			if _, err := s.a.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "engine: bases: ") || !strings.Contains(err.Error(), "aborted") {
				t.Fatalf("sync: %v", err)
			}
			if s.a.everything() != before || len(s.a.pending()) != 0 {
				t.Error("the interrupted rebuild changed something")
			}
			s.a.exec(`DROP TRIGGER aborted`)
			s.a.reopen()
			if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.a.basesDue() != 0 || s.a.coreBase() != s.second || !s.a.has(own) || !s.a.has(s.member) {
				t.Errorf("rebuilt %v, incomplete %v, %d due, base %s, own change %v, member %v", rep.Rebuilt, rep.Incomplete, s.a.basesDue(), s.a.coreBase(), s.a.has(own), s.a.has(s.member))
			}
		})
	}
}

// All scopes are rebuilt with members.core. While there is no base for one of them,
// members.core waits too: it is reported, goes on receiving and keeps what it has. Here
// the device itself writes the missing snapshot at the end of that sync, so the next one
// makes up for the rebuild.
func TestReplaceBaseOfCoreOtherScopeWithout(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, false, false)
	s.a.transaction("Kept")
	s.wantDue()
	later := s.d.member(21, "New", "Change").ID
	s.d.sync() // before, or it would write the missing one
	s.remove(s.a.initialSnapshot(db.ScopeFinance))
	s.putSecond()
	s.wantDue()
	if n := s.a.count(`SELECT COUNT(*) FROM finance_transactions`); n != 1 || !s.a.has(s.member) || !s.a.has(later) {
		t.Errorf("%d transactions, member %v, new change %v", n, s.a.has(s.member), s.a.has(later))
	}
	rep := s.a.sync()
	if !slices.Contains(rep.Rebuilt, core) || !slices.Contains(rep.Rebuilt, db.ScopeFinance) || len(rep.Incomplete) != 0 || s.a.basesDue() != 0 || s.a.coreBase() != s.second {
		t.Errorf("rebuilt %v, incomplete %v, %d due, base %s", rep.Rebuilt, rep.Incomplete, s.a.basesDue(), s.a.coreBase())
	}
	if n := s.a.count(`SELECT COUNT(*) FROM finance_transactions`); n != 1 || !s.a.has(s.member) {
		t.Errorf("afterwards: %d transactions, member %v", n, s.a.has(s.member))
	}
}

// A rebuild for the clock epochs of waiting changes may use the base although it could
// not be checked. It stays due.
func TestBaseDueKeptBySettling(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	s.a.sync()
	s.putBase()
	own := s.a.member(20, "Own", "Change").ID
	s.a.exec(`UPDATE sync_outbox SET clock_epoch = 2`)
	defer s.a.eng.withKeys()()
	rep := &Report{}
	done, err := s.a.eng.settleTogether(ctx, s.a.club.Chain(), nil, []db.Scope{core}, rep)
	if err != nil || !slices.Equal(done, []db.Scope{core}) || !slices.Contains(rep.Rebuilt, core) {
		t.Fatalf("settled %v, rebuilt %v, %v", done, rep.Rebuilt, err)
	}
	if n := s.a.count(`SELECT COUNT(*) FROM sync_outbox WHERE clock_epoch > 1`); n != 0 || !s.a.has(own) || !s.a.has(s.member) {
		t.Errorf("%d changes with the old clock epoch, own change %v, member %v", n, s.a.has(own), s.a.has(s.member))
	}
	if due, err := DueBaseScopes(ctx, s.a.conn); err != nil || !slices.Equal(due, []db.Scope{core}) || s.a.coreBase() != s.base {
		t.Errorf("due %v, %v, base %s", due, err, s.a.coreBase())
	}
}

// The record of an invalid segment below a base that is due holds for other snapshots
// that name a version at or after the first known fork. The segments below one from
// before are not read, so neither is their record asked.
func TestBaseDueRecordedInvalidBeforeFork(t *testing.T) {
	t.Parallel()
	for _, before := range []bool{true, false} {
		t.Run(fmt.Sprintf("named before the fork %v", before), func(t *testing.T) {
			t.Parallel()
			s := newDueClub(t, false, true)
			lost, err := s.a.eng.lostBranches(ctx, s.a.club.Chain())
			if err != nil || lost.from < 2 {
				t.Fatalf("%+v, %v", lost, err)
			}
			version := lost.from
			if before {
				version--
			}
			other, _ := s.b.sealSnapshotFor(core, version, "000000000002-0000", nil, s.positions())
			s.a.exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) SELECT scope, hash, ?, 1 FROM sync_scopes WHERE scope = ?`, s.b.dev.ID, core)
			if !before {
				s.wantDue()
				return
			}
			if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.a.coreBase() != other {
				t.Errorf("rebuilt %v, incomplete %v, base %s", rep.Rebuilt, rep.Incomplete, s.a.coreBase())
			}
		})
	}
}

// Whether a proof without a result is tried again depends on everything that may let
// it succeed, and on nothing else.
func TestProofState(t *testing.T) {
	t.Parallel()
	a := newBranchClub(t, acl.RoleCoach).a
	a.transaction("Other scope")
	a.sync()
	defer a.eng.withKeys()()
	state := func() string {
		t.Helper()
		got, err := a.eng.proofState(ctx, a.club.Head(), core)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	last := state()
	if state() != last {
		t.Fatal("the state changes on its own")
	}
	mem := a.tr.(*transport.Memory)
	other := db.ScopeFinance
	set := func(q string, args ...any) func() { return func() { a.exec(q, args...) } }
	for _, tc := range []struct {
		name    string
		change  func()
		differs bool
	}{
		{"segment", func() { mem.Put(layout.SegmentPath(a.dev.ID, core, 9), []byte("x")) }, true},
		{"size of a file", func() { mem.Put(layout.SegmentPath(a.dev.ID, core, 9), []byte("xy")) }, true},
		{"snapshot", func() { mem.Put(layout.SnapshotPath(core, 1, "000000000009-0000", a.dev.ID), []byte("x")) }, true},
		{"snapshot gone", func() {
			if err := mem.Delete(ctx, layout.SnapshotPath(core, 1, "000000000009-0000", a.dev.ID)); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"file of another scope", func() {
			mem.Put(layout.SegmentPath(a.dev.ID, other, 9), []byte("x"))
			mem.Put(layout.SnapshotPath(other, 1, "000000000009-0000", a.dev.ID), []byte("x"))
		}, false},
		{"void segment", set(`INSERT INTO sync_void_runs (device_id, scope, first_seq, last_seq, prev_hash, last_hash, causes) VALUES ('dev-x', ?, 1, 1, '', 'h', '[]')`, core), true},
		{"invalid segment below the base", set(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) SELECT scope, hash, 'dev-x', 1 FROM sync_scopes WHERE scope = ?`, core), true},
		{"invalid segment below another one", set(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) VALUES (?, 'other', 'dev-x', 1)`, core), false},
		{"positions", set(`UPDATE sync_scopes SET assumed = '{"dev-x":3}' WHERE scope = ?`, core), true},
		{"how it was accepted", set(`UPDATE sync_scopes SET accepted = 'unproven' WHERE scope = ?`, core), true},
		{"what it rests on", set(`UPDATE sync_scopes SET rests_acl = 7 WHERE scope = ?`, core), true},
		{"due", set(`UPDATE sync_scopes SET base_due = 1 WHERE scope = ?`, core), true},
		{"base of another scope", set(`UPDATE sync_scopes SET base_due = 1, rests_acl = 7 WHERE scope = ?`, other), false},
		{"key", func() { a.eng.keys[keyRef{core, a.club.Head().Epochs[core]}] = nil }, true},
		{"another base", set(`UPDATE sync_scopes SET hash = ? WHERE scope = ?`, wire.Hash([]byte("x")), core), true},
	} {
		tc.change()
		now := state()
		if (now != last) != tc.differs {
			t.Errorf("%s: state differs %v, want %v", tc.name, now != last, tc.differs)
		}
		last = now
	}
	a.eng.Tr = failingList{a.tr}
	if got, err := a.eng.proofState(ctx, a.club.Head(), core); err == nil || !unreadable(ctx, err) {
		t.Errorf("without the list of files: %q, %v", got, err)
	}
}

// failingList cannot list the folder.
type failingList struct{ transport.Transport }

func (failingList) List(context.Context, string) ([]transport.FileInfo, error) {
	return nil, errors.New("not readable now")
}
