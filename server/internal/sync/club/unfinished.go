package club

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file takes a new club into use, or gives it up (§17.1). Create stores the
// club, but not its storage location: ConfirmCreate does, once the person has
// confirmed that they keep the recovery kit. Until then the club is not in use.
// The kit is stored nowhere, so a club that is not confirmed, because Create
// stopped halfway or the kit is no longer shown, is not finished but undone, and a
// new one is created from the same data.

var (
	// ErrCreationPending is returned while a club was created on this device but
	// not confirmed: UndoCreate has to undo it first, if ConfirmCreate is not
	// possible. The device has a club all the same, so it is an ErrAlreadyInClub
	// as well.
	ErrCreationPending = fmt.Errorf("club: creating a club did not end on this device; undo it first (%w)", ErrAlreadyInClub)
	// ErrOtherCreation is returned by ConfirmCreate if this device has another
	// club than the one to confirm. Nothing was changed.
	ErrOtherCreation = errors.New("club: this device has another club than the one to confirm")
	// ErrUnfinishedClubInUse is returned when the folder of an interrupted
	// creation holds files Create does not write. Nothing was changed.
	ErrUnfinishedClubInUse = errors.New("club: another device has already used the club whose creation was interrupted")
	// ErrUnfinishedUnchecked is returned when it cannot be told whether another
	// device has used the club: its folder is not known, cannot be read or does
	// not hold the club any more. Nothing was changed.
	ErrUnfinishedUnchecked = errors.New("club: the folder of the interrupted creation cannot be checked")
	// ErrNotUndone is returned by UndoCreate, together with the cause, if it is
	// certain that nothing was changed.
	ErrNotUndone = errors.New("club: the interrupted creation was not undone")
)

// creationPending selects a club that was created but not confirmed. No storage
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

// CreationPending reports whether Create stored a club on this device that was
// neither confirmed nor undone.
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

// ConfirmCreate takes the club clubID into use, which Create has stored on this
// device: the person keeps its recovery kit. location is the storage location to
// record. A club that is in use already stays as it is, without an error, so that
// the call can be repeated. Everything else is refused and changes nothing:
// ErrNoClub, ErrOtherCreation for another club, ErrCreationPending if Create did
// not end, as nobody can have the kit then, and ErrAlreadyInClub for a club this
// device joined. The folder is not needed.
func ConfirmCreate(ctx context.Context, conn *sql.DB, clubID, location string) error {
	// On disk before the kit disappears from the screen.
	return db.DurableTx(ctx, conn, func(tx *sql.Tx) error {
		var id string
		var pending, complete, used bool
		err := tx.QueryRowContext(ctx, `SELECT club_id, (`+creationPending+`),
			  status = 'member' AND acl_version = 1 AND NOT EXISTS (SELECT 1 FROM sync_uploads),
			  transport <> '{}' AND join_invite_id IS NULL
			FROM sync_club WHERE id = 1`).Scan(&id, &pending, &complete, &used)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrNoClub
		case err != nil:
			return err
		case id != clubID:
			return ErrOtherCreation
		case used:
			return nil
		case !pending:
			return ErrAlreadyInClub
		case !complete || location == "":
			return ErrCreationPending
		}
		return takeIntoUse(ctx, tx, location)
	})
}

// FolderLocation is sync_club.transport for the folder path.
func FolderLocation(path string) string {
	raw, _ := json.Marshal(struct {
		Kind string `json:"kind"`
		Path string `json:"path"`
	}{"folder", path})
	return string(raw)
}

// takeIntoUse records the storage location of the club this device has.
func takeIntoUse(ctx context.Context, tx *sql.Tx, location string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE sync_club SET transport = ? WHERE id = 1`, location); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM sync_unfinished_clubs WHERE club_id = (SELECT club_id FROM sync_club WHERE id = 1)`)
	return err
}

// noteUnfinished remembers that this device begins to create the club in folder.
func noteUnfinished(ctx context.Context, conn *sql.DB, clubID, folder string) error {
	_, err := conn.ExecContext(ctx, `INSERT INTO sync_unfinished_clubs (club_id, folder) VALUES (?, ?)`, clubID, folder)
	return err
}

// UnfinishedFolder returns the folder of the club this device has, if it is not
// confirmed yet, or "" if the folder is not known.
func UnfinishedFolder(ctx context.Context, conn db.RowQuerier) (folder string, err error) {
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
// request, an invite, a further access list, or anything of another device. The
// person may have kept the recovery kit and used it elsewhere. Names that are none
// of the protocol are ignored. It returns ErrUnfinishedUnchecked if the folder
// cannot be read or does not hold the club: an empty folder can be a drive that is
// not connected. What can be seen counts first, also if a part cannot be read. It
// changes nothing.
func CheckUnfinished(ctx context.Context, conn *sql.DB, tr transport.Transport) error {
	var clubID, deviceID string
	if err := conn.QueryRowContext(ctx, `SELECT c.club_id, d.device_id FROM sync_club c, sync_device d WHERE c.id = 1 AND d.id = 1`).
		Scan(&clubID, &deviceID); err != nil {
		return err
	}
	held := false       // the folder holds the club
	var unreadErr error // the first reason why something could not be read
	raw, err := ReadGenesisFile(ctx, tr, layout.Genesis)
	if err == nil {
		var sig []byte
		if sig, err = ReadGenesisFile(ctx, tr, layout.GenesisSig); err == nil {
			if g, err := acl.ParseGenesis(raw, sig); err == nil {
				if g.ClubID != clubID {
					return fmt.Errorf("%w: it holds another club", ErrUnfinishedUnchecked)
				}
				held = true
			}
		}
	}
	if err != nil && !errors.Is(err, transport.ErrNotExist) {
		unreadErr = err
	}
	files, err := tr.List(ctx, "")
	if err != nil {
		unreadErr = cmp.Or(unreadErr, err)
		// List returns nothing if one folder cannot be read. Look into the others.
		dirs := []string{layout.ACLDir, layout.RequestsDir, layout.InvitesDir, layout.CheckpointsDir, "segments/"}
		for _, s := range db.Scopes {
			dirs = append(dirs, layout.KeysDir+string(s)+"/", "snapshots/"+string(s)+"/")
		}
		for _, dir := range dirs {
			if part, err := tr.List(ctx, dir); err == nil {
				files = append(files, part...)
			}
		}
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
	if unreadErr != nil {
		return fmt.Errorf("%w: %w", ErrUnfinishedUnchecked, unreadErr)
	}
	if !held {
		return fmt.Errorf("%w: it does not hold the club", ErrUnfinishedUnchecked)
	}
	return nil
}

// unfinishedTables hold what Create stores about the club. Neither club data
// nor its field clocks, nor the changes made since, are among them: the next
// identity takes over the clocks (identity.Replace), and the next Create writes
// its snapshots from the tables.
var unfinishedTables = append([]string{"sync_scopes", "sync_scope_marks", "sync_pinned_types", "sync_start_floors", "sync_uploads", "sync_own_snapshots"}, newClubTables...)

// UndoCreate removes the local state of a club that is not confirmed, in
// one transaction. It deletes no club data and does not touch the folder. The
// caller has checked the folder (CheckUnfinished) and written a backup. Any
// other club stays, with ErrAlreadyInClub.
//
// Every error before the commit is also an ErrNotUndone. If the commit itself
// fails, it is not known whether the club is still there, and the error is none.
func UndoCreate(ctx context.Context, conn *sql.DB) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotUndone, err)
	}
	defer tx.Rollback()
	if err := undoCreate(ctx, tx); err != nil {
		return fmt.Errorf("%w: %w", ErrNotUndone, err)
	}
	return tx.Commit()
}

func undoCreate(ctx context.Context, tx *sql.Tx) error {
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
	return nil
}

// ForgetUnfinishedInCopy removes an interrupted creation from the copy of this
// database at path, so that restoring it gives the data back on a device
// without a club.
func ForgetUnfinishedInCopy(ctx context.Context, conn *sql.DB, path string) error {
	return forgetInCopy(ctx, conn, path, unfinishedTables)
}
