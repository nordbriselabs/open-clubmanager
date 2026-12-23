package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
)

// RowQuerier is a database or one connection to it.
type RowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// DurableTx runs fn in one transaction on conn, a database opened by Open, and
// commits it so that it is on disk when DurableTx returns nil. A commit alone
// does not promise that: Open sets synchronous(NORMAL), with which a power loss
// can undo the last commits. With synchronous(FULL) SQLite flushes the WAL at
// the commit; fullfsync makes that reach the disk on macOS and does nothing
// elsewhere. On an error nothing of fn is in the database.
func DurableTx(ctx context.Context, conn *sql.DB, fn func(*sql.Tx) error) error {
	c, err := conn.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	// The settings belong to the connection. Put back what Open set; if that
	// fails, later commits are only slower.
	defer func() {
		cctx := context.WithoutCancel(ctx)
		_, _ = c.ExecContext(cctx, `PRAGMA synchronous = NORMAL`)
		_, _ = c.ExecContext(cctx, `PRAGMA fullfsync = 0`)
	}()
	for _, stmt := range []string{`PRAGMA fullfsync = 1`, `PRAGMA synchronous = FULL`} {
		if _, err := c.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("%s: %w", stmt, err)
		}
	}
	var level int
	if err := c.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&level); err != nil {
		return err
	}
	if level != 2 {
		return fmt.Errorf("synchronous is %d, want 2 (FULL)", level)
	}
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// MainFile returns the path of the file conn has open, as SQLite resolved it:
// absolute and, except on Windows, without symbolic links.
func MainFile(ctx context.Context, conn RowQuerier) (string, error) {
	var path string
	if err := conn.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		return "", fmt.Errorf("read the path of the open database: %w", err)
	}
	return path, nil
}

// SameFile reports whether both paths lead to the same existing file, also
// through a symbolic or hard link or in another spelling.
func SameFile(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	return err == nil && os.SameFile(ia, ib)
}
