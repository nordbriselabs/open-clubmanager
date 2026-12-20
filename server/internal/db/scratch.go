package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pressly/goose/v3"
)

// scratchDSN names a private in-memory database. It is a constant on
// purpose: a scratch database never has a file path or a URI that names a
// file. The driver strips the query part and runs the pragmas on every new
// connection before any other statement, in lexical order, so temp_store
// comes first and SQLite writes no temporary files for sorts, indexes or
// large transactions.
const scratchDSN = ":memory:?_pragma=temp_store(MEMORY)&_pragma=trusted_schema(0)"

// OpenScratch opens an empty database that lives in memory only, with the
// current schema and foreign key enforcement off (ADR 0004 section 8,
// condition 2). It is used to build states that are compared and thrown
// away; such a state may hold decrypted member and bank data, so the caller
// closes it right after use, also on errors.
//
// The pool holds exactly one connection that is never recycled: every
// connection to ":memory:" is a database of its own.
func OpenScratch(ctx context.Context) (*sql.DB, error) {
	conn, err := sql.Open("sqlite", scratchDSN)
	if err != nil {
		return nil, fmt.Errorf("open scratch database: %w", err)
	}
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(0)
	conn.SetConnMaxIdleTime(0)
	if err := prepareScratch(ctx, conn); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func prepareScratch(ctx context.Context, conn *sql.DB) error {
	migrations, err := migrationSource()
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		return fmt.Errorf("scratch database: init migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("scratch database: apply migrations: %w", err)
	}
	// Migrations switch foreign keys on again (00011); a scratch state must
	// not make any change wait for a referenced row.
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	var temp, fk int
	if err := conn.QueryRowContext(ctx, `PRAGMA temp_store`).Scan(&temp); err != nil {
		return err
	}
	if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		return err
	}
	if temp != 2 || fk != 0 {
		return errors.New("scratch database: temp_store or foreign_keys not set")
	}
	return nil
}
