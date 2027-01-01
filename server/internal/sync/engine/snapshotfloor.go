package engine

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// Once a device has written the snapshot it owed after reading own segments back
// (owedSnapshot), its older ones of the scope may lack the changes read back. They
// stay in the folder as valid files. So the device remembers the HLC of the
// corrected one (sync_streams.snapshot_floor, migration 66) and passes over its own
// snapshots from before it, whatever happens to the corrected one: it may vanish
// from the folder, become invalid or not be checkable any more (§8.4, "Corrected
// snapshot"). Snapshots of other devices are judged as before.

// snapshotFloor returns the HLC from which on this device's own snapshots of scope
// s count, or "" when all of them do. The string order of HLCs is their order.
func (e *Engine) snapshotFloor(ctx context.Context, q rowQuerier, s db.Scope) (string, error) {
	var floor string
	err := q.QueryRowContext(ctx, `SELECT snapshot_floor FROM sync_streams WHERE device_id = ? AND scope = ?`, e.self(), s).Scan(&floor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return floor, err
}

// superseded reports whether en is a snapshot of this device from before floor.
func (e *Engine) superseded(en layout.Entry, floor string) bool {
	return en.DeviceID == e.self() && en.HLC < floor
}

// supersededPath is superseded for the snapshot of scope s at path, with the floor
// as stored.
func (e *Engine) supersededPath(ctx context.Context, s db.Scope, path string) (bool, error) {
	en, ok := layout.Parse(path)
	if !ok || en.Kind != layout.KindSnapshot {
		return false, nil
	}
	floor, err := e.snapshotFloor(ctx, e.DB, s)
	return err == nil && e.superseded(en, floor), err
}

// raiseClockTo lets the device clock continue after at in tx, so that the next
// snapshot is not itself one from before it. The clock is behind a snapshotFloor only
// if the database was changed by other means: a restore keeps the higher of both
// clocks. It may be behind the snapshot of another device that an approval replaces.
func raiseClockTo(ctx context.Context, tx *sql.Tx, at string) error {
	_, err := tx.ExecContext(ctx, `UPDATE sync_device SET hlc = ?1 WHERE id = 1 AND hlc < ?1`, at)
	return err
}

// nextSnapshotHLC returns the HLC a snapshot of scope s written now would get at
// least (raiseClockTo, tick), without moving the clock.
func (e *Engine) nextSnapshotHLC(ctx context.Context, s db.Scope) (string, error) {
	var clock string
	if err := e.DB.QueryRowContext(ctx, `SELECT hlc FROM sync_device WHERE id = 1`).Scan(&clock); err != nil {
		return "", err
	}
	floor, err := e.snapshotFloor(ctx, e.DB, s)
	if err != nil {
		return "", err
	}
	last, err := hlc.Parse(max(clock, floor))
	if err != nil {
		return "", err
	}
	return hlc.NewWithSource(last, e.Now, time.Sleep).Now().String(), nil
}
