package club

import (
	"errors"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// The error paths of the code and of pinning: a database failure returns an
// error, keeps the status "joining" and the stored state, and the next step
// goes on as if it had not happened.

// pinState is every stored column of the code and of pinning.
func (s *pinSetup) pinState() string {
	s.t.Helper()
	return queryString(s.t, s.b.conn, `SELECT status || '|' || checkpoint_code_attempts || '|' || quote(checkpoint_code_ok_at) || '|' ||
		quote(checkpoint_pinned_at) || '|' || quote(checkpoint_body) || '|' || quote(checkpoint_author) || '|' || quote(join_failed) FROM sync_club WHERE id = 1`)
}

func (s *pinSetup) exec(query string) {
	s.t.Helper()
	if _, err := s.b.conn.Exec(query); err != nil {
		s.t.Fatal(err)
	}
}

// failingCode expects EnterCheckpointCode to fail with a database error and
// to leave the stored state and the status as they were.
func (s *pinSetup) failingCode(code string) {
	s.t.Helper()
	before := s.pinState()
	st, err := s.enter(code)
	if err == nil || errors.Is(err, ErrJoinFailed) || st != nil {
		s.t.Fatalf("enter = %+v, %v; want a database error", st, err)
	}
	if after := s.pinState(); after != before {
		s.t.Fatalf("state changed by a failed step:\n%s\n%s", before, after)
	}
	if s.b.club.Status() != StatusJoining {
		s.t.Fatalf("status %s after a failed step", s.b.club.Status())
	}
}

var raises = map[string]string{
	"error":      `RAISE(ABORT, 'broken')`,
	"no row hit": `RAISE(IGNORE)`,
}

func TestCheckpointDatabaseErrorCountingAWrongCode(t *testing.T) {
	for name, raise := range raises {
		t.Run(name, func(t *testing.T) {
			s := newPinSetup(t)
			code := s.write(s.honest(nil))
			s.fix()
			s.exec(`CREATE TRIGGER count_fails BEFORE UPDATE OF checkpoint_code_attempts ON sync_club BEGIN SELECT ` + raise + `; END`)
			s.failingCode(wrongCode(code))
			s.exec(`DROP TRIGGER count_fails`)
			if st, err := s.enter(wrongCode(code)); err != nil || st.AttemptsLeft != MaxCodeAttempts-1 {
				t.Fatalf("after the retry: %+v, %v", st, err)
			}
		})
	}
}

func TestCheckpointDatabaseErrorAcceptingTheCode(t *testing.T) {
	for name, raise := range raises {
		t.Run(name, func(t *testing.T) {
			s := newPinSetup(t)
			code := s.write(s.honest(nil))
			s.fix()
			s.exec(`CREATE TRIGGER ok_fails BEFORE UPDATE OF checkpoint_code_ok_at ON sync_club BEGIN SELECT ` + raise + `; END`)
			s.failingCode(code)
			s.exec(`DROP TRIGGER ok_fails`)
			s.expectPinned(s.enter(code))
		})
	}
}

func TestCheckpointDatabaseErrorPinning(t *testing.T) {
	for name, raise := range raises {
		t.Run(name, func(t *testing.T) {
			s := newPinSetup(t)
			code := s.write(s.honest(nil))
			s.fix()
			s.exec(`CREATE TRIGGER pin_fails BEFORE UPDATE OF checkpoint_pinned_at ON sync_club BEGIN SELECT ` + raise + `; END`)
			before := s.pinState()
			if st, err := s.enter(code); err == nil || st != nil {
				t.Fatalf("enter = %+v, %v", st, err)
			}
			// The code is accepted; nothing is pinned and the device is
			// still joining.
			if after := s.pinState(); after == before || queryString(t, s.b.conn, `SELECT quote(checkpoint_pinned_at) FROM sync_club`) != "NULL" {
				t.Fatalf("state: %s", after)
			}
			if s.b.club.Status() != StatusJoining || queryString(t, s.b.conn, `SELECT status FROM sync_club`) != StatusJoining {
				t.Fatalf("status %s", s.b.club.Status())
			}
			if _, err := s.b.club.JoinStep(ctx); err == nil {
				t.Fatal("join step pinned despite the trigger")
			}
			s.exec(`DROP TRIGGER pin_fails`)
			s.expectPinned(s.b.club.JoinStep(ctx))
		})
	}
}

func TestCheckpointDatabaseErrorFailingTheJoin(t *testing.T) {
	s := newPinSetup(t)
	code := s.write(s.honest(nil))
	s.fix()
	for i := 1; i < MaxCodeAttempts; i++ {
		if _, err := s.enter(wrongCode(code)); err != nil {
			t.Fatal(err)
		}
	}
	s.exec(`CREATE TRIGGER fail_fails BEFORE UPDATE OF join_failed ON sync_club BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	if st, err := s.enter(wrongCode(code)); err == nil || errors.Is(err, ErrJoinFailed) || st != nil {
		t.Fatalf("enter = %+v, %v", st, err)
	}
	// The third wrong code is counted; the next step fails the join without
	// another comparison, even with the right code.
	if n := s.attempts(); n != MaxCodeAttempts {
		t.Fatalf("attempts %d", n)
	}
	s.exec(`DROP TRIGGER fail_fails`)
	st, err := s.enter(code)
	s.expectFailed(st, err, JoinFailedWrongCode, true)
}

func TestCheckpointDatabaseErrorLeavingAfterAFailedJoin(t *testing.T) {
	// The join fails, but removing the club state fails: the error is
	// returned, the failure stays stored and the next join step removes the
	// state.
	s := newPinSetup(t)
	code := s.write(s.honest(nil))
	s.fix()
	for i := 1; i < MaxCodeAttempts; i++ {
		if _, err := s.enter(wrongCode(code)); err != nil {
			t.Fatal(err)
		}
	}
	s.exec(`CREATE TRIGGER leave_fails BEFORE DELETE ON sync_club BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	if st, err := s.enter(wrongCode(code)); err == nil || errors.Is(err, ErrJoinFailed) || st != nil {
		t.Fatalf("enter = %+v, %v", st, err)
	}
	if got := queryString(t, s.b.conn, `SELECT ifnull(join_failed, '') FROM sync_club`); got != JoinFailedWrongCode {
		t.Fatalf("join_failed %q", got)
	}
	if s.b.club.Status() != StatusJoining {
		t.Fatalf("status %s", s.b.club.Status())
	}
	if _, err := s.b.club.JoinStep(ctx); err == nil || errors.Is(err, ErrJoinFailed) {
		t.Fatalf("join step despite the trigger: %v", err)
	}
	s.exec(`DROP TRIGGER leave_fails`)
	st, err := s.b.club.JoinStep(ctx)
	s.expectFailed(st, err, JoinFailedWrongCode, true)
}

// failingCarryOver carries prev over to a copy of backup with the trigger
// installed and expects it to fail without changing the copy.
func failingCarryOver(t *testing.T, prev *PreviousSyncState, backup, trigger string) {
	t.Helper()
	restored, _ := restoreOver(t, nil, backup)
	before := joinColumns(t, restored) + queryString(t, restored, `SELECT quote(restore_blocked) || checkpoint_required FROM sync_club`)
	if _, err := restored.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	if _, err := CarryOverSyncState(ctx, restored, prev); err == nil {
		t.Fatal("carry over despite the trigger")
	}
	if after := joinColumns(t, restored) + queryString(t, restored, `SELECT quote(restore_blocked) || checkpoint_required FROM sync_club`); after != before {
		t.Fatalf("carry over changed the database:\n%s\n%s", before, after)
	}
}

func TestCarryOverOfTheEarlierActiveTimeFailsAsAWhole(t *testing.T) {
	s := newPinSetup(t)
	backup := backupOf(t, s.b.conn)
	if st, err := s.b.club.JoinStep(ctx); err != nil || !st.Approved {
		t.Fatalf("setup: %+v, %v", st, err)
	}
	prev, err := ReadPreviousSyncState(ctx, s.b.conn)
	if err != nil {
		t.Fatal(err)
	}
	failingCarryOver(t, prev, backup,
		`CREATE TRIGGER seen_fails BEFORE UPDATE OF join_active_seen_at ON sync_club BEGIN SELECT RAISE(ABORT, 'broken'); END`)
}

// statusFails fails setting the status "member", which only the carry-over
// of a pinned checkpoint does in these tests.
const statusFails = `CREATE TRIGGER status_fails BEFORE UPDATE OF status ON sync_club WHEN NEW.status = 'member' BEGIN SELECT RAISE(ABORT, 'broken'); END`

func TestCarryOverOfThePinnedStatusFailsAsAWhole(t *testing.T) {
	t.Run("replaced database pinned", func(t *testing.T) {
		// The backup is from before pinning but at a later ACL version, so
		// only the carry-over of the pin sets the status.
		s := newPinSetup(t)
		early := openCopy(t, backupOf(t, s.b.conn))
		code := s.write(s.honest(nil))
		s.fix()
		s.expectPinned(s.enter(code))
		prev, err := ReadPreviousSyncState(ctx, s.b.conn)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer); err != nil {
			t.Fatal(err)
		}
		c, err := Open(ctx, early, s.b.dev, s.mem)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Refresh(ctx); err != nil || c.Head().ACL.Version != 3 || c.Status() != StatusJoining {
			t.Fatalf("setup: %v", err)
		}
		failingCarryOver(t, prev, backupOf(t, early), statusFails)
	})
	t.Run("backup pinned", func(t *testing.T) {
		// The replaced database only fixed the file: its status "joining"
		// comes with its ACL chain, then the backup's pin sets "member".
		s := newPinSetup(t)
		code := s.write(s.honest(nil))
		s.fix()
		replaced := openCopy(t, backupOf(t, s.b.conn))
		s.expectPinned(s.enter(code))
		prev, err := ReadPreviousSyncState(ctx, replaced)
		if err != nil {
			t.Fatal(err)
		}
		failingCarryOver(t, prev, backupOf(t, s.b.conn), statusFails)
	})
}

func TestCarryOverOfJoinStateFailsAsAWhole(t *testing.T) {
	s := newPinSetup(t)
	backup := backupOf(t, s.b.conn)
	s.write(s.honest(nil))
	s.fix()
	prev, err := ReadPreviousSyncState(ctx, s.b.conn)
	if err != nil {
		t.Fatal(err)
	}
	restored, _ := restoreOver(t, nil, backup)
	before := joinColumns(t, restored) + queryString(t, restored, `SELECT quote(restore_blocked) FROM sync_club`)
	if _, err := restored.Exec(`CREATE TRIGGER carry_fails BEFORE UPDATE OF checkpoint_path ON sync_club BEGIN SELECT RAISE(ABORT, 'broken'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := CarryOverSyncState(ctx, restored, prev); err == nil {
		t.Fatal("carry over despite the trigger")
	}
	if after := joinColumns(t, restored) + queryString(t, restored, `SELECT quote(restore_blocked) FROM sync_club`); after != before {
		t.Fatalf("carry over changed the database:\n%s\n%s", before, after)
	}
}

func TestCarryOverOfTheDutyFromMarksWithoutJoinFailsAsAWhole(t *testing.T) {
	s := newPinSetup(t)
	backup := memberWithPendingJoinBackup(t, s)
	rememberWithoutJoin(t, s.b.conn)
	prev, err := ReadPreviousSyncState(ctx, s.b.conn)
	if err != nil || prev.Trusted == nil || prev.Trusted.Join != nil {
		t.Fatalf("setup: %+v, %v", prev, err)
	}
	failingCarryOver(t, prev, backup,
		`CREATE TRIGGER duty_fails BEFORE UPDATE OF checkpoint_required ON sync_club BEGIN SELECT RAISE(ABORT, 'broken'); END`)
}
