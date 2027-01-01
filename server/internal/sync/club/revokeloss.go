package club

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// ChangeLossError reports all scopes in which a refused revocation would lose
// changes of the device, or could.
type ChangeLossError struct {
	// Scopes are those the device could write only formerly (acl.FormerWrite):
	// all its earlier changes there would be discarded.
	Scopes []db.Scope
	UnknownScopes
}

func (e *ChangeLossError) Error() string {
	return fmt.Sprintf("%v: former rights %v, position not known %v (no read access %v, stream stopped %v)", ErrRevokeLosesChanges, e.Scopes, e.Unknown, e.Unreadable, e.Stopped)
}
func (e *ChangeLossError) Unwrap() error { return ErrRevokeLosesChanges }

// UnknownScopes are scopes a device can write whose stream this device has not
// read completely, so that a cutoff taken from here may discard changes that
// other devices have applied (§17.4).
type UnknownScopes struct {
	// Unknown are all of them.
	Unknown []db.Scope
	// Unreadable are those of Unknown this device may not read: syncing here
	// does not help.
	Unreadable []db.Scope
	// Stopped are those of Unknown it may read, but which a sync does not
	// complete: it no longer tries to read the device's stream, since a file
	// could not be verified several times or did not connect to the one before
	// it, or a fork of any device's stream is stored at a floor of its
	// enrollment checkpoint, or the scope is marked as not verified. Syncing here does
	// not help either.
	Stopped []db.Scope
}

// RevokeOption is what the person accepted before a revocation.
type RevokeOption func(*revokeConsent)

type revokeConsent struct{ lost, unknown []db.Scope }

// AcceptLost accepts that all changes of the device in these scopes are
// discarded, which it could write only formerly (ChangeLossError.Scopes).
func AcceptLost(scopes ...db.Scope) RevokeOption {
	return func(c *revokeConsent) { c.lost = append(c.lost, scopes...) }
}

// AcceptUnknown accepts that changes of the device in these scopes can be
// discarded, since its position there is not known (UnknownScopes.Unknown).
func AcceptUnknown(scopes ...db.Scope) RevokeOption {
	return func(c *revokeConsent) { c.unknown = append(c.unknown, scopes...) }
}

func newConsent(opts []RevokeOption) revokeConsent {
	var c revokeConsent
	for _, o := range opts {
		o(&c)
	}
	return c
}

// covers reports whether every scope of asked was accepted.
func covers(accepted, asked []db.Scope) bool {
	return !slices.ContainsFunc(asked, func(s db.Scope) bool { return !slices.Contains(accepted, s) })
}

// UnknownScopes returns the scopes of an active device in head whose position
// this device does not know. It is what Revoke would ask for.
func (c *Club) UnknownScopes(ctx context.Context, head *acl.ACL, deviceID string) (UnknownScopes, error) {
	d := head.Device(deviceID)
	if d == nil || !d.Active() {
		return UnknownScopes{}, nil
	}
	_, unknown, err := c.acceptedCutoff(ctx, head, deviceID)
	return unknown, err
}

// markUnread records in tx which scopes this device may not read under head:
// what others write there meanwhile passes it by, so its positions are not
// known when it may read them again, until a sync has gone through them.
func (c *Club) markUnread(ctx context.Context, tx *sql.Tx, head *acl.Version) error {
	for _, s := range db.Scopes {
		if head != nil && head.Perm(c.dev.ID, s).CanRead() {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sync_scopes SET unread = 1 WHERE scope = ? AND unread = 0`, s); err != nil {
			return err
		}
	}
	return nil
}

// acceptedCutoff returns, for every scope deviceID may currently write, the
// highest contiguous stream position this device has verified and accepted
// from it, with the complete-file hash of that segment (§17.4 step 2,
// §8.2 rule 9), and the scopes in which that position may lie behind what the
// folder holds.
//
// A scope is known if this device may read it, has a starting state it read on
// from at least once, waits for no rebuild and no floor of its enrollment
// checkpoint, if no check after leaving a branch of the ACL is due (§8.3), and
// if the stream of deviceID neither waits nor was stopped by a file that proves
// nothing. Then {0, null} means that no change of the device counts. A stream
// stopped by a segment its own device signed is known: ending it at its last
// valid segment is how it is resolved. That does not hold for a segment that
// names another predecessor, as the position here may be the wrong one. A fork
// stored at a floor keeps that floor from ever being reached: the scope is
// unknown, and stopped, whichever device the fork belongs to. So is a scope whose state
// is marked as not verified: its positions may come from a manipulated snapshot, and a
// cutoff counts for every device (ADR 0014, section 5). All of it is read
// from the database, so it also holds before the first sync and after a restart.
func (c *Club) acceptedCutoff(ctx context.Context, head *acl.ACL, deviceID string) (map[db.Scope]acl.Cutoff, UnknownScopes, error) {
	cutoff := map[db.Scope]acl.Cutoff{}
	var unknown UnknownScopes
	for _, s := range db.Scopes {
		if !head.Perm(deviceID, s).CanWrite() {
			continue
		}
		var read, stopped bool
		var seq uint64
		var hash sql.NullString
		// One statement: a sync may run at the same time.
		if err := c.db.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM sync_scopes WHERE scope = ?1 AND unread = 0)
			   AND NOT EXISTS (SELECT 1 FROM sync_rebuild_pending WHERE scope = ?1)
			   AND NOT EXISTS (SELECT 1 FROM sync_checkpoint_floors WHERE scope = ?1 AND reached_at IS NULL)
			   AND NOT EXISTS (SELECT 1 FROM sync_streams WHERE scope = ?1 AND device_id = ?2 AND status = 'waiting')
			   AND NOT EXISTS (SELECT 1 FROM sync_acl_branches WHERE recheck = 'due' AND hash NOT IN (SELECT hash FROM sync_acl)),
			 EXISTS (SELECT 1 FROM sync_streams WHERE scope = ?1 AND device_id = ?2 AND status = 'quarantined' AND signed_fault = 0)
			   OR EXISTS (SELECT 1 FROM sync_checkpoint_floors WHERE scope = ?1 AND (fork_seen_at IS NOT NULL OR base_fork_seq IS NOT NULL))
			   OR EXISTS (SELECT 1 FROM sync_scope_marks WHERE scope = ?1 AND mark IS NOT NULL),
			 COALESCE((SELECT seq FROM sync_streams WHERE scope = ?1 AND device_id = ?2), 0),
			 (SELECT hash FROM sync_streams WHERE scope = ?1 AND device_id = ?2)`,
			s, deviceID).Scan(&read, &stopped, &seq, &hash); err != nil {
			return nil, UnknownScopes{}, err
		}
		cut := acl.Cutoff{}
		if seq > 0 && hash.Valid {
			cut = acl.Cutoff{Seq: seq, Hash: &hash.String}
		}
		cutoff[s] = cut
		readable := head.Perm(c.dev.ID, s).CanRead()
		if !readable {
			unknown.Unreadable = append(unknown.Unreadable, s)
		} else if stopped {
			unknown.Stopped = append(unknown.Stopped, s)
		}
		if !readable || stopped || !read {
			unknown.Unknown = append(unknown.Unknown, s)
		}
	}
	return cutoff, unknown, nil
}
