package engine

import (
	"context"
	"database/sql"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// A final erasure (purge) of a branch of the ACL the root key decided against
// does not count, and the rebuild brings the values back (ADR 0010, section 2),
// except those of changes that were not sent before the erasure.
// Erasing needs a confirmed action (ADR 0004), so it is not repeated by itself.
// sync_undone_purges names the rows instead: on the device that made it, if it is
// no admin any more or its history lacks the erasure (takeBack), and on the admin
// devices that had applied it (noteUndone).

// UndonePurge is a row whose final erasure did not count: table and key, never
// a value.
type UndonePurge struct {
	Table string
	PK    string // op.EncodePK
	Scope db.Scope
	// Own: the erasure was made on this device.
	Own bool
}

// UndonePurges returns the rows this device had erased on a lost branch and
// that are not erased now. Once the deletion was repeated, a row is no longer
// among them. Left out, but kept in the table, are rows that do not exist here
// (they may still arrive) and those of a scope device self may not read under
// head: nobody could repeat the deletion there.
func UndonePurges(ctx context.Context, conn *sql.DB, head *acl.Version, self string) ([]UndonePurge, error) {
	noted, err := notedPurges(ctx, conn)
	if err != nil {
		return nil, err
	}
	out := []UndonePurge{}
	for _, u := range noted {
		if !head.Perm(self, u.Scope).CanRead() {
			continue
		}
		if ok, err := replica.HasRow(ctx, conn, u.Table, u.PK); err != nil {
			return nil, err
		} else if ok {
			out = append(out, u)
		}
	}
	return out, nil
}

// notedPurges returns the rows of sync_undone_purges that are not erased now.
func notedPurges(ctx context.Context, conn *sql.DB) ([]UndonePurge, error) {
	rows, err := conn.QueryContext(ctx,
		`SELECT u.tbl, u.pk, u.scope, u.own FROM sync_undone_purges u
		 WHERE NOT EXISTS (SELECT 1 FROM sync_field_clock c WHERE c.tbl = u.tbl AND c.pk = u.pk AND c.col = ? AND c.purged = 1)
		 ORDER BY u.tbl, u.pk`, replica.PurgeAll)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UndonePurge
	for rows.Next() {
		var u UndonePurge
		if err := rows.Scan(&u.Table, &u.PK, &u.Scope, &u.Own); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func recordUndone(ctx context.Context, tx *sql.Tx, u UndonePurge) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO sync_undone_purges (tbl, pk, scope, own) VALUES (?, ?, ?, ?)
		 ON CONFLICT (tbl, pk) DO UPDATE SET own = MAX(own, excluded.own)`, u.Table, u.PK, u.Scope, u.Own)
	return err
}

// erasedRows returns the rows of scopes this device holds as erased for good.
func erasedRows(ctx context.Context, tx *sql.Tx, scopes []db.Scope) ([]UndonePurge, error) {
	rows, err := tx.QueryContext(ctx, `SELECT tbl, pk FROM sync_field_clock WHERE col = ? AND purged = 1`, replica.PurgeAll)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UndonePurge
	for rows.Next() {
		var u UndonePurge
		if err := rows.Scan(&u.Table, &u.PK); err != nil {
			return nil, err
		}
		if t, ok := db.SyncedTable(u.Table); ok && slices.Contains(scopes, t.Scope) {
			u.Scope = t.Scope
			out = append(out, u)
		}
	}
	return out, rows.Err()
}

// noteUndone records those of the rows before (erasedRows) that the rebuild in
// tx brought back. Only an admin device does so: only there the deletion can be
// repeated.
func (e *Engine) noteUndone(ctx context.Context, tx *sql.Tx, head *acl.Version, before []UndonePurge, scopes []db.Scope) error {
	if len(before) == 0 || !head.IsAdmin(e.self()) {
		return nil
	}
	after, err := erasedRows(ctx, tx, scopes)
	if err != nil {
		return err
	}
	still := map[[2]string]bool{}
	for _, u := range after {
		still[[2]string{u.Table, u.PK}] = true
	}
	for _, u := range before {
		if still[[2]string{u.Table, u.PK}] {
			continue
		}
		if err := recordUndone(ctx, tx, u); err != nil {
			return err
		}
	}
	return nil
}
