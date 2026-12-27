package club

import (
	"context"
	"database/sql"
	"errors"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file lets a device go on with a recovery that stopped halfway (§17.5):
// RecoverNew stores the club before it writes to the folder, and whoever
// called it records the storage location only once everything worked. What is
// in between is no membership yet, but the access list may name the device.

var (
	// ErrRecoveryPending is returned while RecoverNew was started on this
	// device but did not end: only RecoverNew, with the kit and the same club,
	// goes on.
	ErrRecoveryPending = errors.New("club: a recovery with the recovery kit was interrupted on this device; start it again")
	// ErrOtherClub is returned when an interrupted recovery is continued with
	// the folder of another club. Nothing was changed.
	ErrOtherClub = errors.New("club: the folder does not belong to the club whose recovery was interrupted")
)

// recoveryPending selects a club whose recovery did not end. No storage
// location was ever recorded for it, so it was never in use: a membership
// keeps its location, whether the folder can be reached or not. A device that
// joins has an invite and the duty to pin a checkpoint. One that created the
// club has the snapshots its scopes start from, and one with streams has
// written or read data.
const recoveryPending = `SELECT EXISTS (SELECT 1 FROM sync_club WHERE id = 1 AND transport = '{}'
	AND join_invite_id IS NULL AND checkpoint_required = 0)
	AND NOT EXISTS (SELECT 1 FROM sync_scopes) AND NOT EXISTS (SELECT 1 FROM sync_streams)`

// RecoveryPending reports whether RecoverNew was started on this device but
// neither ended nor was undone.
func RecoveryPending(ctx context.Context, conn *sql.DB) (pending bool, err error) {
	err = conn.QueryRowContext(ctx, recoveryPending).Scan(&pending)
	return pending, err
}

// openInterrupted opens the club of an interrupted recovery with the folder
// tr, which has to hold the same club. It changes nothing.
func openInterrupted(ctx context.Context, conn *sql.DB, dev *identity.Device, tr transport.Transport) (*Club, error) {
	c, err := Open(ctx, conn, dev, tr)
	if err != nil {
		return nil, err
	}
	if c.blocked != "" {
		return nil, ErrSyncBlocked
	}
	g, _, _, err := fetchGenesis(ctx, tr)
	if err != nil {
		return nil, err
	}
	if g.Matches(c.genesis.ClubID, c.genesis.RootSignPub) != nil || g.RootAgeRecipient != c.genesis.RootAgeRecipient {
		return nil, ErrOtherClub
	}
	return c, nil
}

// PreviewInterrupted is PreviewRecovery for a device with an interrupted
// recovery. The versions this device remembers from it count as well.
func PreviewInterrupted(ctx context.Context, conn *sql.DB, tr transport.Transport, kitText string) (*RecoveryState, error) {
	c, err := openInterrupted(ctx, conn, nil, tr)
	if err != nil {
		return nil, err
	}
	return c.PreviewRecovery(ctx, kitText)
}

// CheckInterrupted is CheckRecovery for a device with an interrupted recovery.
func CheckInterrupted(ctx context.Context, conn *sql.DB, tr transport.Transport, kitText, branch string, opts ...RecoverOption) error {
	c, err := openInterrupted(ctx, conn, nil, tr)
	if err != nil {
		return err
	}
	kit, err := c.openKit(kitText)
	if err != nil {
		return err
	}
	defer kit.Wipe()
	s, err := c.resolve(ctx, nil)
	if err != nil {
		return err
	}
	return c.checkRecovery(s, kit, branch, opts)
}

// newClubTables hold what RecoverNew stores until it ends.
var newClubTables = []string{"sync_acl", "sync_acl_branches", "sync_keys", "sync_key_drafts", "sync_key_files", "sync_key_recipients", "sync_spare_keys", "sync_club"}

// forgetNew removes what RecoverNew stored before its first ACL version was
// signed. Later it must not be used: a draft can be the only copy of a key.
func (c *Club) forgetNew(ctx context.Context) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range newClubTables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ForgetInterruptedInCopy removes an interrupted recovery from the copy of
// this database at path, so that restoring it gives the data back on a device
// without a club. The database behind conn stays as it is.
func ForgetInterruptedInCopy(ctx context.Context, conn *sql.DB, path string) error {
	return forgetInCopy(ctx, conn, path, newClubTables)
}

// forgetInCopy empties tables in the copy of this database at path.
func forgetInCopy(ctx context.Context, conn *sql.DB, path string, tables []string) (err error) {
	one, err := conn.Conn(ctx)
	if err != nil {
		return err
	}
	defer one.Close()
	if _, err := one.ExecContext(ctx, `ATTACH DATABASE ? AS interrupted_copy`, path); err != nil {
		return err
	}
	defer func() {
		_, derr := one.ExecContext(context.WithoutCancel(ctx), `DETACH DATABASE interrupted_copy`)
		err = errors.Join(err, derr)
	}()
	tx, err := one.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range tables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM interrupted_copy.`+t); err != nil {
			return err
		}
	}
	return tx.Commit()
}
