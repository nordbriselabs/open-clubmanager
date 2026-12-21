package club

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file is the first step of the new device's side of the enrollment
// checkpoint (ADR 0005, sections 4, 5, 7 and 8): it finds the one checkpoint
// file in checkpoints/<own device_id>/, runs checks 1 and 2 and fixes that
// file before any confirmation code can be accepted. After fixing, only the
// local copy is used; the folder is only watched for the deviations of
// section 7. The code, checks 3 to 6 and pinning are in checkpointpin.go.

// States of receiving the checkpoint (CheckpointStatus.State).
const (
	// CheckpointWaiting: no checkpoint file yet. No receipt, no code.
	CheckpointWaiting = "waiting"
	// CheckpointTransferring: a file failed the size, decryption or framing
	// check and is read again later ("Datei wird noch übertragen").
	CheckpointTransferring = "transferring"
	// CheckpointFixed: one file is fixed; its receipt can be shown.
	CheckpointFixed = "fixed"
	// CheckpointConfirmed: the code matched the fixed file; checks 4 to 6
	// wait for the ACL version the checkpoint names.
	CheckpointConfirmed = "confirmed"
	// CheckpointPinned: the checkpoint is pinned; the device left "joining".
	CheckpointPinned = "pinned"
	// CheckpointFailed: the join fails (ADR 0005, section 7), for Reason.
	CheckpointFailed = "failed"
)

// Reasons why a join failed while receiving the checkpoint, as stored in
// sync_club.join_failed. All but JoinFailedNoCheckpoint come with a security
// warning.
const (
	// JoinFailedSeveralFiles: more than one checkpoint file before a file
	// was fixed.
	JoinFailedSeveralFiles = "several_files"
	// JoinFailedUnreadable: size, decryption or framing still failed after
	// the last re-read.
	JoinFailedUnreadable = "unreadable"
	// JoinFailedInvalid: a complete, decryptable file with a wrong body,
	// type, v, device_id or request_hash.
	JoinFailedInvalid = "invalid"
	// JoinFailedSwapped: after fixing, another checkpoint name, a second
	// file or other bytes at the fixed path.
	JoinFailedSwapped = "swapped"
	// JoinFailedNoCheckpoint: no file could be fixed within
	// CheckpointFileWait of first seeing the device active.
	JoinFailedNoCheckpoint = "no_checkpoint"
)

// CheckpointFileWait is how long a device that sees itself active waits for
// a checkpoint file it can fix (ADR 0005, section 7).
const CheckpointFileWait = 14 * 24 * time.Hour

// DefaultCheckpointRereads are the waits between the reads of a file that
// failed the size, decryption or framing check: read again after 1, 2, 4, 8
// and 16 minutes, then the join fails.
var DefaultCheckpointRereads = []time.Duration{
	1 * time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute,
}

// ErrNoJoinRequestHash is returned when this device has no stored join
// request to check a checkpoint against: it created its club, or it joined
// with an app before the checkpoint.
var ErrNoJoinRequestHash = errors.New("club: no join request of this device to check a checkpoint against")

// CheckpointStatus is the state of receiving the checkpoint.
type CheckpointStatus struct {
	State string
	// Receipt is the four-digit receipt of the fixed file, set only in
	// CheckpointFixed.
	Receipt string
	// Reason is set only in CheckpointFailed.
	Reason string
	// SecurityWarning is set for the failures that an honest admin and an
	// honest folder do not cause.
	SecurityWarning bool
	// NextRead is when a file is read again, set only in
	// CheckpointTransferring.
	NextRead time.Time
	// Approved is set in CheckpointWaiting once an ACL version lists this
	// device active: the admin approved it, so a checkpoint is due. If none
	// comes, the admin's app may predate the checkpoint (ADR 0005,
	// section 9): it has to be updated, and this device revoked and
	// invited again.
	Approved bool
	// AttemptsLeft is the number of codes that may still be typed, set in
	// CheckpointFixed.
	AttemptsLeft int
	// WrongCode is set by EnterCheckpointCode when the typed code did not
	// match ("Code passt nicht").
	WrongCode bool
}

// receiveState is the stored state of receiving the checkpoint.
type receiveState struct {
	requestHash []byte
	activeSeen  sql.NullString
	path        sql.NullString
	fileHash    []byte
	receipt     sql.NullString
	rereadPath  sql.NullString
	rereadCount int
	rereadAt    sql.NullString
	failed      sql.NullString
	plaintext   []byte
	fixedAt     sql.NullString
	attempts    int
	codeOK      sql.NullString
	pinned      sql.NullString
}

func (c *Club) readReceiveState(ctx context.Context) (*receiveState, error) {
	return readReceiveState(ctx, c.db)
}

func readReceiveState(ctx context.Context, q queryer) (*receiveState, error) {
	st := &receiveState{}
	err := q.QueryRowContext(ctx, `SELECT join_request_hash, join_active_seen_at, checkpoint_path, checkpoint_file_hash,
		checkpoint_receipt, checkpoint_reread_path, checkpoint_reread_count, checkpoint_reread_at, join_failed,
		checkpoint_plaintext, checkpoint_fixed_at, checkpoint_code_attempts, checkpoint_code_ok_at, checkpoint_pinned_at
		FROM sync_club WHERE id = 1`).
		Scan(&st.requestHash, &st.activeSeen, &st.path, &st.fileHash, &st.receipt, &st.rereadPath, &st.rereadCount, &st.rereadAt, &st.failed,
			&st.plaintext, &st.fixedAt, &st.attempts, &st.codeOK, &st.pinned)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoClub
	}
	if err != nil {
		return nil, err
	}
	if len(st.requestHash) != sha256.Size {
		return nil, ErrNoJoinRequestHash
	}
	return st, nil
}

func (st *receiveState) status() (*CheckpointStatus, error) {
	switch {
	case st.failed.Valid:
		return failedStatus(st.failed.String), nil
	case st.pinned.Valid:
		return &CheckpointStatus{State: CheckpointPinned}, nil
	case st.codeOK.Valid:
		return &CheckpointStatus{State: CheckpointConfirmed}, nil
	case st.path.Valid:
		return &CheckpointStatus{State: CheckpointFixed, Receipt: st.receipt.String, AttemptsLeft: max(MaxCodeAttempts-st.attempts, 0)}, nil
	case st.rereadPath.Valid:
		at, ok := db.ParseTime(st.rereadAt.String)
		if !ok {
			return nil, fmt.Errorf("club: stored re-read time %q", st.rereadAt.String)
		}
		return &CheckpointStatus{State: CheckpointTransferring, NextRead: at}, nil
	}
	return &CheckpointStatus{State: CheckpointWaiting, Approved: st.activeSeen.Valid}, nil
}

func failedStatus(reason string) *CheckpointStatus {
	warn := true
	switch reason {
	case JoinFailedNoCheckpoint, JoinFailedCodeExpired, JoinFailedOutdatedRequest:
		warn = false
	}
	return &CheckpointStatus{State: CheckpointFailed, Reason: reason, SecurityWarning: warn}
}

// StoredCheckpointStatus is CheckpointStatus read from conn without the
// club's lock, so a status display never waits for a running sync.
func StoredCheckpointStatus(ctx context.Context, conn *sql.DB) (*CheckpointStatus, error) {
	st, err := readReceiveState(ctx, conn)
	if err != nil {
		return nil, err
	}
	return st.status()
}

// CheckpointStatus returns the stored state of receiving the checkpoint
// without reading the folder. The receipt is there only once a file is
// fixed.
func (c *Club) CheckpointStatus(ctx context.Context) (*CheckpointStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, err := c.readReceiveState(ctx)
	if err != nil {
		return nil, err
	}
	return st.status()
}

// ReceiveCheckpoint is one step of receiving the checkpoint on a joining
// device (ADR 0005, sections 4, 5 and 7). Before a file is fixed it lists
// checkpoints/<own device_id>/ and, for exactly one checkpoint file, runs
// checks 1 and 2 in order and fixes the file: the SHA-256 of its exact
// ciphertext, its path, its decrypted plaintext and its receipt are stored
// together. After that it only watches the folder for another checkpoint
// name or other bytes at the fixed path. A failed join stays failed.
//
// The caller refreshes the ACL first, so the step can note when the device
// first sees itself active. Only a joining device receives a checkpoint:
// a member or revoked device gets ErrNotJoining and never stores a failed
// join. Other errors are returned for storage and database failures only;
// they change no state, except that the time the device first saw itself
// active, which is true whatever the folder holds, may already be stored.
func (c *Club) ReceiveCheckpoint(ctx context.Context) (*CheckpointStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.requireJoining(); err != nil {
		return nil, err
	}
	return c.receiveCheckpoint(ctx)
}

// requireJoining checks that this device has a club, may use the storage,
// is joining and has a checkpoint to pin. A device without that duty (it
// created the club, recovered with the root key or joined before the
// checkpoint) gets ErrNotJoining: a join step never fails its join and so
// never removes its local club state. Callers hold c.mu.
func (c *Club) requireJoining() error {
	if c.status == "" {
		return ErrNoClub
	}
	if c.blocked != "" {
		return ErrSyncBlocked
	}
	if c.status != StatusJoining || !c.awaitsCheckpoint {
		return ErrNotJoining
	}
	return nil
}

// receiveCheckpoint is ReceiveCheckpoint. Callers hold c.mu and checked
// requireJoining.
func (c *Club) receiveCheckpoint(ctx context.Context) (*CheckpointStatus, error) {
	st, err := c.readReceiveState(ctx)
	if err != nil {
		return nil, err
	}
	if st.failed.Valid || st.pinned.Valid {
		return st.status()
	}
	if st.path.Valid {
		return c.watchFixed(ctx, st)
	}

	now := c.Now().UTC()
	if !st.activeSeen.Valid && c.seenActive() {
		at := db.FormatTime(now)
		if _, err := c.db.ExecContext(ctx, `UPDATE sync_club SET join_active_seen_at = ? WHERE id = 1 AND join_active_seen_at IS NULL`, at); err != nil {
			return nil, err
		}
		st.activeSeen = sql.NullString{String: at, Valid: true}
	}
	if st.activeSeen.Valid {
		seen, ok := db.ParseTime(st.activeSeen.String)
		if !ok {
			return nil, fmt.Errorf("club: stored active time %q", st.activeSeen.String)
		}
		if !now.Before(seen.Add(CheckpointFileWait)) {
			return c.failJoin(ctx, JoinFailedNoCheckpoint)
		}
	}

	files, err := c.checkpointFiles(ctx)
	if err != nil {
		return nil, err
	}
	if len(files) > 1 {
		return c.failJoin(ctx, JoinFailedSeveralFiles)
	}

	if st.rereadPath.Valid {
		// Only the path read first is a candidate; another name is a second
		// checkpoint file.
		if len(files) == 1 && files[0].Path != st.rereadPath.String {
			return c.failJoin(ctx, JoinFailedSeveralFiles)
		}
		next, ok := db.ParseTime(st.rereadAt.String)
		if !ok {
			return nil, fmt.Errorf("club: stored re-read time %q", st.rereadAt.String)
		}
		if now.Before(next) {
			return &CheckpointStatus{State: CheckpointTransferring, NextRead: next}, nil
		}
		if len(files) == 0 {
			// The file is gone: this read fails like an incomplete one.
			return c.rereadLater(ctx, st, st.rereadPath.String, now)
		}
	} else if len(files) == 0 {
		return &CheckpointStatus{State: CheckpointWaiting, Approved: st.activeSeen.Valid}, nil
	}
	return c.checkAndFix(ctx, st, files[0], now)
}

// checkpointFiles lists the files in checkpoints/<own device_id>/ whose
// names are exactly 32 lowercase hex characters plus ".ckp". Every other
// name is ignored (§6).
func (c *Club) checkpointFiles(ctx context.Context) ([]transport.FileInfo, error) {
	all, err := c.tr.List(ctx, layout.CheckpointDir(c.dev.ID))
	if err != nil {
		return nil, err
	}
	var out []transport.FileInfo
	for _, f := range all {
		if e, ok := layout.Parse(f.Path); ok && e.Kind == layout.KindCheckpoint && e.DeviceID == c.dev.ID {
			out = append(out, f)
		}
	}
	return out, nil
}

// seenActive reports whether an accepted ACL version lists this device
// active.
func (c *Club) seenActive() bool {
	for _, v := range c.chain {
		if d := v.Device(c.dev.ID); d != nil && d.Active() {
			return true
		}
	}
	return false
}

// checkAndFix runs checks 1 and 2 of ADR 0005 section 5 on f, stopping at
// the first failure, and fixes the file if both pass.
func (c *Club) checkAndFix(ctx context.Context, st *receiveState, f transport.FileInfo, now time.Time) (*CheckpointStatus, error) {
	// Check 1: size before download, decryption, framing and exact length,
	// strict decoder, type and v.
	if err := checkpoint.CheckSize(f.Size); err != nil {
		return c.rereadLater(ctx, st, f.Path, now)
	}
	ct, err := c.tr.GetLimited(ctx, f.Path, checkpoint.MaxFileSize)
	if errors.Is(err, transport.ErrTooLarge) || errors.Is(err, transport.ErrNotExist) {
		return c.rereadLater(ctx, st, f.Path, now)
	}
	if err != nil {
		return nil, err
	}
	plain, err := checkpoint.Decrypt(ct, c.dev.Age)
	if errors.Is(err, checkpoint.ErrTooLarge) || errors.Is(err, checkpoint.ErrDecrypt) || errors.Is(err, checkpoint.ErrFraming) {
		return c.rereadLater(ctx, st, f.Path, now)
	}
	if err != nil {
		return nil, err
	}
	file, err := checkpoint.Open(plain)
	if errors.Is(err, checkpoint.ErrFraming) {
		return c.rereadLater(ctx, st, f.Path, now)
	}
	if errors.Is(err, checkpoint.ErrMalformed) {
		return c.failJoin(ctx, JoinFailedInvalid)
	}
	if err != nil {
		return nil, err
	}
	// Check 2: the checkpoint is for this device and this request.
	if file.Checkpoint.DeviceID != c.dev.ID || !bytes.Equal(file.Checkpoint.RequestHash[:], st.requestHash) {
		return c.failJoin(ctx, JoinFailedInvalid)
	}

	// Fix: hash, path, plaintext and receipt in one statement, and only if
	// nothing was fixed or failed meanwhile.
	sum := sha256.Sum256(ct)
	receipt := checkpoint.Receipt(ct)
	res, err := c.db.ExecContext(ctx, `UPDATE sync_club SET checkpoint_path = ?, checkpoint_file_hash = ?, checkpoint_plaintext = ?,
		checkpoint_receipt = ?, checkpoint_fixed_at = ?, checkpoint_reread_path = NULL, checkpoint_reread_count = 0, checkpoint_reread_at = NULL
		WHERE id = 1 AND checkpoint_path IS NULL AND join_failed IS NULL`,
		f.Path, sum[:], plain, receipt, db.FormatTime(now))
	if err != nil {
		return nil, err
	}
	if err := oneRow(res, "fixing"); err != nil {
		return nil, err
	}
	return &CheckpointStatus{State: CheckpointFixed, Receipt: receipt, AttemptsLeft: MaxCodeAttempts}, nil
}

// oneRow checks that an update of the checkpoint state changed exactly the
// one row of sync_club.
func oneRow(res sql.Result, what string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("club: checkpoint state changed while %s (%d rows)", what, n)
	}
	return nil
}

// rereadLater records a failed size, decryption or framing check of path.
// The file may still be syncing: it is read again after the next wait of
// the schedule, without consuming a code attempt. After the last re-read
// the join fails.
func (c *Club) rereadLater(ctx context.Context, st *receiveState, path string, now time.Time) (*CheckpointStatus, error) {
	waits := c.CheckpointRereads
	if waits == nil {
		waits = DefaultCheckpointRereads
	}
	failures := 1
	if st.rereadPath.Valid && st.rereadPath.String == path {
		failures = st.rereadCount + 1
	}
	if failures > len(waits) {
		return c.failJoin(ctx, JoinFailedUnreadable)
	}
	next := now.Add(waits[failures-1])
	res, err := c.db.ExecContext(ctx, `UPDATE sync_club SET checkpoint_reread_path = ?, checkpoint_reread_count = ?, checkpoint_reread_at = ?
		WHERE id = 1 AND checkpoint_path IS NULL AND join_failed IS NULL`,
		path, failures, db.FormatTime(next))
	if err != nil {
		return nil, err
	}
	if err := oneRow(res, "recording a re-read"); err != nil {
		return nil, err
	}
	return &CheckpointStatus{State: CheckpointTransferring, NextRead: next}, nil
}

// watchFixed checks the folder after a file was fixed. The fixed file stays
// the only candidate: another checkpoint name or other bytes at the fixed
// path fail the join. A fixed file that only disappears changes nothing.
func (c *Club) watchFixed(ctx context.Context, st *receiveState) (*CheckpointStatus, error) {
	files, err := c.checkpointFiles(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.Path != st.path.String {
			return c.failJoin(ctx, JoinFailedSwapped)
		}
		if checkpoint.CheckSize(f.Size) != nil {
			return c.failJoin(ctx, JoinFailedSwapped)
		}
		ct, err := c.tr.GetLimited(ctx, f.Path, checkpoint.MaxFileSize)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if errors.Is(err, transport.ErrTooLarge) {
			return c.failJoin(ctx, JoinFailedSwapped)
		}
		if err != nil {
			return nil, err
		}
		if sum := sha256.Sum256(ct); !bytes.Equal(sum[:], st.fileHash) {
			return c.failJoin(ctx, JoinFailedSwapped)
		}
	}
	return st.status()
}

// failJoin stores that the join failed, for reason. The first stored
// reason stays. Deleting the local club state is left to the join flow.
func (c *Club) failJoin(ctx context.Context, reason string) (*CheckpointStatus, error) {
	if _, err := c.db.ExecContext(ctx, `UPDATE sync_club SET join_failed = ? WHERE id = 1 AND join_failed IS NULL`, reason); err != nil {
		return nil, err
	}
	var stored string
	if err := c.db.QueryRowContext(ctx, `SELECT join_failed FROM sync_club WHERE id = 1`).Scan(&stored); err != nil {
		return nil, err
	}
	return failedStatus(stored), nil
}
