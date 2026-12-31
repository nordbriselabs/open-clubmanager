// Package dbtest gives tests new databases quickly. It is for tests only.
package dbtest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// migrated is the file of a new database that db.Open created and migrated,
// before anything was written to it.
var migrated = sync.OnceValues(func() (raw []byte, err error) {
	dir, err := os.MkdirTemp("", "dbtest")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	path := filepath.Join(dir, "club.db")
	conn, err := db.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	// Closing the only connection writes the WAL into the file.
	if err := conn.Close(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the WAL of the new database is left: %v", err)
	}
	return os.ReadFile(path)
})

// Open creates a new database at path, where no file may be yet, and opens it
// with db.Open. The result is the same as with db.Open alone, but the
// migrations run only once per test binary: they take most of the time of a
// test that needs just an empty database. Tests of creating, migrating or
// backing up a database use db.Open.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	raw, err := migrated()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	_, err = f.Write(raw)
	if err := errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	return db.Open(ctx, path)
}
