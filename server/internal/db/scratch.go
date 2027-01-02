package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"

	"github.com/pressly/goose/v3"
)

// scratchDSN names a private in-memory database. It is a constant on
// purpose: a scratch database never has a file path or a URI that names a
// file. The driver strips the query part and runs the pragmas on every new
// connection before any other statement, in lexical order, so temp_store
// comes first and SQLite writes no temporary files for sorts, indexes or
// large transactions.
const scratchDSN = ":memory:?_pragma=temp_store(MEMORY)&_pragma=trusted_schema(0)"

// scratchSchema is the template of all scratch databases of this process.
var scratchSchema scratchTemplate

// OpenScratch opens an empty database that lives in memory only, with the
// current schema and foreign key enforcement off (ADR 0004 section 8,
// condition 2). It is used to build states that are compared and thrown
// away; such a state may hold decrypted member and bank data, so the caller
// closes it right after use, also on errors.
//
// The migrations run only once per process: each scratch database is a copy
// of one template, made in memory (scratchTemplate).
//
// The pool holds exactly one connection that is never recycled: every
// connection to ":memory:" is a database of its own.
func OpenScratch(ctx context.Context) (*sql.DB, error) {
	conn, err := newScratchConn()
	if err != nil {
		return nil, err
	}
	if err := prepareScratch(ctx, conn); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// newScratchConn opens an in-memory database without any table.
func newScratchConn() (*sql.DB, error) {
	conn, err := sql.Open("sqlite", scratchDSN)
	if err != nil {
		return nil, fmt.Errorf("open scratch database: %w", err)
	}
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(0)
	conn.SetConnMaxIdleTime(0)
	return conn, nil
}

func prepareScratch(ctx context.Context, conn *sql.DB) error {
	if err := scratchSchema.load(ctx, conn); err != nil {
		return err
	}
	// A scratch state must not make any change wait for a referenced row.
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

// migrateScratch runs all migrations in conn.
func migrateScratch(ctx context.Context, conn *sql.DB) error {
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
	return nil
}

// serializer is the part of the SQLite driver connection that copies a whole
// database from and to memory (sqlite3_serialize, sqlite3_deserialize).
type serializer interface {
	Serialize() ([]byte, error)
	Deserialize([]byte) error
}

func withSerializer(ctx context.Context, conn *sql.DB, f func(serializer) error) error {
	c, err := conn.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Raw(func(dc any) error {
		s, ok := dc.(serializer)
		if !ok {
			return errors.New("the driver cannot copy a database in memory")
		}
		return f(s)
	})
}

// scratchTemplate is the content of a migrated database before anything was
// written to it. It is made in a scratch database of its own at the first
// use, is kept in memory and never changes: it holds only what the migrations
// create, never data of a comparison.
type scratchTemplate struct {
	mu  sync.Mutex
	raw []byte
}

// get returns the template, which the caller must not change. An error is not
// kept: the next call makes the template again.
func (s *scratchTemplate) get(ctx context.Context) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.raw != nil {
		return s.raw, nil
	}
	conn, err := newScratchConn()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := migrateScratch(ctx, conn); err != nil {
		return nil, err
	}
	var raw []byte
	err = withSerializer(ctx, conn, func(c serializer) (err error) {
		raw, err = c.Serialize()
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("scratch database: copy the schema: %w", err)
	}
	if len(raw) == 0 {
		return nil, errors.New("scratch database: the copy of the schema is empty")
	}
	s.raw = raw
	return raw, nil
}

// load makes conn, an empty database, a copy of the template. The driver
// copies raw into memory of SQLite, which belongs to this one database and is
// freed when it is closed.
func (s *scratchTemplate) load(ctx context.Context, conn *sql.DB) error {
	raw, err := s.get(ctx)
	if err != nil {
		return err
	}
	if err := withSerializer(ctx, conn, func(c serializer) error { return c.Deserialize(raw) }); err != nil {
		return fmt.Errorf("scratch database: load the schema: %w", err)
	}
	return nil
}
