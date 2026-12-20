package club

import (
	"bytes"
	"database/sql"
	"errors"
	"testing"
	"time"
)

// joinColumns returns the enrollment checkpoint state of conn for
// comparison.
func joinColumns(t *testing.T, conn *sql.DB) string {
	t.Helper()
	return queryString(t, conn, `SELECT status || '|' || hex(ifnull(join_request_hash, '')) || '|' || ifnull(join_active_seen_at, '') || '|' ||
		ifnull(checkpoint_path, '') || '|' || hex(ifnull(checkpoint_file_hash, '')) || '|' || hex(ifnull(checkpoint_plaintext, '')) || '|' ||
		ifnull(checkpoint_receipt, '') || '|' || ifnull(checkpoint_fixed_at, '') || '|' || ifnull(join_failed, '') || '|' ||
		checkpoint_code_attempts || '|' || ifnull(checkpoint_code_ok_at, '') || '|' || ifnull(checkpoint_pinned_at, '') || '|' ||
		hex(ifnull(checkpoint_body, '')) || '|' || ifnull(checkpoint_author, '') FROM sync_club`)
}

// reopen opens the club of a restored database for b, with b's clock.
func (s *pinSetup) reopen(conn *sql.DB) *Club {
	s.t.Helper()
	c, err := Open(ctx, conn, s.b.dev, s.mem)
	if err != nil {
		s.t.Fatal(err)
	}
	c.Now = func() time.Time { return s.now }
	return c
}

func TestRestoreBeforeFixingKeepsTheFixedFile(t *testing.T) {
	// A backup from before fixing must not let a second file be fixed:
	// someone who overheard the code would get a second chance.
	s := newPinSetup(t)
	backup := backupOf(t, s.b.conn)
	code := s.write(s.honest(nil))
	s.fix()
	if _, err := s.enter(wrongCode(code)); err != nil {
		t.Fatal(err)
	}
	want := joinColumns(t, s.b.conn)

	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := joinColumns(t, restored); got != want {
		t.Fatalf("checkpoint state after restore:\n%s\nwant\n%s", got, want)
	}
	c := s.reopen(restored)
	if st, err := c.CheckpointStatus(ctx); err != nil || st.State != CheckpointFixed || st.AttemptsLeft != MaxCodeAttempts-1 {
		t.Fatalf("status after restore: %+v, %v", st, err)
	}
	// Another file in the folder is a second file, not a candidate.
	s.write(s.honest(nil))
	if _, err := c.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := c.JoinStep(ctx)
	var jf *JoinFailedError
	if !errors.As(err, &jf) || jf.Reason != JoinFailedSwapped || st.State != CheckpointFailed {
		t.Fatalf("second file after restore: %+v, %v", st, err)
	}
}

func TestRestoreBeforePinningKeepsThePinnedCheckpoint(t *testing.T) {
	s := newPinSetup(t)
	backup := backupOf(t, s.b.conn)
	s.b.complete(s.write(s.honest(nil)))
	want := joinColumns(t, s.b.conn)
	if !bytes.Contains([]byte(want), []byte(StatusMember)) {
		t.Fatalf("setup: %s", want)
	}

	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := joinColumns(t, restored); got != want {
		t.Fatalf("checkpoint state after restore:\n%s\nwant\n%s", got, want)
	}
	c := s.reopen(restored)
	if c.Status() != StatusMember {
		t.Fatalf("status after restore: %s", c.Status())
	}
	if _, err := c.Refresh(ctx); err != nil || c.Status() != StatusMember {
		t.Fatalf("refresh after restore: %s, %v", c.Status(), err)
	}
}

func TestRestoreKeepsAFailedJoin(t *testing.T) {
	// The join failed (the state is normally removed at once; here the
	// device stopped in between): a backup from before does not undo it.
	s := newPinSetup(t)
	backup := backupOf(t, s.b.conn)
	s.write(s.honest(nil))
	s.write(s.honest(nil))
	if st, err := s.b.club.ReceiveCheckpoint(ctx); err != nil || st.Reason != JoinFailedSeveralFiles {
		t.Fatalf("setup: %+v, %v", st, err)
	}
	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := queryString(t, restored, `SELECT join_failed FROM sync_club`); got != JoinFailedSeveralFiles {
		t.Fatalf("join_failed after restore: %q", got)
	}
	c := s.reopen(restored)
	st, err := c.JoinStep(ctx)
	if !errors.Is(err, ErrJoinFailed) || st.Reason != JoinFailedSeveralFiles {
		t.Fatalf("join step after restore: %+v, %v", st, err)
	}
}

func TestRestoreKeepsTheEarlierActiveTime(t *testing.T) {
	// Nothing fixed yet: the 14 days for a checkpoint file keep counting
	// from the first time the device saw itself active.
	s := newPinSetup(t)
	backup := backupOf(t, s.b.conn)
	if st, err := s.b.club.JoinStep(ctx); err != nil || !st.Approved {
		t.Fatalf("setup: %+v, %v", st, err)
	}
	seen := queryString(t, s.b.conn, `SELECT join_active_seen_at FROM sync_club`)
	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := queryString(t, restored, `SELECT ifnull(join_active_seen_at, '') FROM sync_club`); got != seen {
		t.Fatalf("active time after restore %q, want %q", got, seen)
	}
}

func TestRestoreOfJoinStateFromRememberedMarks(t *testing.T) {
	// Marks remembered by an earlier blocked restore keep the checkpoint
	// state (JSON round trip), and a restore carries it over.
	s := newPinSetup(t)
	backup := backupOf(t, s.b.conn)
	s.write(s.honest(nil))
	s.fix()
	want := joinColumns(t, s.b.conn)
	other := newPinSetup(t)
	insertOwnMarks(t, other.b.conn, s.b.conn)
	m, err := readRemembered(ctx, other.b.conn)
	if err != nil || m.Join == nil || m.Join.Path == nil {
		t.Fatalf("remembered: %+v, %v", m, err)
	}
	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" || joinColumns(t, restored) != want {
		t.Fatalf("restore: %s, %s", reason, joinColumns(t, restored))
	}
}
