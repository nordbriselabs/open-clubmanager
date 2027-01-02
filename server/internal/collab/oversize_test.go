package collab

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// Setting up a club from a database with an area that is too large for a snapshot ends
// with an error that names it. There is no club then, and the data is as before (#533).
func TestCreateFromOversizedDatabase(t *testing.T) {
	shared := t.TempDir()
	n := newNode(t)
	n.member(t, 1, "Erika")
	long := strings.Repeat("a", segment.MaxPlaintext+1)
	if _, err := store.New(n.conn).CreateTransaction(context.Background(), store.TransactionInput{Date: time.Now(), Description: "Fee", Amount: 1, Type: "income", Notes: &long}); err != nil {
		t.Fatal(err)
	}
	before := n.synced(t)
	_, err := n.create(shared)
	var large *replica.SnapshotTooLargeError
	if !errors.As(err, &large) || large.Scope != db.ScopeFinance {
		t.Fatalf("create: %v", err)
	}
	if st := n.status(t); st.Mode != "local" {
		t.Errorf("mode %s", st.Mode)
	}
	mustEqual(t, "data", n.synced(t), before)
	for _, table := range []string{"sync_club", "sync_scopes", "sync_uploads"} {
		var rows int
		if err := n.conn.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&rows); err != nil || rows != 0 {
			t.Errorf("%d rows in %s, %v", rows, table, err)
		}
	}
	if _, err := n.conn.Exec(`UPDATE finance_transactions SET notes = NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := n.create(shared); err != nil {
		t.Errorf("create with less data: %v", err)
	}
}

// The status names an area whose snapshot was passed over, also before the first sync
// after a start. It is no error.
func TestStatusNamesSkippedSnapshots(t *testing.T) {
	a := newNode(t)
	if _, err := a.newClub(context.Background(), t.TempDir(), "Club", "A", "PC", "secret"); err != nil {
		t.Fatal(err)
	}
	if st := a.status(t); len(st.SkippedSnapshots) != 0 {
		t.Fatalf("skipped %+v", st.SkippedSnapshots)
	}
	if _, err := a.conn.Exec(`UPDATE sync_scopes SET oversize_at = '2026-01-01T00:00:00Z' WHERE scope = 'finance'`); err != nil {
		t.Fatal(err)
	}
	if st := a.status(t); !slices.Equal(st.SkippedSnapshots, []engine.SkippedSnapshot{{Scope: db.ScopeFinance, Reason: "too_large"}}) || st.LastError != "" {
		t.Errorf("skipped %+v, last error %q", st.SkippedSnapshots, st.LastError)
	}
}
