package club

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"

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
// other case the two clubs have nothing to do with each other: nothing is
// blocked, and a block of the chosen database stays.
//
// Unlike a restore, which writes to a copy, a switch writes to the person's
// file, so two cases of the first kind differ:
//   - If the two do not fit and the marks of prev are not those of its own,
//     unblocked club, the switch is refused with ErrSwitchUnsafe. They may
//     belong to another club, and the chosen file may be healthy.
//   - If the chosen database is blocked, the marks it remembers are never
//     lost: if they go on from those of prev, the block and the marks stay and
//     the reason of the block is returned; if neither goes on from the other,
//     the switch is refused too. They may come from a foreign backup, so they
//     only keep a block and never lift one.
//
// Only one thing is taken over then, also into a database without a club: if
// the chosen database remembers older marks of the club and device prev has
// newer ones of, these are raised (raiseRemembered).
//
// Either way every scope of a club in the chosen database counts as unread
// (§17.4): it may be old even if nothing shows that here. It all happens in one
// transaction that is on disk when this returns; on an error nothing is changed.
func CarryOverSwitched(ctx context.Context, conn *sql.DB, prev *PreviousSyncState) (string, error) {
	var reason string
	err := db.DurableTx(ctx, conn, func(tx *sql.Tx) error {
		chosen, blocked, err := readMarks(ctx, tx)
		if err != nil {
			return err
		}
		if chosen == nil || prev == nil || !sameDevice(prev.own, chosen) && !sameDevice(prev.Trusted, chosen) {
			if err := raiseRemembered(ctx, tx, prev); err != nil || chosen == nil {
				return err
			}
			return markAllUnread(ctx, tx)
		}
		// From here on, prev.Trusted is set and of the chosen club and device.
		if prev.Trusted == nil || prev.Trusted != prev.own {
			if why := incompatible(prev.Trusted, chosen); why != "" {
				return fmt.Errorf("%w (%s)", ErrSwitchUnsafe, why)
			}
		}
		if blocked != "" {
			keep, err := keepsBlock(ctx, tx, prev.Trusted)
			if err != nil {
				return err
			}
			if keep {
				reason = blocked
				if err := raiseClock(ctx, tx, prev.HLC); err != nil {
					return err
				}
				if err := keepNotes(ctx, tx, prev.Trusted); err != nil {
					return err
				}
				return markAllUnread(ctx, tx)
			}
		}
		reason, err = carryOver(ctx, tx, prev)
		return err
	})
	if err != nil {
		return "", err
	}
	return reason, nil
}

// ErrSwitchUnsafe is returned by CarryOverSwitched if the sync state of the
// chosen database cannot be safely matched with the one in use so far. Nothing
// was changed.
var ErrSwitchUnsafe = errors.New("club: the sync states of the two databases do not fit together")

// keepsBlock reports whether the blocked database behind tx stays blocked with
// the marks it remembers, because they are ahead of trusted, the marks of the
// database in use so far. It returns false if trusted covers them or there are
// none, and ErrSwitchUnsafe if neither covers the other or they are unreadable:
// whichever were kept, the state of the other would be lost.
//
// The two are not merged. If both are ahead in something, the same own seq may
// already have been used in both databases, which marks do not show.
func keepsBlock(ctx context.Context, tx *sql.Tx, trusted *RestoreMarks) (bool, error) {
	kept, err := readRemembered(ctx, tx)
	switch {
	case errors.Is(err, errMarksUnreadable):
		return false, fmt.Errorf("%w: %w", ErrSwitchUnsafe, err)
	case err != nil:
		return false, err
	case kept == nil || goesOnFrom(trusted, kept):
		return false, nil
	case goesOnFrom(kept, trusted):
		return true, nil
	}
	return false, fmt.Errorf("%w (remembered marks)", ErrSwitchUnsafe)
}

// keepNotes takes the final erasures noted in trusted (applyUndone) over into a chosen
// database that stays blocked, and into the marks it remembers. Which marks are ahead
// does not show who noted an erasure: noting one moves no position.
func keepNotes(ctx context.Context, tx *sql.Tx, trusted *RestoreMarks) error {
	if len(trusted.Undone) == 0 {
		return nil
	}
	kept, err := readRemembered(ctx, tx)
	if err != nil {
		return err
	}
	if err := applyUndone(ctx, tx, trusted); err != nil {
		return err
	}
	// If the two tell different things about an erasure, both stay there: applyUndone
	// puts them together.
	for _, u := range trusted.Undone {
		if !slices.ContainsFunc(kept.Undone, func(k markUndone) bool { return reflect.DeepEqual(k, u) }) {
			kept.Undone = append(kept.Undone, u)
		}
	}
	return remember(ctx, tx, kept)
}

// raiseRemembered replaces the marks the chosen database remembers by the
// newest ones known for the database in use so far, if those go on from them.
// Without that the club goes on while the remembered marks stay as they are:
// on the way back they would block the current database as further along than
// they allow, and raise an old copy too little, which would then use a seq
// again.
//
// The marks are raised and not deleted, because they are also what an older
// copy is checked against and what lifts the block of the chosen database.
// Whether its sync is blocked does not change here. Marks that are not covered
// are kept, and so are unreadable ones, which are never used.
func raiseRemembered(ctx context.Context, tx *sql.Tx, prev *PreviousSyncState) error {
	if prev == nil || prev.Trusted == nil {
		return nil
	}
	old, err := readRemembered(ctx, tx)
	if errors.Is(err, errMarksUnreadable) {
		return nil
	}
	if err != nil || old == nil || !goesOnFrom(prev.Trusted, old) {
		return err
	}
	if err := raiseClock(ctx, tx, prev.HLC); err != nil {
		return err
	}
	return remember(ctx, tx, prev.Trusted)
}

// goesOnFrom reports whether the marks cur are those of the same club and
// device as old and lie behind them in nothing that must never go back. It is
// false if the two are known to contradict each other.
func goesOnFrom(cur, old *RestoreMarks) bool {
	if !sameDevice(cur, old) {
		return false
	}
	inChain := func(hash string) bool {
		return slices.ContainsFunc(cur.ACL, func(a markACL) bool { return a.Hash == hash })
	}
	left := hadLeft(cur, old.ACLHash)
	if old.ACLVersion > 0 && !inChain(old.ACLHash) && !left {
		return false
	}
	for _, b := range old.Branches {
		if !inChain(b.Hash) && !slices.ContainsFunc(cur.Branches, func(c markBranch) bool { return c.Hash == b.Hash }) {
			return false
		}
	}
	for _, o := range old.Streams {
		if o.Seq == 0 {
			continue // only says that the device owes a snapshot
		}
		i := slices.IndexFunc(cur.Streams, func(c markStream) bool { return c.Scope == o.Scope })
		if i < 0 || cur.Streams[i].Seq < o.Seq || cur.Streams[i].Seq == o.Seq && strOr(cur.Streams[i].Hash) != strOr(o.Hash) {
			return false
		}
	}
	// Unlike drafts, a stored key is never deleted while the device is in the
	// club, so a missing one means an older state.
	for _, o := range old.Keys {
		if !slices.ContainsFunc(cur.Keys, func(c markKey) bool { return c.Scope == o.Scope && c.Epoch == o.Epoch }) {
			return false
		}
	}
	// Nor is a stored recipient of a key.
	for _, o := range old.KeyRecipients {
		if !slices.ContainsFunc(cur.KeyRecipients, func(c markRecipient) bool {
			return c.Scope == o.Scope && c.Check == o.Check && c.Recipient == o.Recipient
		}) {
			return false
		}
	}
	for _, o := range old.Invites {
		if o.UsedAt != nil && slices.ContainsFunc(cur.Invites, func(c markInvite) bool { return c.InviteID == o.InviteID && c.UsedAt == nil }) {
			return false
		}
	}
	for _, o := range old.Issued {
		if slices.ContainsFunc(cur.Issued, func(c markIssued) bool {
			return c.CheckpointID == o.CheckpointID && (c.Mismatches < o.Mismatches || c.Ciphertext == nil && o.Ciphertext != nil)
		}) {
			return false
		}
	}
	// The epochs are those of the accepted ACL version, so they may be lower
	// only after leaving the branch of the old one (§8.3).
	for scope, epoch := range old.ClockEpochs {
		if cur.ClockEpochs[scope] < epoch && !left {
			return false
		}
	}
	if old.Join != nil && (cur.Join == nil || cur.Join.Attempts < old.Join.Attempts || cur.Join.stage() < old.Join.stage()) {
		return false
	}
	return true
}

func sameClub(a, b *RestoreMarks) bool {
	return a.ClubID == b.ClubID && a.RootSignPub == b.RootSignPub
}

func sameDevice(a, b *RestoreMarks) bool {
	return a != nil && sameClub(a, b) && a.DeviceID != "" && a.DeviceID == b.DeviceID
}

// markAllUnread records that this device does not know whether it has read what
// the other devices wrote, in any scope (§17.4). Nor does it know whether its state lacks
// changes below its positions (sync_scopes.filled_acl; ADR 0015, section 6): what the
// database says about that may be wrong, and the files it was read from may be older.
func markAllUnread(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `UPDATE sync_scopes SET unread = 1, filled_acl = '' WHERE unread = 0 OR filled_acl != ''`); err != nil {
		return fmt.Errorf("club: mark scopes as unread: %w", err)
	}
	return nil
}
