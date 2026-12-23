package club

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// CarryOverSwitched prepares the database the person chose instead of the one
// in use so far (conn, not yet in use; docs/sync-protocol.md §8.4). prev is the
// sync state of the database in use so far, or nil if none was open.
//
// If both hold the same club with the same device, the chosen one is an older
// or newer copy, and the rules of a restore apply (CarryOverSyncState): its
// marks are raised, or its sync is blocked and the reason returned. A database
// that remembers marks counts as holding the club they belong to. In every
// other case the two have nothing to do with each other: nothing is blocked,
// and nothing of the one gets into the other.
//
// Either way every scope of a club in the chosen database counts as unread
// (§17.4): it may be old even if nothing shows that here. A database without a
// club is not changed. It all happens in one transaction that is on disk when
// this returns; on an error nothing is changed.
func CarryOverSwitched(ctx context.Context, conn *sql.DB, prev *PreviousSyncState) (string, error) {
	var reason string
	err := db.DurableTx(ctx, conn, func(tx *sql.Tx) error {
		chosen, _, err := readMarks(ctx, tx)
		if err != nil || chosen == nil {
			return err
		}
		if prev == nil || !sameDevice(prev.own, chosen) && !sameDevice(prev.Trusted, chosen) {
			return markAllUnread(ctx, tx)
		}
		if reason, err = carryOver(ctx, tx, prev); err != nil {
			return err
		}
		// The database in use so far was blocked itself and remembers the
		// marks of another club: they do not belong here.
		if reason != "" && prev.Trusted != nil && !sameClub(prev.Trusted, chosen) {
			return remember(ctx, tx, nil)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return reason, nil
}

func sameClub(a, b *RestoreMarks) bool {
	return a.ClubID == b.ClubID && a.RootSignPub == b.RootSignPub
}

func sameDevice(a, b *RestoreMarks) bool {
	return a != nil && sameClub(a, b) && a.DeviceID != "" && a.DeviceID == b.DeviceID
}

// markAllUnread records that this device does not know whether it has read what
// the other devices wrote, in any scope (§17.4).
func markAllUnread(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `UPDATE sync_scopes SET unread = 1 WHERE unread = 0`); err != nil {
		return fmt.Errorf("club: mark scopes as unread: %w", err)
	}
	return nil
}
