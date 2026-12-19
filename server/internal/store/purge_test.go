package store

import (
	"context"
	"errors"
	"testing"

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
