package club

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// joinColumns returns the enrollment checkpoint state of conn for
// comparison.
func joinColumns(t *testing.T, conn *sql.DB) string {
	t.Helper()
	return queryString(t, conn, `SELECT status || '|' || hex(ifnull(join_request_hash, '')) || '|' || ifnull(join_active_seen_at, '') || '|' ||
		ifnull(checkpoint_path, '') || '|' || hex(ifnull(checkpoint_file_hash, '')) || '|' || hex(ifnull(checkpoint_plaintext, '')) || '|' ||
		ifnull(checkpoint_receipt, '') || '|' || ifnull(checkpoint_fixed_at, '') || '|' || ifnull(join_failed, '') || '|' ||
		checkpoint_code_attempts || '|' || ifnull(checkpoint_code_ok_at, '') || '|' || ifnull(checkpoint_pinned_at, '') || '|' ||
		hex(ifnull(checkpoint_body, '')) || '|' || ifnull(checkpoint_author, '') || '|' ||
		hex(ifnull(checkpoint_done, '')) || '|' || ifnull(checkpoint_done_at, '') || '|' || ifnull(checkpoint_deleted_at, '') FROM sync_club`)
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

// openCopy opens a copy of the database at path, standing in for the
// database a restore replaces.
func openCopy(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestRestoreKeepsTheLaterPinOfTheBackup(t *testing.T) {
	// The replaced database only fixed the file (for example remembered
	// marks of an earlier blocked restore); the backup already pinned the
	// checkpoint. The pin is the later stage and stays, with the status.
	s := newPinSetup(t)
	code := s.write(s.honest(nil))
	s.fix()
	replaced := openCopy(t, backupOf(t, s.b.conn))
	s.expectPinned(s.enter(code))
	want := joinColumns(t, s.b.conn)
	backup := backupOf(t, s.b.conn)

	restored, reason := restoreOver(t, replaced, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := joinColumns(t, restored); got != want {
		t.Fatalf("checkpoint state after restore:\n%s\nwant\n%s", got, want)
	}
	if c := s.reopen(restored); c.Status() != StatusMember || c.AwaitsCheckpoint() {
		t.Fatalf("status after restore: %s, awaits %v", c.Status(), c.AwaitsCheckpoint())
	}
}

func TestRestoreKeepsTheFailedJoinOfTheBackup(t *testing.T) {
	// The replaced database only fixed the file; the backup holds a failed
	// join (the device stopped before leaving). The failure stays.
	s := newPinSetup(t)
	s.write(s.honest(nil))
	s.fix()
	replaced := openCopy(t, backupOf(t, s.b.conn))
	s.write(s.honest(nil))
	st, err := s.b.club.ReceiveCheckpoint(ctx)
	if err != nil || st.State != CheckpointFailed {
		t.Fatalf("setup: %+v, %v", st, err)
	}
	want := joinColumns(t, s.b.conn)
	backup := backupOf(t, s.b.conn)

	restored, reason := restoreOver(t, replaced, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := joinColumns(t, restored); got != want {
		t.Fatalf("checkpoint state after restore:\n%s\nwant\n%s", got, want)
	}
	if _, err := s.reopen(restored).JoinStep(ctx); !errors.Is(err, ErrJoinFailed) {
		t.Fatalf("join step after restore: %v", err)
	}
}

func TestRestoreKeepsTheCheckpointDuty(t *testing.T) {
	// A backup whose row lacks the duty (as if from before it was set)
	// does not make the joining device a member without a checkpoint.
	s := newPinSetup(t)
	if _, err := s.b.conn.Exec(`UPDATE sync_club SET checkpoint_required = 0`); err != nil {
		t.Fatal(err)
	}
	backup := backupOf(t, s.b.conn)
	if _, err := s.b.conn.Exec(`UPDATE sync_club SET checkpoint_required = 1`); err != nil {
		t.Fatal(err)
	}
	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if n := queryInt(t, restored, `SELECT checkpoint_required FROM sync_club`); n != 1 {
		t.Fatalf("checkpoint_required after restore: %d", n)
	}
	c := s.reopen(restored)
	if _, err := c.Refresh(ctx); err != nil || c.Status() != StatusJoining || !c.AwaitsCheckpoint() {
		t.Fatalf("after restore: %s, awaits %v, %v", c.Status(), c.AwaitsCheckpoint(), err)
	}
}

func TestRestoreOfPendingJoinBackupKeepsAMemberWithoutDuty(t *testing.T) {
	// The device joined before the checkpoint existed: today a member
	// without the duty, with scope keys and an unsent change. The backup is
	// from while its request was still open; migration 34 gave it the duty.
	// The replaced database decides: no duty, the device stays a member.
	s := newPinSetup(t)
	backup := memberWithPendingJoinBackup(t, s)
	if n := queryInt(t, s.b.conn, `SELECT checkpoint_required FROM sync_club`); n != 0 {
		t.Fatalf("setup: duty %d", n)
	}

	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if n := queryInt(t, restored, `SELECT checkpoint_required FROM sync_club`); n != 0 {
		t.Fatalf("checkpoint_required after restore: %d", n)
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_keys`); n == 0 {
		t.Fatal("scope keys of the replaced database lost")
	}
	c := s.reopen(restored)
	if _, err := c.Refresh(ctx); err != nil || c.Status() != StatusMember || c.AwaitsCheckpoint() {
		t.Fatalf("after restore: %s, awaits %v, %v", c.Status(), c.AwaitsCheckpoint(), err)
	}
	if err := c.CancelJoin(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := c.JoinStep(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("join step: %v", err)
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_keys`); n == 0 {
		t.Fatal("scope keys removed")
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_outbox`); n != 1 {
		t.Fatalf("unsent changes lost: %d", n)
	}
}

// rememberWithoutJoin blocks conn and stores its marks as remembered marks
// without the join state, as the version before the checkpoint wrote them.
func rememberWithoutJoin(t *testing.T, conn *sql.DB) {
	t.Helper()
	m, _, err := readMarks(ctx, conn)
	if err != nil || m == nil {
		t.Fatalf("marks: %v, %v", m, err)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "join")
	if raw, err = json.Marshal(fields); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_restore_marks (id, marks) VALUES (1, ?)`, string(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE sync_club SET restore_blocked = ?`, BlockStreamMismatch); err != nil {
		t.Fatal(err)
	}
	if r, err := readRemembered(ctx, conn); err != nil || r == nil || r.Join != nil {
		t.Fatalf("remembered: %+v, %v", r, err)
	}
}

// memberWithPendingJoinBackup makes s.b a member without the duty, with
// scope keys and an unsent change (it joined before the checkpoint
// existed), and returns a backup from while its request was still open.
func memberWithPendingJoinBackup(t *testing.T, s *pinSetup) string {
	t.Helper()
	if _, err := s.b.conn.Exec(`INSERT INTO sync_outbox (scope, hlc, op) VALUES (?, '0000019a1b2c-0009', '{}')`, db.ScopeMembersCore); err != nil {
		t.Fatal(err)
	}
	backup := backupOf(t, s.b.conn)
	if _, err := s.b.conn.Exec(`UPDATE sync_club SET status = ?, checkpoint_required = 0, join_request_hash = NULL`, StatusMember); err != nil {
		t.Fatal(err)
	}
	old, err := Open(ctx, s.b.conn, s.b.dev, s.mem)
	if err != nil {
		t.Fatal(err)
	}
	s.b.club = old
	s.b.refresh()
	if old.Status() != StatusMember || old.AwaitsCheckpoint() || len(s.b.cachedScopes()) == 0 {
		t.Fatalf("setup: %s, awaits %v, keys %v", old.Status(), old.AwaitsCheckpoint(), s.b.cachedScopes())
	}
	return backup
}

func TestRestoreFromMarksWithoutJoinKeepsAMemberWithoutDuty(t *testing.T) {
	// An old member had a blocked restore under the version before the
	// checkpoint: its remembered marks have no join state. A backup from
	// while its request was still open (migrated with the duty) must not
	// lock it out.
	s := newPinSetup(t)
	backup := memberWithPendingJoinBackup(t, s)
	rememberWithoutJoin(t, s.b.conn)

	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if n := queryInt(t, restored, `SELECT checkpoint_required FROM sync_club`); n != 0 {
		t.Fatalf("checkpoint_required after restore: %d", n)
	}
	c := s.reopen(restored)
	if _, err := c.Refresh(ctx); err != nil || c.Status() != StatusMember || c.AwaitsCheckpoint() {
		t.Fatalf("after restore: %s, awaits %v, %v", c.Status(), c.AwaitsCheckpoint(), err)
	}
	if err := c.CancelJoin(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("cancel: %v", err)
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_keys`); n == 0 {
		t.Fatal("scope keys removed")
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_outbox`); n != 1 {
		t.Fatalf("unsent changes lost: %d", n)
	}
}

func TestRestoreFromMarksWithoutJoinKeepsTheDutyOfAPendingJoin(t *testing.T) {
	// Marks without join state of a device still joining without keys and
	// streams keep the backup's duty.
	s := newPinSetup(t)
	if n := queryInt(t, s.b.conn, `SELECT checkpoint_required FROM sync_club`); n != 1 {
		t.Fatalf("setup: duty %d", n)
	}
	backup := backupOf(t, s.b.conn)
	rememberWithoutJoin(t, s.b.conn)

	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if n := queryInt(t, restored, `SELECT checkpoint_required FROM sync_club`); n != 1 {
		t.Fatalf("checkpoint_required after restore: %d", n)
	}
	c := s.reopen(restored)
	if _, err := c.Refresh(ctx); err != nil || c.Status() != StatusJoining || !c.AwaitsCheckpoint() {
		t.Fatalf("after restore: %s, awaits %v, %v", c.Status(), c.AwaitsCheckpoint(), err)
	}
}

func TestRestoreKeepsThePinnedStatusOfTheBackupOverAnUnsettledJoin(t *testing.T) {
	// The replaced database has nothing settled yet (joining, same ACL
	// version); the backup already pinned its checkpoint. The pin stays,
	// and with it the status: a pinned device never returns to "joining".
	s := newPinSetup(t)
	replaced := openCopy(t, backupOf(t, s.b.conn))
	s.b.complete(s.write(s.honest(nil)))
	want := joinColumns(t, s.b.conn)
	backup := backupOf(t, s.b.conn)
	if r, b := queryInt(t, replaced, `SELECT acl_version FROM sync_club`), queryInt(t, s.b.conn, `SELECT acl_version FROM sync_club`); r < b {
		t.Fatalf("setup: replaced ACL version %d below the backup's %d", r, b)
	}
	if got := queryString(t, replaced, `SELECT status FROM sync_club`); got != StatusJoining {
		t.Fatalf("setup: replaced status %s", got)
	}

	restored, reason := restoreOver(t, replaced, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := joinColumns(t, restored); got != want {
		t.Fatalf("checkpoint state after restore:\n%s\nwant\n%s", got, want)
	}
	if c := s.reopen(restored); c.Status() != StatusMember || c.AwaitsCheckpoint() {
		t.Fatalf("status after restore: %s, awaits %v", c.Status(), c.AwaitsCheckpoint())
	}
}
