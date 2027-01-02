package club

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// ErrLocalData is returned when joining a club while synced tables already
// hold data. A joining device MUST start empty (§17.2, §15.4); the UI offers
// an export or backup and then calls ClearSyncedData.
var ErrLocalData = errors.New("club: synced tables are not empty; export and clear them before joining")

// ErrNotCleared is returned by ClearSyncedData, together with the cause, if it is
// certain that nothing was cleared.
var ErrNotCleared = errors.New("club: local data was not cleared")

// requireEmptySyncedData enforces that a joining device has no synced rows
// and no pending local ops.
func requireEmptySyncedData(ctx context.Context, conn *sql.DB) error {
	tables := []string{"sync_outbox"}
	for _, t := range db.SyncedTables {
		tables = append(tables, t.Name)
	}
	for _, t := range tables {
		var n int
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+t+`)`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			return fmt.Errorf("%w (%s)", ErrLocalData, t)
		}
	}
	return nil
}

// RequireNoLocalData returns ErrLocalData if Join and RecoverNew would, on a
// device whose data is not to be cleared.
func RequireNoLocalData(ctx context.Context, conn *sql.DB) error {
	return requireEmptySyncedData(ctx, conn)
}

const localChangeMark = `SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'sync_outbox'), 0)`

// LocalChangeMark returns a number that grows with every local change of
// synced data: each one goes through the outbox, whose numbers are never used
// again.
func LocalChangeMark(ctx context.Context, conn *sql.DB) (mark int64, err error) {
	err = conn.QueryRowContext(ctx, localChangeMark).Scan(&mark)
	return mark, err
}

// ClearSyncedData deletes all rows of synced tables together with their
// field clocks, detected conflicts, the outbox and the CAMT.053 import keys
// of the deleted transactions, so that the device can
// join a club. The caller must have offered an export or backup first; mark is
// what LocalChangeMark returned before that. If local data was changed since
// then, the backup lacks the change: nothing is cleared and the error is
// ErrLocalData.
//
// Every error before the commit is also an ErrNotCleared. If the commit itself
// fails, it is not known whether the data is still there, and the error is none.
func ClearSyncedData(ctx context.Context, conn *sql.DB, mark int64) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotCleared, err)
	}
	defer tx.Rollback()
	if err := clearSyncedData(ctx, tx, mark); err != nil {
		return fmt.Errorf("%w: %w", ErrNotCleared, err)
	}
	return tx.Commit()
}

func clearSyncedData(ctx context.Context, tx *sql.Tx, mark int64) error {
	var now int64
	if err := tx.QueryRowContext(ctx, localChangeMark).Scan(&now); err != nil {
		return err
	}
	if now != mark {
		return fmt.Errorf("%w (changed since the backup)", ErrLocalData)
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return err
	}
	for _, t := range slices.Backward(db.SyncedTables) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t.Name); err != nil {
			return err
		}
	}
	// finance_import_keys is local but belongs to the finance_transactions
	// deleted above (no foreign key, see migration 00019).
	for _, t := range []string{"sync_field_clock", "sync_conflicts", "sync_outbox",
		"sync_pending", "sync_history", "sync_purge_list", "sync_undone_purges", "sync_erased_changes", "sync_rebuild_marks", "sync_rebuild_pending", "sync_checkpoint_floors", "sync_scopes", "sync_streams", "sync_void_runs", "sync_base_invalid", "sync_snapshot_verdicts", "sync_scope_marks", "sync_pinned_types", "sync_start_floors", "sync_own_snapshots", "sync_uploads", "finance_import_keys"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t); err != nil {
			return err
		}
	}
	return nil
}

// adoptLocalData prepares the data of the creating device for the new club
// (§17.1, §15.4): every non-NULL column of a synced row that has no field
// clock yet gets one at the creation HLC, and the outbox is cleared, because
// the initial snapshot carries the full state.
func adoptLocalData(ctx context.Context, tx *sql.Tx, deviceID string, created hlc.Timestamp) error {
	for _, t := range db.SyncedTables {
		if err := backfillClocks(ctx, tx, t, deviceID, created); err != nil {
			return fmt.Errorf("club: backfill field clocks of %s: %w", t.Name, err)
		}
	}
	// Clocks written before the device identity existed carry no device id
	// ("this device"); from now on they are attributed explicitly.
	if _, err := tx.ExecContext(ctx, `UPDATE sync_field_clock SET device_id = ? WHERE device_id IS NULL`, deviceID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM sync_outbox`)
	return err
}

// initialSnapshots writes the initial snapshot of every scope (§15.4 steps
// 3–4): epoch 1, ACL version 1, an empty streams map, and no stream state, so
// the first segment of every scope has seq 1 and prev null. The files are
// queued for upload in tx.
func initialSnapshots(ctx context.Context, tx *sql.Tx, clubID string, dev *identity.Device, created hlc.Timestamp, scopeKeys map[db.Scope][]byte) error {
	// Marks remembered from a restore (§8.4), the purge list, the copy of a
	// rebuild and issued checkpoints belong to an earlier club.
	for _, t := range []string{"sync_streams", "sync_void_runs", "sync_base_invalid", "sync_snapshot_verdicts", "sync_scope_marks", "sync_pinned_types", "sync_start_floors", "sync_own_snapshots", "sync_scopes", "sync_pending", "sync_history", "sync_uploads", "sync_clock_epochs",
		"sync_restore_marks", "sync_purge_list", "sync_undone_purges", "sync_erased_changes", "sync_rebuild_marks", "sync_rebuild_pending", "sync_checkpoint_floors",
		"sync_issued_checkpoints", "sync_acl_branches", "sync_key_files", "sync_key_recipients", "sync_spare_keys"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t); err != nil {
			return err
		}
	}
	for _, s := range db.Scopes {
		if _, _, err := replica.WriteSnapshot(ctx, tx, replica.SnapshotSpec{
			ClubID: clubID, DeviceID: dev.ID, Sign: dev.Sign, Scope: s,
			Epoch: 1, Key: scopeKeys[s], ACLVersion: 1, HLC: created,
		}); err != nil {
			return fmt.Errorf("club: initial snapshot of %s: %w", s, err)
		}
	}
	return nil
}

func backfillClocks(ctx context.Context, tx *sql.Tx, t db.Table, deviceID string, created hlc.Timestamp) error {
	rows, err := tx.QueryContext(ctx, `SELECT * FROM `+t.Name)
	if err != nil {
		return err
	}
	cols, err := rows.Columns()
	if err != nil {
		rows.Close()
		return err
	}
	type clock struct{ pk, col string }
	var clocks []clock
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			rows.Close()
			return err
		}
		pk := map[string]any{}
		for i, c := range cols {
			if slices.Contains(t.PK, c) {
				pk[c] = op.Normalize(vals[i])
			}
		}
		pkText := op.EncodePK(pk)
		for i, c := range cols {
			// Ops never carry updated_at (§10), so it has no clock.
			if c != "updated_at" && vals[i] != nil {
				clocks = append(clocks, clock{pkText, c})
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range clocks {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_field_clock (tbl, pk, col, hlc, device_id) VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT (tbl, pk, col) DO NOTHING`,
			t.Name, c.pk, c.col, created.String(), deviceID); err != nil {
			return err
		}
	}
	return nil
}
