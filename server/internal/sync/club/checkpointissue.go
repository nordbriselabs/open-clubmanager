package club

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file is the admin device's side of the enrollment checkpoint
// (ADR 0005, sections 2 to 4 and 8): writing it on approval, safe against a
// crash at any point, and releasing its confirmation code once the receipt
// the new device shows matches the file this device wrote.
//
// The order is fixed (section 3): the planned checkpoint id, the ACL
// version, the ciphertext with its code in one transaction, and only then
// the file. Until the ciphertext is stored no file is in the folder, so a
// retry builds the checkpoint anew under the planned id; afterwards a retry
// uploads exactly the stored bytes.

const (
	// MaxReceiptMismatches is the number of receipts that do not match after
	// which the code is never shown.
	MaxReceiptMismatches = 3
	// CodeReleasedWait is how long after its first release the code can be
	// shown again, CodeUnreleasedWait how long after writing the checkpoint
	// it can be released at all (section 3, "Deadline").
	CodeReleasedWait   = 14 * 24 * time.Hour
	CodeUnreleasedWait = 28 * 24 * time.Hour
)

var (
	// ErrNoCheckpointIssued means this device wrote no checkpoint for the
	// device (another admin device, or an older app version, approved it).
	ErrNoCheckpointIssued = errors.New("club: this device wrote no enrollment checkpoint for the device")
	// ErrCheckpointPending means the checkpoint file is not in the folder
	// yet; the next sync writes it.
	ErrCheckpointPending = errors.New("club: the enrollment checkpoint is not written yet")
	// ErrCheckpointReplaced is returned when other bytes than this device's
	// own lie at the checkpoint's random path. They are never overwritten,
	// and no second checkpoint is written: the join can only fail.
	ErrCheckpointReplaced = errors.New("club: a foreign file is at the path of the enrollment checkpoint")
	// ErrCheckpointSuperseded means the ACL version the checkpoint names is
	// no longer in the accepted chain, or no longer admits the device as
	// this device approved it: the new device cannot accept the checkpoint.
	ErrCheckpointSuperseded = errors.New("club: the ACL version of the enrollment checkpoint was superseded")
	// ErrACLFork means two competing ACL versions are known and the root key
	// has not decided between them (§8.3). No device is approved and no
	// checkpoint built: it would pin a branch that may not stand (ADR 0005,
	// section 2, "Admin preconditions").
	ErrACLFork = errors.New("club: competing versions of the access list; only the recovery kit can decide between them")
	// ErrBadReceiptFormat is a typed receipt that is not four digits. It does
	// not count as a mismatch.
	ErrBadReceiptFormat = errors.New("club: the receipt has four digits")
	// ErrReceiptMismatch is a receipt of another file; it may be retyped.
	ErrReceiptMismatch = errors.New("club: receipt does not match")
	// ErrReceiptRejected is returned after MaxReceiptMismatches receipts that
	// did not match. Security warning: the new device received a file this
	// device did not write. The code is never shown; the device should be
	// revoked.
	ErrReceiptRejected = errors.New("club: the new device received a file this device did not write")
	// ErrCodeNotReleased is returned when the code is to be shown again but
	// no matching receipt has released it yet.
	ErrCodeNotReleased = errors.New("club: the confirmation code has not been released yet")
	// ErrCodeExpired means the deadline has passed: the code is forgotten and
	// never released again.
	ErrCodeExpired = errors.New("club: the time for the confirmation code has passed")
)

// CheckpointView is what a ScopeStarts function may use. It is called with
// the club locked, so it must not call methods of Club that take the lock.
type CheckpointView struct {
	// Chain is the accepted ACL chain, without the approving version when
	// that is still to be written.
	Chain []*acl.Version
	// ACL is the version that admits the device and that the checkpoint
	// names; its scopes readable by DeviceID are the ones to return.
	ACL      *acl.ACL
	DeviceID string
	// ScopeKey is Club.ScopeKey without taking the lock.
	ScopeKey func(ctx context.Context, s db.Scope, epoch uint64) ([]byte, error)
}

// ScopeStarts returns the starting state of every scope the approved device
// can read (ADR 0005, section 2), derived from this device's verified state.
// An error aborts the approval before the ACL version is written.
type ScopeStarts func(ctx context.Context, v CheckpointView) (map[db.Scope]checkpoint.Scope, error)

func (c *Club) checkpointView(a *acl.ACL, deviceID string) CheckpointView {
	return CheckpointView{Chain: c.chain, ACL: a, DeviceID: deviceID,
		ScopeKey: func(ctx context.Context, s db.Scope, epoch uint64) ([]byte, error) {
			return c.scopeKey(ctx, s, epoch, nil)
		}}
}

// issued is a row of sync_issued_checkpoints.
type issued struct {
	deviceID, checkpointID, inviteID string
	requestHash                      [32]byte
	aclVersion                       uint64
	aclHash                          string
	// ciphertext is nil while the checkpoint is only planned.
	ciphertext        []byte
	code              sql.NullString
	written, uploaded sql.NullString
	mismatches        int
	released          sql.NullString
	// closed is when the request files were removed and the invite's marker
	// updated; until then every retry does it again.
	closed sql.NullString
}

const issuedCols = `device_id, checkpoint_id, invite_id, request_hash, COALESCE(acl_version, 0), COALESCE(acl_hash, ''), ciphertext, code,
	written_at, uploaded_at, receipt_mismatches, released_at, closed_at`

func scanIssued(r scanner) (*issued, error) {
	i := &issued{}
	var hash []byte
	if err := r.Scan(&i.deviceID, &i.checkpointID, &i.inviteID, &hash, &i.aclVersion, &i.aclHash, &i.ciphertext, &i.code,
		&i.written, &i.uploaded, &i.mismatches, &i.released, &i.closed); err != nil {
		return nil, err
	}
	if len(hash) != len(i.requestHash) {
		return nil, fmt.Errorf("club: checkpoint record of %s has a malformed request hash", i.deviceID)
	}
	copy(i.requestHash[:], hash)
	return i, nil
}

// loadIssued returns the record of deviceID, or nil if there is none.
func (c *Club) loadIssued(ctx context.Context, deviceID string) (*issued, error) {
	i, err := scanIssued(c.db.QueryRowContext(ctx, `SELECT `+issuedCols+` FROM sync_issued_checkpoints WHERE device_id = ?`, deviceID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return i, err
}

// planCheckpoint stores the planned checkpoint id for the pinned request p,
// before the ACL version is written. A plan of an earlier attempt keeps its
// id. The caller made sure that p's device is not in the ACL, so a record
// with a stored file belongs to an approval that lost against a concurrent
// ACL version: that file goes first, since the folder must never hold two
// checkpoints for one device.
func (c *Club) planCheckpoint(ctx context.Context, p *pin) error {
	old, err := c.loadIssued(ctx, p.deviceID)
	if err != nil {
		return err
	}
	if old != nil && old.ciphertext != nil {
		if err := c.dropIssued(ctx, old); err != nil {
			return err
		}
	}
	id, err := checkpoint.NewID()
	if err != nil {
		return err
	}
	_, err = c.db.ExecContext(ctx,
		`INSERT INTO sync_issued_checkpoints (device_id, checkpoint_id, invite_id, request_hash) VALUES (?, ?, ?, ?)
		 ON CONFLICT (device_id) DO UPDATE SET invite_id = excluded.invite_id, request_hash = excluded.request_hash`,
		p.deviceID, id, p.inviteID, p.hash[:])
	return err
}

// dropIssued deletes the record r and, if one was stored, its file.
func (c *Club) dropIssued(ctx context.Context, r *issued) error {
	if r.ciphertext != nil {
		if err := c.tr.Delete(ctx, layout.CheckpointPath(r.deviceID, r.checkpointID)); err != nil {
			return err
		}
	}
	_, err := c.db.ExecContext(ctx, `DELETE FROM sync_issued_checkpoints WHERE device_id = ? AND checkpoint_id = ?`, r.deviceID, r.checkpointID)
	return err
}

// admittingVersion returns the ACL version by which this device approved
// deviceID, if it is in the accepted chain.
func (c *Club) admittingVersion(deviceID string) (*acl.Version, error) {
	d := c.head().Device(deviceID)
	if d == nil || d.AddedIn < 1 || d.AddedIn > uint64(len(c.chain)) {
		return nil, ErrCheckpointSuperseded
	}
	v := c.chain[d.AddedIn-1]
	if v.Author != c.dev.ID || v.Device(deviceID) == nil {
		return nil, ErrCheckpointSuperseded
	}
	return v, nil
}

// completeApproval finishes an approval whose ACL version is in the accepted
// chain, from the record written before it: it stores the checkpoint (unless
// an earlier attempt did) together with the used invite and without the pin,
// creates the file and removes the request files. scopes is the content
// planned for this very approval, or nil on a retry, which asks starts again.
// The Approval is returned as soon as the version is known, also with an
// error; whatever is left is done by the next retry. Nothing is built while
// the ACL is forked, and nothing is uploaded for a revoked device or after
// the deadline. Callers hold c.mu and refreshed the ACL.
func (c *Club) completeApproval(ctx context.Context, r *issued, scopes map[db.Scope]checkpoint.Scope, starts ScopeStarts) (*Approval, error) {
	v, err := c.admittingVersion(r.deviceID)
	if err == nil && r.ciphertext != nil && v.Hash() != r.aclHash {
		err = ErrCheckpointSuperseded
	}
	if err != nil && c.forked {
		// The root key may still select the branch of this approval.
		return nil, ErrACLFork
	}
	if err != nil {
		// Not the approval this record belongs to: no new device accepts
		// its checkpoint.
		return nil, errors.Join(err, c.dropIssued(ctx, r))
	}
	out := &Approval{Version: v, RequestHash: r.requestHash}
	if r.ciphertext == nil && c.forked {
		return out, ErrACLFork
	}
	if !r.uploaded.Valid && !c.head().Device(r.deviceID).Active() {
		// Revoked before the checkpoint was in the folder: nothing to join.
		return out, errors.Join(ErrDeviceRevoked, c.abandonIssued(ctx, r))
	}
	if r.ciphertext == nil {
		if scopes == nil {
			if scopes, err = starts(ctx, c.checkpointView(v.ACL, r.deviceID)); err != nil {
				return out, err
			}
		}
		if err := c.storeCheckpoint(ctx, r, v, scopes); err != nil {
			return out, err
		}
	}
	if !r.uploaded.Valid && r.code.Valid {
		// Too late to upload once the code may not be released any more.
		// Without a code (an earlier retry forgot it) only the request is
		// left to remove.
		if err = c.expireCode(ctx, r); err == nil {
			err = c.uploadCheckpoint(ctx, r)
		}
	}
	return out, errors.Join(err, c.closeRequest(ctx, r))
}

// closeRequest updates the marker of r's used invite, removes the request
// files and records that both are done.
func (c *Club) closeRequest(ctx context.Context, r *issued) error {
	if r.closed.Valid {
		return nil
	}
	if err := errors.Join(c.publishInviteMarkerByID(ctx, r.inviteID), c.deleteRequest(ctx, r.deviceID)); err != nil {
		return err
	}
	_, err := c.db.ExecContext(ctx, `UPDATE sync_issued_checkpoints SET closed_at = ? WHERE device_id = ? AND checkpoint_id = ?`,
		db.FormatTime(c.Now().UTC()), r.deviceID, r.checkpointID)
	return err
}

// abandonIssued ends the approval of a device that was revoked before its
// checkpoint was uploaded. The code goes first; the record goes last, so an
// error in between is retried.
func (c *Club) abandonIssued(ctx context.Context, r *issued) error {
	if err := c.forgetCode(ctx, r); err != nil {
		return err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := c.useInvite(ctx, tx, r); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := c.closeRequest(ctx, r); err != nil {
		return err
	}
	return c.dropIssued(ctx, r)
}

// useInvite marks r's invite used and deletes the pinned request.
func (c *Club) useInvite(ctx context.Context, tx *sql.Tx, r *issued) error {
	if _, err := tx.ExecContext(ctx, `UPDATE sync_invites SET used_at = ?, used_by = ? WHERE invite_id = ? AND used_at IS NULL`,
		db.FormatTime(c.Now().UTC()), r.deviceID, r.inviteID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM sync_join_pins WHERE invite_id = ?`, r.inviteID)
	return err
}

// storeCheckpoint builds, signs and encrypts the checkpoint for r, naming
// ACL version v, and stores the ciphertext and the code in one transaction
// with the used invite and the deleted pin. r is updated.
func (c *Club) storeCheckpoint(ctx context.Context, r *issued, v *acl.Version, scopes map[db.Scope]checkpoint.Scope) error {
	n := 0
	for _, s := range db.Scopes {
		if !v.Perm(r.deviceID, s).CanRead() {
			continue
		}
		if _, ok := scopes[s]; !ok {
			return fmt.Errorf("club: checkpoint lacks the scope %s", s)
		}
		n++
	}
	if n != len(scopes) {
		return errors.New("club: checkpoint names a scope the device cannot read")
	}
	ts, err := c.tick(ctx)
	if err != nil {
		return err
	}
	nonce, err := checkpoint.NewNonce()
	if err != nil {
		return err
	}
	plain, err := checkpoint.Sign(&checkpoint.Checkpoint{
		ClubID: c.genesis.ClubID, RootSignPub: c.genesis.RootPub(), DeviceID: r.deviceID, RequestHash: r.requestHash,
		Author: c.dev.ID, CreatedHLC: ts.String(), Nonce: nonce,
		ACL: checkpoint.ACLRef{Version: v.ACL.Version, Hash: v.Sum}, Scopes: scopes,
	}, c.dev.Sign)
	if err != nil {
		return err
	}
	// The entry of v was built from the pinned request and signed by this
	// device, so its recipient is the one the safety code confirmed.
	ct, err := checkpoint.Encrypt(plain, v.Device(r.deviceID).AgeRecipient)
	if err != nil {
		return err
	}
	code, at := checkpoint.Code(plain), db.FormatTime(c.Now().UTC())

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE sync_issued_checkpoints SET ciphertext = ?, code = ?, acl_version = ?, acl_hash = ?, written_at = ?
		WHERE device_id = ? AND checkpoint_id = ? AND ciphertext IS NULL`, ct, code, v.ACL.Version, v.Hash(), at, r.deviceID, r.checkpointID)
	if err != nil {
		return err
	}
	if err := oneRow(res, "storing the checkpoint"); err != nil {
		return err
	}
	if err := c.useInvite(ctx, tx, r); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.ciphertext, r.aclVersion, r.aclHash = ct, v.ACL.Version, v.Hash()
	r.code, r.written = sql.NullString{String: code, Valid: true}, sql.NullString{String: at, Valid: true}
	return nil
}

// uploadCheckpoint creates the checkpoint file from the stored bytes and
// records it. After a crash between the two, the file is found with the same
// bytes. Other bytes at the path are left alone and reported once
// (ErrCheckpointReplaced): the receipt check then keeps the code back.
func (c *Club) uploadCheckpoint(ctx context.Context, r *issued) error {
	if r.uploaded.Valid {
		return nil
	}
	path := layout.CheckpointPath(r.deviceID, r.checkpointID)
	var replaced error
	err := c.tr.Create(ctx, path, r.ciphertext)
	if errors.Is(err, transport.ErrExists) {
		var have []byte
		have, err = c.tr.GetLimited(ctx, path, int64(len(r.ciphertext)))
		switch {
		case errors.Is(err, transport.ErrNotExist):
			// Deleted meanwhile, as the new device does once it is done.
			err = nil
		case errors.Is(err, transport.ErrTooLarge), err == nil && !bytes.Equal(have, r.ciphertext):
			err, replaced = nil, ErrCheckpointReplaced
		}
	}
	if err != nil {
		return fmt.Errorf("club: write enrollment checkpoint: %w", err)
	}
	at := db.FormatTime(c.Now().UTC())
	if _, err := c.db.ExecContext(ctx, `UPDATE sync_issued_checkpoints SET uploaded_at = ? WHERE device_id = ? AND checkpoint_id = ?`,
		at, r.deviceID, r.checkpointID); err != nil {
		return errors.Join(replaced, err)
	}
	r.uploaded = sql.NullString{String: at, Valid: true}
	return replaced
}

// ResumeCheckpoints finishes approvals that a crash or an error interrupted
// after their ACL version was published, and forgets the codes of revoked
// devices and those whose deadline has passed. An admin device calls it on
// every sync, after Refresh. An error with one device does not stop the
// others.
func (c *Club) ResumeCheckpoints(ctx context.Context, starts ScopeStarts) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blocked != "" {
		return ErrSyncBlocked
	}
	if !c.isAdmin(c.head()) {
		return nil
	}
	var all []*issued
	if err := scanAll(ctx, c.db, `SELECT `+issuedCols+` FROM sync_issued_checkpoints ORDER BY device_id`, func(r scanner) error {
		i, err := scanIssued(r)
		all = append(all, i)
		return err
	}); err != nil {
		return err
	}
	var errs []error
	for _, r := range all {
		var err error
		d := c.head().Device(r.deviceID)
		if r.uploaded.Valid && r.code.Valid {
			if d != nil && !d.Active() {
				err = c.forgetCode(ctx, r)
			} else if err = c.expireCode(ctx, r); errors.Is(err, ErrCodeExpired) {
				err = nil
			}
		}
		switch {
		case err != nil || r.closed.Valid && (r.uploaded.Valid || r.ciphertext != nil && !r.code.Valid):
			// Nothing left to do: uploaded, or never to be uploaded because
			// the deadline passed first.
		case d != nil:
			_, err = c.completeApproval(ctx, r, nil, starts)
		case r.uploaded.Valid || c.forked:
			// The version that admitted the device is not in the accepted
			// chain; during a fork the root key may still select it.
		default:
			// The ACL version was not written, or lost against a concurrent
			// one. While the request is still pinned, the admin can approve
			// it again under the planned id.
			var pinned int
			if err = c.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_join_pins WHERE device_id = ?`, r.deviceID).Scan(&pinned); err == nil && pinned == 0 {
				err = c.dropIssued(ctx, r)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("enrollment checkpoint of device %s: %w", r.deviceID, err))
		}
	}
	return errors.Join(errs...)
}

// expireCode returns ErrCodeExpired and forgets the code if r's deadline has
// passed: CodeReleasedWait after the first release, or CodeUnreleasedWait
// after writing without one.
func (c *Club) expireCode(ctx context.Context, r *issued) error {
	from, wait := r.written.String, CodeUnreleasedWait
	if r.released.Valid {
		from, wait = r.released.String, CodeReleasedWait
	}
	start, err := parseTime(from)
	if err != nil {
		return err
	}
	if c.Now().Before(start.Add(wait)) {
		return nil
	}
	if err := c.forgetCode(ctx, r); err != nil {
		return err
	}
	return ErrCodeExpired
}

func (c *Club) forgetCode(ctx context.Context, r *issued) error {
	_, err := c.db.ExecContext(ctx, `UPDATE sync_issued_checkpoints SET code = NULL WHERE device_id = ?`, r.deviceID)
	if err == nil {
		r.code = sql.NullString{}
	}
	return err
}

// releasable returns the record of deviceID if its code may still be shown
// under the current ACL and before the deadline. Callers hold c.mu.
func (c *Club) releasable(ctx context.Context, deviceID string) (*issued, error) {
	if c.blocked != "" {
		return nil, ErrSyncBlocked
	}
	head := c.head()
	if !c.isAdmin(head) {
		return nil, ErrNotAdmin
	}
	r, err := c.loadIssued(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, ErrNoCheckpointIssued
	}
	if d := head.Device(deviceID); d != nil && !d.Active() {
		return nil, ErrDeviceRevoked
	}
	if r.ciphertext == nil {
		return nil, ErrCheckpointPending
	}
	if r.aclVersion < 1 || r.aclVersion > uint64(len(c.chain)) || c.chain[r.aclVersion-1].Hash() != r.aclHash || head.Device(deviceID) == nil {
		return nil, ErrCheckpointSuperseded
	}
	if r.mismatches >= MaxReceiptMismatches {
		return nil, ErrReceiptRejected
	}
	if err := c.expireCode(ctx, r); err != nil {
		return nil, err
	}
	if !r.code.Valid {
		return nil, ErrCodeExpired
	}
	if !r.uploaded.Valid {
		return nil, ErrCheckpointPending
	}
	return r, nil
}

// ReleaseCheckpointCode returns the confirmation code of the checkpoint for
// deviceID, in two groups, if receipt is the one of the exact file this
// device wrote (ADR 0005, section 4): only then has the new device fixed
// that file, and the code may be read out. A receipt that does not match
// returns ErrReceiptMismatch and may be retyped; the third one returns
// ErrReceiptRejected, and the code is never shown.
func (c *Club) ReleaseCheckpointCode(ctx context.Context, deviceID, receipt string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, err := c.releasable(ctx, deviceID)
	if err != nil {
		return "", err
	}
	if !digitShape(receipt, checkpoint.ReceiptDigits) {
		return "", ErrBadReceiptFormat
	}
	if !checkpoint.MatchReceipt(checkpoint.Receipt(r.ciphertext), receipt) {
		res, err := c.db.ExecContext(ctx, `UPDATE sync_issued_checkpoints SET receipt_mismatches = receipt_mismatches + 1,
			  code = CASE WHEN receipt_mismatches + 1 >= ? THEN NULL ELSE code END
			WHERE device_id = ? AND receipt_mismatches = ?`, MaxReceiptMismatches, deviceID, r.mismatches)
		if err != nil {
			return "", err
		}
		if err := oneRow(res, "counting a receipt"); err != nil {
			return "", err
		}
		if n := r.mismatches + 1; n < MaxReceiptMismatches {
			return "", fmt.Errorf("%w (%d of %d attempts)", ErrReceiptMismatch, n, MaxReceiptMismatches)
		}
		return "", ErrReceiptRejected
	}
	// The release is recorded before the code is shown: the deadline counts
	// from it.
	if _, err := c.db.ExecContext(ctx, `UPDATE sync_issued_checkpoints SET released_at = ? WHERE device_id = ? AND released_at IS NULL`,
		db.FormatTime(c.Now().UTC()), deviceID); err != nil {
		return "", err
	}
	return checkpoint.FormatCode(r.code.String), nil
}

// ShowCheckpointCode returns the code of deviceID's checkpoint again after a
// matching receipt released it; it is always the code of the same file.
func (c *Club) ShowCheckpointCode(ctx context.Context, deviceID string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, err := c.releasable(ctx, deviceID)
	if err != nil {
		return "", err
	}
	if !r.released.Valid {
		return "", ErrCodeNotReleased
	}
	return checkpoint.FormatCode(r.code.String), nil
}

// --- Restore ------------------------------------------------------------------

// markIssued is a row of sync_issued_checkpoints.
type markIssued struct {
	DeviceID     string  `json:"device_id"`
	CheckpointID string  `json:"checkpoint_id"`
	InviteID     string  `json:"invite_id"`
	RequestHash  []byte  `json:"request_hash"`
	PlannedAt    string  `json:"planned_at"`
	ACLVersion   *int64  `json:"acl_version,omitempty"`
	ACLHash      *string `json:"acl_hash,omitempty"`
	Ciphertext   []byte  `json:"ciphertext,omitempty"`
	Code         *string `json:"code,omitempty"`
	WrittenAt    *string `json:"written_at,omitempty"`
	UploadedAt   *string `json:"uploaded_at,omitempty"`
	Mismatches   int     `json:"receipt_mismatches,omitempty"`
	ReleasedAt   *string `json:"released_at,omitempty"`
	ClosedAt     *string `json:"closed_at,omitempty"`
}

func readIssuedMarks(ctx context.Context, q queryer) ([]markIssued, error) {
	var out []markIssued
	err := scanAll(ctx, q, `SELECT device_id, checkpoint_id, invite_id, request_hash, planned_at, acl_version, acl_hash, ciphertext, code,
		  written_at, uploaded_at, receipt_mismatches, released_at, closed_at FROM sync_issued_checkpoints ORDER BY device_id`,
		func(r scanner) error {
			var m markIssued
			if err := r.Scan(&m.DeviceID, &m.CheckpointID, &m.InviteID, &m.RequestHash, &m.PlannedAt, &m.ACLVersion, &m.ACLHash,
				&m.Ciphertext, &m.Code, &m.WrittenAt, &m.UploadedAt, &m.Mismatches, &m.ReleasedAt, &m.ClosedAt); err != nil {
				return err
			}
			out = append(out, m)
			return nil
		})
	return out, err
}

// applyIssued carries the checkpoint records of the replaced database over.
// They win over the backup's: a backup from before the ciphertext was stored
// would otherwise build a second checkpoint, and one from before a mismatch
// would give a rejected receipt new attempts. Only in the same record, for
// the same file, does the backup add what the marks lack: more mismatches,
// or the code itself, which remembered marks do not hold. A record only the
// backup has is dropped, unless the backup is the newer state (its ACL chain
// is ahead).
func applyIssued(ctx context.Context, tx *sql.Tx, trusted, res *RestoreMarks) error {
	known := make([]any, 0, len(trusted.Issued))
	for _, m := range trusted.Issued {
		known = append(known, m.DeviceID)
		for _, r := range res.Issued {
			if r.DeviceID != m.DeviceID || r.CheckpointID != m.CheckpointID {
				continue
			}
			switch {
			case m.Ciphertext == nil && r.Ciphertext != nil:
				m = r
			case bytes.Equal(m.Ciphertext, r.Ciphertext):
				m.Mismatches = max(m.Mismatches, r.Mismatches)
				if trusted.remembered && m.Code == nil && m.Mismatches < MaxReceiptMismatches {
					m.Code = r.Code
				}
			}
		}
		if m.Mismatches >= MaxReceiptMismatches {
			m.Code = nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO sync_issued_checkpoints (device_id, checkpoint_id, invite_id, request_hash,
			  planned_at, acl_version, acl_hash, ciphertext, code, written_at, uploaded_at, receipt_mismatches, released_at, closed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, m.DeviceID, m.CheckpointID, m.InviteID, m.RequestHash, m.PlannedAt, m.ACLVersion,
			m.ACLHash, blob(m.Ciphertext), m.Code, m.WrittenAt, m.UploadedAt, m.Mismatches, m.ReleasedAt, m.ClosedAt); err != nil {
			return err
		}
	}
	if res.ACLVersion > trusted.ACLVersion {
		return nil
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM sync_issued_checkpoints WHERE device_id NOT IN (SELECT value FROM json_each(?))`, jsonList(known))
	return err
}
