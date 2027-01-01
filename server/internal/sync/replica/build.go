package replica

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// SnapshotSpec names everything a snapshot file needs besides the state.
type SnapshotSpec struct {
	ClubID     string
	DeviceID   string
	Sign       ed25519.PrivateKey
	Scope      db.Scope
	Epoch      uint64
	Key        []byte
	ACLVersion uint64
	HLC        hlc.Timestamp
	Streams    map[string]segment.Frontier
}

// WriteSnapshot reads the state of a scope in tx, seals it into a snapshot
// file (§15.1), queues the file for upload and records it as the scope's
// base on this device. It returns the path and the complete-file hash.
func WriteSnapshot(ctx context.Context, tx *sql.Tx, spec SnapshotSpec) (string, string, error) {
	state, err := ReadState(ctx, tx, spec.Scope)
	if err != nil {
		return "", "", err
	}
	path, hash, err := QueueSnapshot(ctx, tx, spec, state)
	if err != nil {
		return "", "", err
	}
	assumed := make(map[string]uint64, len(spec.Streams))
	for d, fr := range spec.Streams {
		assumed[d] = fr.Seq
	}
	if err := SetBase(ctx, tx, spec.Scope, path, hash, "", assumed, spec.ACLVersion); err != nil {
		return "", "", err
	}
	return path, hash, nil
}

// QueueSnapshot seals state into a snapshot file (§15.1) and queues it for
// upload in tx, without recording it as the scope's base: a periodic
// snapshot does not change the snapshot this device started from. It
// returns the path and the complete-file hash.
func QueueSnapshot(ctx context.Context, tx *sql.Tx, spec SnapshotSpec, state *Snapshot) (string, string, error) {
	plain, err := state.Encode()
	if err != nil {
		return "", "", err
	}
	nonce, err := segment.NewNonce()
	if err != nil {
		return "", "", err
	}
	streams := spec.Streams
	if streams == nil {
		streams = map[string]segment.Frontier{}
	}
	hdr := segment.SnapshotHeader{
		Type: segment.SnapshotType, ClubID: spec.ClubID, DeviceID: spec.DeviceID, Scope: spec.Scope,
		Streams: streams, Epoch: spec.Epoch, ACLVersion: spec.ACLVersion, Schema: segment.SchemaVersion,
		Nonce: nonce, HLC: spec.HLC.String(),
	}
	data, err := segment.Seal(hdr, nonce, plain, spec.Key, spec.Sign)
	if err != nil {
		return "", "", err
	}
	path := layout.SnapshotPath(spec.Scope, spec.Epoch, hdr.HLC, spec.DeviceID)
	hash := wire.Hash(data)
	if err := QueueUpload(ctx, tx, path, data); err != nil {
		return "", "", err
	}
	return path, hash, nil
}

// SetBase records the snapshot a scope's local state started from, how it was
// accepted (sync_scopes.accepted, or "" when that is not known), the
// positions up to which only the snapshot vouches for that state
// (sync_scopes.assumed; nil when they are not known) and the ACL version named by
// the snapshot that state rests on (sync_scopes.rests_acl; 0 when it is not known).
func SetBase(ctx context.Context, tx *sql.Tx, scope db.Scope, path, hash, accepted string, assumed map[string]uint64, restsACL uint64) error {
	raw, err := json.Marshal(assumed)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO sync_scopes (scope, snapshot, hash, accepted, assumed, rests_acl) VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, 'null'), NULLIF(?, 0))
		 ON CONFLICT (scope) DO UPDATE SET snapshot = excluded.snapshot, hash = excluded.hash,
		   accepted = excluded.accepted, assumed = excluded.assumed, rests_acl = excluded.rests_acl,
		   loaded_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`, scope, path, hash, accepted, string(raw), restsACL)
	return err
}
