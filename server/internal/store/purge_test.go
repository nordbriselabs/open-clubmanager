package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// A local write that would set a value a purge erased is refused: every
// other device ignores it (the purge is absorbing, docs/sync-protocol.md
// §15.3), so it would only bring the value back on this device. Nothing is
// written, neither the row nor its clocks or outbox.
func TestWriteToPurgedRowIsRefused(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	m, err := s.CreateMember(ctx, MemberInput{Number: 1, FirstName: "Erika", LastName: "Muster"})
	if err != nil {
		t.Fatal(err)
	}
	pk := op.EncodePK(map[string]any{"id": m.ID})
	for _, col := range []string{"*", "first_name"} {
		if _, err := conn.Exec(`INSERT INTO sync_field_clock (tbl, pk, col, hlc, clock_epoch, purged) VALUES ('members', ?, ?, 'ffffffffffff-0000', 1, 1)
			ON CONFLICT (tbl, pk, col) DO UPDATE SET purged = 1`, pk, col); err != nil {
			t.Fatal(err)
		}
	}
	var outbox int
	conn.QueryRow(`SELECT COUNT(*) FROM sync_outbox`).Scan(&outbox)

	_, err = s.UpdateMember(ctx, m.ID, MemberInput{Number: 1, FirstName: "Erika", LastName: "Neu"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("update of a purged member: %v", err)
	}
	var last string
	var after int
	conn.QueryRow(`SELECT last_name FROM members WHERE id = ?`, m.ID).Scan(&last)
	conn.QueryRow(`SELECT COUNT(*) FROM sync_outbox`).Scan(&after)
	if last != "Muster" || after != outbox {
		t.Errorf("refused write left traces: last_name %q, outbox %d -> %d", last, outbox, after)
	}

	// Rows without purge marks are written as before.
	other, err := s.CreateMember(ctx, MemberInput{Number: 2, FirstName: "Max", LastName: "Muster"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateMember(ctx, other.ID, MemberInput{Number: 2, FirstName: "Max", LastName: "Neu"}); err != nil {
		t.Errorf("update of another member: %v", err)
	}
}

// markPurged writes purge marks for the columns of a row, as applying a
// purge does (sync_field_clock.purged).
func markPurged(t *testing.T, s *Store, table string, pk map[string]any, cols ...string) {
	t.Helper()
	conn := s.db
	for _, col := range cols {
		if _, err := conn.Exec(`INSERT INTO sync_field_clock (tbl, pk, col, hlc, clock_epoch, purged) VALUES (?, ?, ?, 'ffffffffffff-0000', 1, 1)
			ON CONFLICT (tbl, pk, col) DO UPDATE SET purged = 1`, table, op.EncodePK(pk), col); err != nil {
			t.Fatal(err)
		}
	}
}

// writeRow updates columns of one row through the sync writer.
func writeRow(s *Store, table, where string, args []any, set row) error {
	return s.inWriteTx(context.Background(), func(w *writer) error {
		_, err := w.update(table, where, args, set)
		return err
	})
}

// On a row purged with ["*"], the columns a purge never erases (primary
// key, foreign keys, created_at) stay writable: they keep the normal field
// rule on every device (§15.3). The tombstone and the purgeable columns are
// refused.
func TestPurgedRowKeepsKeyColumnsWritable(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	m, err := s.CreateMember(ctx, MemberInput{Number: 1, FirstName: "Erika", LastName: "Muster"})
	if err != nil {
		t.Fatal(err)
	}
	h1, err := s.CreateHousehold(ctx, HouseholdInput{Name: "Eins", MemberIDs: []string{m.ID}})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := s.CreateHousehold(ctx, HouseholdInput{Name: "Zwei"})
	if err != nil {
		t.Fatal(err)
	}
	markPurged(t, s, "household_members", map[string]any{"member_id": m.ID}, "*")

	where, args := `member_id = ?`, []any{m.ID}
	if err := writeRow(s, "household_members", where, args, row{"household_id": h2.ID}); err != nil {
		t.Errorf("foreign key of a purged row: %v", err)
	}
	if err := writeRow(s, "household_members", where, args, row{"created_at": "2026-01-02T00:00:00.000Z"}); err != nil {
		t.Errorf("created_at of a purged row: %v", err)
	}
	if err := writeRow(s, "household_members", where, args, row{"deleted_at": "2026-01-02T00:00:00.000Z"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("tombstone of a purged row: %v", err)
	}
	var hid string
	s.db.QueryRow(`SELECT household_id FROM household_members WHERE member_id = ?`, m.ID).Scan(&hid)
	if hid != h2.ID || hid == h1.ID {
		t.Errorf("household_id %s, want %s", hid, h2.ID)
	}
}

// A local write that would make a row reference an erased member is refused
// (ADR 0004 section 2.2): an insert with a new primary key that names the
// member, and an update that sets a foreign key to it. Nothing is written.
// Rows that already reference the member stay editable in their other
// columns, and other members are referenced as before.
func TestWriteReferencingErasedMemberIsRefused(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	erased, err := s.CreateMember(ctx, MemberInput{Number: 1, FirstName: "Erika", LastName: "Muster"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateMember(ctx, MemberInput{Number: 2, FirstName: "Max", LastName: "Muster"})
	if err != nil {
		t.Fatal(err)
	}
	ev, err := s.CreateEvent(ctx, EventInput{Title: "Training", Category: "training",
		Start: time.Date(2026, 3, 1, 18, 0, 0, 0, time.UTC), End: time.Date(2026, 3, 1, 19, 0, 0, 0, time.UTC),
		TimeZone: "Europe/Berlin", Recurrence: "none"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(ctx, TaskInput{Title: "Aufräumen", Status: "open", Recurrence: "none", AssigneeMemberID: &erased.ID})
	if err != nil {
		t.Fatal(err)
	}
	// A tombstoned attendance row of the member from before the erasure
	// (its own row is not marked, as on a device that cannot read it yet).
	oldAttendance := row{"event_id": ev.ID, "occurrence_date": "2026-02-01", "member_id": erased.ID}
	if err := s.inWriteTx(ctx, func(w *writer) error {
		if err := w.upsert("event_attendance", oldAttendance, row{"status": "present"}); err != nil {
			return err
		}
		_, err := w.update("event_attendance", `member_id = ?`, []any{erased.ID}, row{"deleted_at": "2026-02-02T00:00:00Z"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	markPurged(t, s, "members", map[string]any{"id": erased.ID}, "*")
	count := func() (n int) {
		conn.QueryRow(`SELECT (SELECT COUNT(*) FROM sync_outbox) + (SELECT COUNT(*) FROM event_attendance)`).Scan(&n)
		return n
	}
	before := count()

	attend := func(memberID string) error {
		return s.inWriteTx(ctx, func(w *writer) error {
			return w.upsert("event_attendance",
				row{"event_id": ev.ID, "occurrence_date": "2026-03-01", "member_id": memberID}, row{"status": "present"})
		})
	}
	if err := attend(erased.ID); !errors.Is(err, ErrInvalidReference) {
		t.Errorf("attendance of an erased member: %v, want ErrInvalidReference", err)
	}
	// Reviving the existing row references the member again, although its
	// key columns are unchanged.
	revive := s.inWriteTx(ctx, func(w *writer) error {
		return w.upsert("event_attendance", oldAttendance, row{"status": "absent", "deleted_at": nil})
	})
	if !errors.Is(revive, ErrInvalidReference) {
		t.Errorf("revived attendance of an erased member: %v, want ErrInvalidReference", revive)
	}
	// So does reviving a row whose foreign key names the member.
	if err := writeRow(s, "tasks", `id = ?`, []any{task.ID}, row{"deleted_at": "2026-02-02T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	before = count()
	if err := writeRow(s, "tasks", `id = ?`, []any{task.ID}, row{"deleted_at": nil}); !errors.Is(err, ErrInvalidReference) {
		t.Errorf("revived task of an erased member: %v, want ErrInvalidReference", err)
	}
	if err := writeRow(s, "tasks", `id = ?`, []any{task.ID}, row{"linked_member_id": erased.ID}); !errors.Is(err, ErrInvalidReference) {
		t.Errorf("task linked to an erased member: %v, want ErrInvalidReference", err)
	}
	if after := count(); after != before {
		t.Errorf("refused writes left traces: %d -> %d rows", before, after)
	}

	// The task that already names the member keeps its other columns
	// writable; other members are referenced as before.
	if err := writeRow(s, "tasks", `id = ?`, []any{task.ID}, row{"title": "Neu"}); err != nil {
		t.Errorf("unrelated column of a row that references the member: %v", err)
	}
	if err := attend(other.ID); err != nil {
		t.Errorf("attendance of another member: %v", err)
	}
}

// A mark on single columns (without "*") refuses only those columns; the
// other columns of the row, deleted_at included, stay writable.
func TestColumnPurgeMarkRefusesOnlyItsColumns(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	m, err := s.CreateMember(ctx, MemberInput{Number: 1, FirstName: "Erika", LastName: "Muster"})
	if err != nil {
		t.Fatal(err)
	}
	markPurged(t, s, "members", map[string]any{"id": m.ID}, "first_name")

	where, args := `id = ?`, []any{m.ID}
	if err := writeRow(s, "members", where, args, row{"first_name": "Neu"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("purged column: %v", err)
	}
	if err := writeRow(s, "members", where, args, row{"last_name": "Neu"}); err != nil {
		t.Errorf("column without mark: %v", err)
	}
	if err := writeRow(s, "members", where, args, row{"deleted_at": "2026-01-02T00:00:00.000Z"}); err != nil {
		t.Errorf("deleted_at without a [\"*\"] mark: %v", err)
	}
	var first, last string
	s.db.QueryRow(`SELECT first_name, last_name FROM members WHERE id = ?`, m.ID).Scan(&first, &last)
	if first != "Erika" || last != "Neu" {
		t.Errorf("member is %s %s", first, last)
	}
}
