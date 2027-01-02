package club

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file lets a joining device learn the outcome of its request without
// waiting forever (issue #194):
//
//   - Invite markers: the admin device publishes invites/<marker>.json for
//     every invite it created, where marker is a hash of the complete invite
//     code. A joining device refuses a code whose marker it cannot find, so a
//     mistyped code is reported at once. The marker reveals neither the
//     invite id nor the secret: finding a code for it means a 120-bit
//     preimage search. It is unsigned and only a hint; the admin's checks of
//     §17.2 step 4 stay authoritative.
//   - Rejection notices: rejecting a request writes
//     requests/<device_id>.rejected.json, signed by the rejecting admin
//     device and bound to the club, the device and the invite id. The
//     joining device verifies it against the ACL and leaves the club.
//   - CancelJoin withdraws a pending request.

var (
	// ErrJoinRejected is returned by Refresh on a joining device whose
	// request was rejected by an admin. The local club state has been
	// removed; the device is no longer part of a club.
	ErrJoinRejected = errors.New("club: the join request was rejected")
	// ErrNotJoining is returned by CancelJoin when no join request is
	// pending (the device is a member already, or not in a club).
	ErrNotJoining = errors.New("club: no join request is pending")
)

const (
	inviteMarkerType = "ocm.invite"
	rejectionType    = "ocm.join.rejected"
)

// Limits for the files of a join (§17.2). Everything every app version wrote fits: all
// fields have a fixed size, except for the names in a request. Signatures have the limit
// acl.MaxSigFile.
const (
	// maxRequestFile is the size of the largest join request. Its names (acl.MaxName)
	// take up to 12 KiB in JSON, everything else less than 1 KiB. A request with longer
	// names is malformed anyway (checkRequest).
	maxRequestFile = 16 << 10
	// maxJoinFile is the size of the largest challenge, reveal, invite marker and
	// rejection. Each takes less than 400 bytes.
	maxJoinFile = 4 << 10
	// maxInviteID is the longest invite id a rejection repeats. An invite has one of 7
	// characters.
	maxInviteID = 64
	// maxShownRequests is how many requests joinRequests lists for each invite whose proof
	// they have, and how many of all others together. Anybody who can write to the folder
	// can write any number of the latter.
	maxShownRequests = 20
)

// inviteMarker is invites/<marker>.json.
type inviteMarker struct {
	Type      string `json:"type"`
	ClubID    string `json:"club_id"`
	ExpiresAt string `json:"expires_at"`
	Used      bool   `json:"used,omitempty"`
}

// InviteMarker returns the name of the marker file of an invite of the
// given code version: the lowercase hex SHA-256 of "ocm.invite-marker.v2\0"
// || 0x02 || invite_id || invite_secret (ADR 0006, section 2), or for v1
// invites of older app versions "ocm.invite-marker.v1\0" || invite_id ||
// invite_secret (only needed to remove their markers).
func InviteMarker(version int, id, secret []byte) string {
	h := sha256.New()
	if version == 1 {
		h.Write([]byte("ocm.invite-marker.v1\x00"))
	} else {
		h.Write([]byte("ocm.invite-marker.v2\x00"))
		h.Write([]byte{byte(version)})
	}
	h.Write(id)
	h.Write(secret)
	return hex.EncodeToString(h.Sum(nil))
}

func (c *Club) markerBytes(inv *Invite) []byte {
	return encodeInviteMarker(c.genesis.ClubID, inv.ExpiresAt, inv.UsedAt != nil)
}

// encodeInviteMarker returns the content of invites/<marker>.json. The
// format is frozen by the test vectors (package vectors).
func encodeInviteMarker(clubID string, expiresAt time.Time, used bool) []byte {
	raw, _ := json.Marshal(inviteMarker{
		Type: inviteMarkerType, ClubID: clubID,
		ExpiresAt: expiresAt.UTC().Format(time.RFC3339), Used: used,
	})
	return raw
}

// publishInviteMarker makes the marker of inv match the invite: present while
// it is open or used but not expired, absent once it has expired or is
// outdated (a v1 invite of an older app version, or withdrawn by a restore).
func (c *Club) publishInviteMarker(ctx context.Context, inv *Invite) error {
	path := layout.InvitePath(InviteMarker(inv.Version, inv.ID, inv.Secret))
	if !c.Now().Before(inv.ExpiresAt) || inv.Outdated() {
		return c.tr.Delete(ctx, path)
	}
	want := c.markerBytes(inv)
	have, err := c.tr.GetLimited(ctx, path, maxJoinFile)
	if err == nil && bytes.Equal(have, want) {
		return nil
	}
	if errors.Is(err, transport.ErrTooLarge) {
		err = nil // another file, which is replaced
	}
	if err != nil && !errors.Is(err, transport.ErrNotExist) {
		return err
	}
	if err == nil {
		if err := c.tr.Delete(ctx, path); err != nil {
			return err
		}
	}
	if err := c.tr.Create(ctx, path, want); err != nil && !errors.Is(err, transport.ErrExists) {
		return fmt.Errorf("club: write invite marker: %w", err)
	}
	return nil
}

// publishInviteMarkerByID updates the marker of the invite with the b64 id.
func (c *Club) publishInviteMarkerByID(ctx context.Context, inviteID string) error {
	inv, err := c.invite(ctx, inviteID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return c.publishInviteMarker(ctx, inv)
}

// syncInviteMarkers brings the markers of all invites of this device up to
// date. It also publishes markers of invites created before markers existed.
func (c *Club) syncInviteMarkers(ctx context.Context) error {
	rows, err := c.db.QueryContext(ctx, `SELECT `+inviteCols+` FROM sync_invites`)
	if err != nil {
		return err
	}
	var invs []*Invite
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			rows.Close()
			return err
		}
		invs = append(invs, inv)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, inv := range invs {
		if err := c.publishInviteMarker(ctx, inv); err != nil {
			return err
		}
	}
	return nil
}

// checkInviteMarker is the joining device's check of an invite code against
// the markers in the club's storage.
func checkInviteMarker(ctx context.Context, tr transport.Transport, g *acl.Genesis, id, secret []byte, now time.Time) error {
	raw, err := tr.GetLimited(ctx, layout.InvitePath(InviteMarker(InviteVersion, id, secret)), maxJoinFile)
	if errors.Is(err, transport.ErrNotExist) || errors.Is(err, transport.ErrTooLarge) {
		return ErrInviteUnknown
	}
	if err != nil {
		return err
	}
	var m inviteMarker
	if err := json.Unmarshal(raw, &m); err != nil || m.Type != inviteMarkerType || m.ClubID != g.ClubID {
		return ErrInviteUnknown
	}
	if m.Used {
		return ErrInviteUsed
	}
	if exp, err := time.Parse(time.RFC3339, m.ExpiresAt); err == nil && !now.Before(exp) {
		return ErrInviteExpired
	}
	return nil
}

// joinRejection is requests/<device_id>.rejected.json.
type joinRejection struct {
	Type     string `json:"type"`
	ClubID   string `json:"club_id"`
	DeviceID string `json:"device_id"`
	InviteID string `json:"invite_id"`
	By       string `json:"by"`
}

// encodeRejection returns the content of requests/<device_id>.rejected.json.
// The format is frozen by the test vectors (package vectors).
func encodeRejection(r joinRejection) ([]byte, error) { return json.MarshalIndent(r, "", "  ") }

// writeRejection tells the device of a rejected request about the rejection.
// Callers hold c.mu.
func (c *Club) writeRejection(ctx context.Context, deviceID string) error {
	// The request is read leniently: a malformed request is rejected too,
	// and its device learns about it if it can be matched at all. One that is
	// too large cannot: its invite id is not read.
	reqRaw, err := c.tr.GetLimited(ctx, layout.RequestPath(deviceID), maxRequestFile)
	if errors.Is(err, transport.ErrNotExist) || errors.Is(err, transport.ErrTooLarge) {
		return nil
	}
	if err != nil {
		return err
	}
	var req joinRequest
	_ = json.Unmarshal(reqRaw, &req)
	if len(req.InviteID) > maxInviteID {
		// No invite has it, and the notice could be too large to be read.
		req.InviteID = ""
	}
	raw, err := encodeRejection(joinRejection{
		Type: rejectionType, ClubID: c.genesis.ClubID, DeviceID: deviceID, InviteID: req.InviteID, By: c.dev.ID,
	})
	if err != nil {
		return err
	}
	if err := c.deleteRejection(ctx, deviceID); err != nil {
		return err
	}
	path := layout.RejectionPath(deviceID)
	if err := c.tr.Create(ctx, layout.SigPath(path), wire.Sign(c.dev.Sign, raw)); err != nil {
		return fmt.Errorf("club: write rejection: %w", err)
	}
	if err := c.tr.Create(ctx, path, raw); err != nil {
		return fmt.Errorf("club: write rejection: %w", err)
	}
	return nil
}

func (c *Club) deleteRejection(ctx context.Context, deviceID string) error {
	path := layout.RejectionPath(deviceID)
	if err := c.tr.Delete(ctx, path); err != nil {
		return err
	}
	return c.tr.Delete(ctx, layout.SigPath(path))
}

// rejected reports whether a valid rejection of this device's pending request
// is in the storage: signed by an active admin of head, for this club, this
// device and the invite it used.
func (c *Club) rejected(ctx context.Context, head *acl.Version) (bool, error) {
	if head == nil {
		return false, nil
	}
	path := layout.RejectionPath(c.dev.ID)
	raw, err := c.tr.GetLimited(ctx, path, maxJoinFile)
	if errors.Is(err, transport.ErrNotExist) || errors.Is(err, transport.ErrTooLarge) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	sig, err := c.tr.GetLimited(ctx, layout.SigPath(path), acl.MaxSigFile)
	if errors.Is(err, transport.ErrNotExist) || errors.Is(err, transport.ErrTooLarge) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var r joinRejection
	if err := wire.DecodeStrict(raw, &r); err != nil || r.Type != rejectionType ||
		r.ClubID != c.genesis.ClubID || r.DeviceID != c.dev.ID {
		return false, nil
	}
	var inviteID sql.NullString
	if err := c.db.QueryRowContext(ctx, `SELECT join_invite_id FROM sync_club WHERE id = 1`).Scan(&inviteID); err != nil {
		return false, err
	}
	if r.InviteID != inviteID.String {
		return false, nil
	}
	admin := head.Device(r.By)
	if admin == nil || !admin.Active() || !head.IsAdmin(r.By) {
		return false, nil
	}
	pub, err := wire.ParsePublicKey(admin.SignPub)
	if err != nil || wire.Verify(pub, raw, sig) != nil {
		return false, nil
	}
	return true, nil
}

// joinStateTables are the local tables a joining device may have written
// since its request. Synced data tables are not touched: a joining device
// starts empty and gets no write access before it is admitted.
var joinStateTables = []string{
	"sync_acl", "sync_keys", "sync_key_drafts", "sync_streams", "sync_void_runs", "sync_base_invalid", "sync_snapshot_verdicts", "sync_scope_marks", "sync_pinned_types", "sync_start_floors", "sync_own_snapshots", "sync_scopes", "sync_pending",
	"sync_history", "sync_uploads", "sync_clock_epochs", "sync_clock_warnings", "sync_field_clock",
	"sync_conflicts", "sync_outbox", "sync_club", "sync_restore_marks", "sync_purge_list", "sync_undone_purges", "sync_erased_changes", "sync_rebuild_marks",
	"sync_rebuild_pending", "sync_checkpoint_floors", "sync_issued_checkpoints", "sync_acl_branches", "sync_key_files", "sync_key_recipients", "sync_spare_keys",
}

// AbandonJoin removes the local state of a pending join request, so the
// device can join again. It does not touch the storage location; use
// CancelJoin when the club is open.
func AbandonJoin(ctx context.Context, conn *sql.DB) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Only a pending join is removed: status "joining" with the duty to pin
	// a checkpoint and none pinned. A device without that duty (it joined
	// before the checkpoint and an older app set it back to "joining") was
	// a member and keeps its keys and unsent changes.
	var status string
	var pending bool
	err = tx.QueryRowContext(ctx, `SELECT status, checkpoint_required = 1 AND checkpoint_pinned_at IS NULL FROM sync_club WHERE id = 1`).
		Scan(&status, &pending)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (status != StatusJoining || !pending)) {
		return ErrNotJoining
	}
	if err != nil {
		return err
	}
	for _, t := range joinStateTables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// leave removes this joining device's files from the storage and its local
// club state. Callers hold c.mu.
func (c *Club) leave(ctx context.Context) error {
	// An unreachable storage must not keep the device stuck: the local state
	// is removed anyway. A request file left behind can still be rejected
	// by an admin. The request goes together with its challenge and reveal.
	_ = c.deleteRequest(ctx, c.dev.ID)
	_ = c.deleteRejection(ctx, c.dev.ID)
	if err := AbandonJoin(ctx, c.db); err != nil {
		return err
	}
	c.chain, c.fork, c.status, c.awaitsCheckpoint = nil, nil, "", false
	return nil
}

// CancelJoin withdraws this device's pending join request: the request file
// is deleted and the local club state removed, so the device can join again
// with another code. An approved device that has not pinned its enrollment
// checkpoint yet (ADR 0005, section 5) is still joining and can cancel. Only
// if the device is no longer joining (it pinned its checkpoint and is a
// member, or it was revoked) or never had to pin a checkpoint (it joined
// before the checkpoint) does it stay and ErrNotJoining is returned.
func (c *Club) CancelJoin(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status != StatusJoining || !c.awaitsCheckpoint {
		return ErrNotJoining
	}
	// Pick up an approval that is already there. A storage that cannot be
	// read does not prevent cancelling.
	if _, err := c.refresh(ctx); errors.Is(err, ErrJoinRejected) || errors.Is(err, ErrJoinForeignChallenge) ||
		errors.Is(err, ErrJoinDiscarded) {
		return nil
	}
	if c.status != StatusJoining || !c.awaitsCheckpoint {
		return ErrNotJoining
	}
	return c.leave(ctx)
}
