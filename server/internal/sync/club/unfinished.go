package club

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file gives up a club whose creation stopped halfway (§17.1): Create
// stores the club before the first snapshots are in the folder, and whoever
// called it records the storage location only once everything worked. The
// recovery kit of such a club was never shown and is stored nowhere, so the club
// is not finished but undone, and a new one is created from the same data.

var (
	// ErrCreationPending is returned while creating a club was started on this
	// device but did not end: UndoCreate has to undo it first. The device has a
	// club all the same, so it is an ErrAlreadyInClub as well.
	ErrCreationPending = fmt.Errorf("club: creating a club was interrupted on this device; undo it first (%w)", ErrAlreadyInClub)
	// ErrUnfinishedClubInUse is returned when the folder of an interrupted
	// creation holds files Create does not write. Nothing was changed.
	ErrUnfinishedClubInUse = errors.New("club: another device has already used the club whose creation was interrupted")
)

// creationPending selects a club whose creation did not end. No storage
// location was ever recorded for it (see recoveryPending for why that means it
// was never in use). It differs from an interrupted recovery by the snapshots
// its scopes start from, which this device wrote for epoch 1. Anything a club in
// use can have rules it out, and so does a restored database whose sync state
// could not be checked: when in doubt the club stays.
const creationPending = `SELECT EXISTS (SELECT 1 FROM sync_club c, sync_device d WHERE c.id = 1 AND d.id = 1 AND d.device_id IS NOT NULL
		AND c.transport = '{}' AND c.join_invite_id IS NULL AND c.checkpoint_required = 0 AND c.restore_blocked IS NULL
		AND c.status IN ('joining', 'member') AND c.acl_version <= 1
		AND NOT EXISTS (SELECT 1 FROM sync_scopes s WHERE s.snapshot NOT LIKE 'snapshots/' || s.scope || '/1/%-' || d.device_id || '.snap'))
	AND EXISTS (SELECT 1 FROM sync_scopes) AND NOT EXISTS (SELECT 1 FROM sync_streams)
	AND NOT EXISTS (SELECT 1 FROM sync_acl WHERE version > 1) AND NOT EXISTS (SELECT 1 FROM sync_acl_branches)
	AND NOT EXISTS (SELECT 1 FROM sync_invites) AND NOT EXISTS (SELECT 1 FROM sync_join_pins)
	AND NOT EXISTS (SELECT 1 FROM sync_issued_checkpoints)`

// CreationPending reports whether Create was started on this device but
// neither ended nor was undone.
func CreationPending(ctx context.Context, conn *sql.DB) (pending bool, err error) {
	err = conn.QueryRowContext(ctx, creationPending).Scan(&pending)
	return pending, err
}

// RequireNothingPending returns ErrRecoveryPending or ErrCreationPending while a
// recovery or the creation of a club is interrupted on this device.
func RequireNothingPending(ctx context.Context, conn *sql.DB) error {
	if pending, err := RecoveryPending(ctx, conn); err != nil {
		return err
	} else if pending {
		return ErrRecoveryPending
	}
	if pending, err := CreationPending(ctx, conn); err != nil {
		return err
	} else if pending {
		return ErrCreationPending
	}
	return nil
}

// noteUnfinished remembers that this device begins to create the club in folder.
func noteUnfinished(ctx context.Context, conn *sql.DB, clubID, folder string) error {
	_, err := conn.ExecContext(ctx, `INSERT INTO sync_unfinished_clubs (club_id, folder) VALUES (?, ?)`, clubID, folder)
	return err
}

// UnfinishedFolder returns the folder of the club this device has, if creating
// it did not end, or "" if the folder is not known.
func UnfinishedFolder(ctx context.Context, conn *sql.DB) (folder string, err error) {
	err = conn.QueryRowContext(ctx,
		`SELECT u.folder FROM sync_unfinished_clubs u JOIN sync_club c ON c.club_id = u.club_id WHERE c.id = 1`).Scan(&folder)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return folder, err
}

// LeftUnfinished reports whether this device began to create the club clubID,
// or, with "", a club in folder, and did not finish it.
func LeftUnfinished(ctx context.Context, conn *sql.DB, clubID, folder string) (left bool, err error) {
	if clubID != "" {
		err = conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_unfinished_clubs WHERE club_id = ?)`, clubID).Scan(&left)
	} else {
		err = conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_unfinished_clubs WHERE folder = ?)`, folder).Scan(&left)
	}
	return left, err
}

// CheckUnfinished returns ErrUnfinishedClubInUse if the folder tr of an
// interrupted creation holds a file of the club that Create does not write: a
// request, an invite, a further access list, or anything of another device. Names
// that are none of the protocol are ignored, and so is a folder that holds
// another club. It changes nothing.
func CheckUnfinished(ctx context.Context, conn *sql.DB, tr transport.Transport) error {
	var clubID, deviceID string
	if err := conn.QueryRowContext(ctx, `SELECT c.club_id, d.device_id FROM sync_club c, sync_device d WHERE c.id = 1 AND d.id = 1`).
		Scan(&clubID, &deviceID); err != nil {
		return err
	}
	raw, err := tr.Get(ctx, layout.Genesis)
	if err != nil && !errors.Is(err, transport.ErrNotExist) {
		return unreadable(err)
	}
	if err == nil {
		sig, err := tr.Get(ctx, layout.GenesisSig)
		if err != nil && !errors.Is(err, transport.ErrNotExist) {
			return unreadable(err)
		}
		if g, err := acl.ParseGenesis(raw, sig); err == nil && g.ClubID != clubID {
			return nil
		}
	}
	files, err := tr.List(ctx, "")
	if err != nil {
		return unreadable(err)
	}
	first := "" // the hash of the only access list
	for _, f := range files {
		e, ok := layout.Parse(f.Path)
		if !ok {
			continue
		}
		switch e.Kind {
		case layout.KindGenesis, layout.KindGenesisSig:
			continue
		case layout.KindACL, layout.KindACLSig:
			if e.Version == 1 && (first == "" || first == e.HashPrefix) {
				first = e.HashPrefix
				continue
			}
		case layout.KindKey:
			if e.Epoch == 1 && (e.Recipient == deviceID || e.Recipient == layout.RootRecipient) {
				continue
			}
		case layout.KindSnapshot:
			if e.Epoch == 1 && e.DeviceID == deviceID {
				continue
			}
		}
		return fmt.Errorf("%w: %s", ErrUnfinishedClubInUse, f.Path)
	}
	return nil
}

// unfinishedTables hold what Create stores about the club. Neither club data
// nor its field clocks, nor the changes made since, are among them: the next
// identity takes over the clocks (identity.Replace), and the next Create writes
// its snapshots from the tables.
var unfinishedTables = append([]string{"sync_scopes", "sync_uploads", "sync_own_snapshots"}, newClubTables...)

// UndoCreate removes the local state of a club whose creation did not end, in
// one transaction. It deletes no club data and does not touch the folder. The
// caller has checked the folder (CheckUnfinished) and written a backup. Any
// other club stays, with ErrAlreadyInClub.
func UndoCreate(ctx context.Context, conn *sql.DB) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var pending bool
	if err := tx.QueryRowContext(ctx, creationPending).Scan(&pending); err != nil {
		return err
	}
	if !pending {
		return ErrAlreadyInClub
	}
	// Devices that got stuck before the table existed have no note yet.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_unfinished_clubs (club_id) SELECT club_id FROM sync_club WHERE true ON CONFLICT (club_id) DO NOTHING`); err != nil {
		return err
	}
	for _, t := range unfinishedTables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ForgetUnfinishedInCopy removes an interrupted creation from the copy of this
// database at path, so that restoring it gives the data back on a device
// without a club.
func ForgetUnfinishedInCopy(ctx context.Context, conn *sql.DB, path string) error {
	return forgetInCopy(ctx, conn, path, unfinishedTables)
}
