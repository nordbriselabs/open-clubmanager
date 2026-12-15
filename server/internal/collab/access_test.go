package collab

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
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

// WriteAccess tells "no permission" (false, nil) apart from "status unknown"
// (an error), so that callers can abort instead of going on with less data.
func TestWriteAccessReportsStatusError(t *testing.T) {
	ctx := context.Background()
	n := newNode(t)
	for _, sc := range db.Scopes {
		ok, err := n.svc.WriteAccess(ctx, sc)
		if err != nil || !ok {
			t.Fatalf("local mode scope %s: %v, %v", sc, ok, err)
		}
	}
	if err := n.conn.Close(); err != nil {
		t.Fatal(err)
	}
	ok, err := n.svc.WriteAccess(ctx, db.ScopeMembersBank)
	if err == nil || ok {
		t.Fatalf("status error: WriteAccess = %v, %v; want false and an error", ok, err)
	}
}

// A database error while looking for the club is reported as such, not as
// "no club".
func TestOpenClubReportsDatabaseError(t *testing.T) {
	n := newNode(t)
	if err := n.conn.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := n.svc.Invites(context.Background())
	if err == nil || errors.Is(err, club.ErrNoClub) {
		t.Fatalf("Invites on a closed database = %v, want a database error", err)
	}
}

// Without a club set up, openClub still reports "no club".
func TestOpenClubWithoutClub(t *testing.T) {
	n := newNode(t)
	if _, err := n.svc.Invites(context.Background()); !errors.Is(err, club.ErrNoClub) {
		t.Fatalf("Invites without club = %v, want ErrNoClub", err)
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
