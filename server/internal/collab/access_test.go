package collab

import (
	"context"
	"database/sql"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// In local mode (no club set up) every scope is readable and writable.
func TestAccessLocalModeAllowsEverything(t *testing.T) {
	ctx := context.Background()
	n := newNode(t)
	for _, sc := range db.Scopes {
		if !n.svc.CanRead(ctx, sc) || !n.svc.CanWrite(ctx, sc) {
			t.Fatalf("local mode denies scope %s", sc)
		}
	}
}

// When the status cannot be read, the access checks fail closed.
func TestAccessFailsClosedOnStatusError(t *testing.T) {
	ctx := context.Background()
	n := newNode(t)
	if err := n.conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := n.svc.Status(ctx); err == nil {
		t.Fatal("Status on a closed database succeeded")
	}
	for _, sc := range db.Scopes {
		if n.svc.CanRead(ctx, sc) || n.svc.CanWrite(ctx, sc) {
			t.Fatalf("status error allows scope %s", sc)
		}
	}
}

// Without an open database there is no status either, so access is denied.
func TestAccessFailsClosedWithoutDatabase(t *testing.T) {
	ctx := context.Background()
	s := New(func() *sql.DB { return nil }, func() string { return "" })
	for _, sc := range db.Scopes {
		if s.CanRead(ctx, sc) || s.CanWrite(ctx, sc) {
			t.Fatalf("missing database allows scope %s", sc)
		}
	}
}
