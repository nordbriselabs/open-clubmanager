package club

import (
	"errors"
	"testing"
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
