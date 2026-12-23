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
	return fmt.Sprintf("%v: former rights %v, position not known %v (no read access %v)", ErrRevokeLosesChanges, e.Scopes, e.Unknown, e.Unreadable)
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

// acceptedCutoff returns, for every scope deviceID may currently write, the
// highest contiguous stream position this device has verified and accepted
// from it, with the complete-file hash of that segment (§17.4 step 2,
// §8.2 rule 9), and the scopes in which that position may lie behind what the
// folder holds.
//
// A scope is known if this device may read it, has a starting state it read on
// from at least once, waits for no rebuild and no floor of its enrollment
// checkpoint, and if the stream of deviceID does not wait for anything. Then
// {0, null} means that no change of the device counts. A quarantined stream is
// known: ending it at its last valid segment is how it is resolved. All of it
// is read from the database, so it also holds before the first sync and after
// a restart.
func (c *Club) acceptedCutoff(ctx context.Context, head *acl.ACL, deviceID string) (map[db.Scope]acl.Cutoff, UnknownScopes, error) {
	cutoff := map[db.Scope]acl.Cutoff{}
	var unknown UnknownScopes
	for _, s := range db.Scopes {
		if !head.Perm(deviceID, s).CanWrite() {
			continue
		}
		var read bool
		var seq uint64
		var hash sql.NullString
		// One statement: a sync may run at the same time.
		if err := c.db.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM sync_scopes WHERE scope = ?1 AND unread = 0)
			   AND NOT EXISTS (SELECT 1 FROM sync_rebuild_pending WHERE scope = ?1)
			   AND NOT EXISTS (SELECT 1 FROM sync_checkpoint_floors WHERE scope = ?1 AND reached_at IS NULL)
			   AND NOT EXISTS (SELECT 1 FROM sync_streams WHERE scope = ?1 AND device_id = ?2 AND status = 'waiting'),
			 COALESCE((SELECT seq FROM sync_streams WHERE scope = ?1 AND device_id = ?2), 0),
			 (SELECT hash FROM sync_streams WHERE scope = ?1 AND device_id = ?2)`,
			s, deviceID).Scan(&read, &seq, &hash); err != nil {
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
		}
		if !readable || !read {
			unknown.Unknown = append(unknown.Unknown, s)
		}
	}
	return cutoff, unknown, nil
}
