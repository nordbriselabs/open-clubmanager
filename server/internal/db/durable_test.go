package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// DurableTx flushes at the commit, leaves nothing behind on an error, and
// gives the connection back with the settings of Open.
func TestDurableTx(t *testing.T) {
	ctx := context.Background()
	conn, err := Open(ctx, filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	level := func(q RowQuerier) (n int) {
		t.Helper()
		if err := q.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := level(conn)
	add := func(name string, result error) func(*sql.Tx) error {
		return func(tx *sql.Tx) error {
			if n := level(tx); n != 2 {
				t.Errorf("synchronous is %d in the transaction, want 2 (FULL)", n)
			}
			if _, err := tx.Exec(`INSERT INTO users (id, email, password) VALUES (?, ?, 'x')`, name, name); err != nil {
				return err
			}
			return result
		}
	}
	broken := errors.New("broken")
	if err := DurableTx(ctx, conn, add("a", broken)); !errors.Is(err, broken) {
		t.Errorf("error of the function: %v", err)
	}
	if err := DurableTx(ctx, conn, add("b", nil)); err != nil {
		t.Fatal(err)
	}
	var names string
	if err := conn.QueryRow(`SELECT group_concat(id) FROM users`).Scan(&names); err != nil || names != "b" {
		t.Errorf("users %q, %v, want only b", names, err)
	}
	if n := level(conn); n != before {
		t.Errorf("synchronous is %d afterwards, want %d", n, before)
	}
}

func TestSameFile(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if !SameFile(a, a) || SameFile(a, b) || SameFile(a, filepath.Join(dir, "missing")) || SameFile(filepath.Join(dir, "missing"), a) {
		t.Error("wrong answer for plain paths")
	}
	link := filepath.Join(dir, "hard")
	if err := os.Link(a, link); err != nil {
		t.Fatal(err)
	}
	if !SameFile(a, link) {
		t.Error("a hard link counts as another file")
	}
}
