package engine

import (
	"cmp"
	"context"
	"database/sql"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// A final erasure (purge) of a branch of the ACL the root key decided against, or
// behind the cutoff of a device revoked since, does not count, and the rebuild
// brings the values back (ADR 0010, section 2), except those of changes that were
// not sent before the erasure.
// Erasing needs a confirmed action (ADR 0004), so it is not repeated by itself.
// sync_undone_purges names the rows instead: on the device that made it, if it was
// no admin at some time since or its history lacks the erasure (takeBack), and on the admin
// devices that had applied it (noteUndone). It also names the rows of erasures this
// device had not sent when it lost the right to (unsentpurge.go).
//
// An own erasure is noted with its HLC. Once noted it is never sent, also on an admin
// device: a backup may bring it back in the history (takeBack) or in the outbox
// (readMarkedOutbox). A later erasure of the same row has another HLC and is sent. An
// entry from before migration 60 has none. It stands for each own erasure of the row
// that comes back from a void segment (ownNotes.covers) or with the outbox of a backup
// (club.CarryOverSyncState), but not for one confirmed later.
//
// The note of an own erasure also tells whether one of this device's segments held it.
// If none did, the values it took from changes that were not sent stay lost, for good
// (sync_erased_changes, unsentpurge.go).

// UndonePurge is a row whose final erasure did not count, or was not sent and never
// will be: table and key, never a value.
type UndonePurge struct {
	Table string
	PK    string // op.EncodePK
	Scope db.Scope
	// Own: the erasure was made on this device.
	Own bool
}

// UndonePurges returns the rows this device held as erased by a purge that does
// not count any more and that are not erased now, and those with an erasure in the
// outbox that is never sent, also while it is still applied here. Once the deletion
// was repeated, a row is no longer among them. Left out, but kept in the table, are
// rows that do not exist here (they may still arrive) and those of a scope device
// self may not read under the head of chain: nobody could repeat the deletion there.
func UndonePurges(ctx context.Context, conn *sql.DB, chain []*acl.Version, self string) ([]UndonePurge, error) {
	noted, err := notedPurges(ctx, conn)
	if err != nil {
		return nil, err
	}
	// The status is asked for often, and the outbox may be large.
	var waiting bool
	if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_outbox
		WHERE CASE WHEN json_valid(op) THEN json_extract(op, '$.purge') IS NOT NULL END)`).Scan(&waiting); err != nil {
		return nil, err
	}
	var outbox []outboxEntry
	if waiting {
		if outbox, err = readMarkedOutbox(ctx, conn, chain, self); err != nil {
			return nil, err
		}
	}
	for _, en := range outbox {
		if !en.spent {
			continue
		}
		u := UndonePurge{Table: en.op.T, PK: op.EncodePK(en.op.PK), Scope: en.scope, Own: true}
		noted = slices.DeleteFunc(noted, func(n UndonePurge) bool { return n.Table == u.Table && n.PK == u.PK })
		noted = append(noted, u)
	}
	slices.SortFunc(noted, func(a, b UndonePurge) int {
		return cmp.Or(cmp.Compare(a.Table, b.Table), cmp.Compare(a.PK, b.PK))
	})
	head := chain[len(chain)-1]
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

// notedPurges returns the rows of sync_undone_purges that are not erased now, each
// once, however many of its erasures are noted.
func notedPurges(ctx context.Context, conn *sql.DB) ([]UndonePurge, error) {
	rows, err := conn.QueryContext(ctx,
		`SELECT u.tbl, u.pk, MIN(u.scope), MAX(u.own) FROM sync_undone_purges u
		 WHERE NOT EXISTS (SELECT 1 FROM sync_field_clock c WHERE c.tbl = u.tbl AND c.pk = u.pk AND c.col = ? AND c.purged = 1)
		 GROUP BY u.tbl, u.pk ORDER BY u.tbl, u.pk`, replica.PurgeAll)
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

// recordUndone notes the row u of an erasure that does not count and that was not made
// here as far as is known.
func recordUndone(ctx context.Context, tx *sql.Tx, u UndonePurge) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sync_undone_purges (tbl, pk, scope) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, u.Table, u.PK, u.Scope)
	return err
}

// recordOwnUndone notes this device's own final erasure purge of scope s, which is
// never sent from now on. sent tells whether one of its segments holds it. An older note
// that does not tell keeps that open unless one does.
func recordOwnUndone(ctx context.Context, tx *sql.Tx, s db.Scope, purge op.Op, sent bool) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO sync_undone_purges (tbl, pk, hlc, scope, own, sent) VALUES (?, ?, ?, ?, 1, ?)
		 ON CONFLICT (tbl, pk, hlc) DO UPDATE SET own = 1, sent = CASE excluded.sent WHEN 1 THEN 1 ELSE sent END`,
		purge.T, op.EncodePK(purge.PK), purge.HLC, s, sent)
	return err
}

// ownNotes are the own erasures in sync_undone_purges, by table, key and HLC. That is
// "" if it is not known which one it was. The value is the column sent.
type ownNotes map[[3]string]sql.NullBool

func readOwnNotes(ctx context.Context, q rowsQuerier) (ownNotes, error) {
	rows, err := q.QueryContext(ctx, `SELECT tbl, pk, hlc, sent FROM sync_undone_purges WHERE own = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := ownNotes{}
	for rows.Next() {
		var k [3]string
		var sent sql.NullBool
		if err := rows.Scan(&k[0], &k[1], &k[2], &sent); err != nil {
			return nil, err
		}
		out[k] = sent
	}
	return out, rows.Err()
}

// names reports whether the final erasure purge itself is noted.
func (n ownNotes) names(purge op.Op) bool {
	_, ok := n[[3]string{purge.T, op.EncodePK(purge.PK), purge.HLC}]
	return ok
}

// sent returns what the note of purge tells of whether it was in a segment.
func (n ownNotes) sent(purge op.Op) sql.NullBool {
	return n[[3]string{purge.T, op.EncodePK(purge.PK), purge.HLC}]
}

// covers reports whether purge, which was in a void segment, is noted or may be: a
// note may not tell which erasure of the row it was.
func (n ownNotes) covers(purge op.Op) bool {
	_, ok := n[[3]string{purge.T, op.EncodePK(purge.PK), ""}]
	return ok || n.names(purge)
}

// undoneOwn reports whether the row of o is noted as one this device erased for
// good itself, and that erasure was undone, by a note that does not tell whether it was
// sent (from before migration 61). With the others sync_erased_changes tells.
func undoneOwn(ctx context.Context, tx *sql.Tx, o op.Op) (bool, error) {
	var found bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_undone_purges WHERE tbl = ? AND pk = ? AND own = 1 AND sent IS NULL)`,
		o.T, op.EncodePK(o.PK)).Scan(&found)
	return found, err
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
