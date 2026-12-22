package club

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file is the second step of the new device's side of the enrollment
// checkpoint (ADR 0005, sections 4, 5, 7 and 8): the confirmation code
// (check 3), the checks of the fixed plaintext against the pinned genesis
// and the ACL chain (checks 4 to 6) and pinning. Only pinning ends the
// status "joining"; until then Refresh fetches no scope keys and the engine
// reads no segments or snapshots. A failed join removes the local club state
// like a rejection (§17.2).

// Reasons why a join failed at or after the code, as stored in
// sync_club.join_failed (see the reasons in checkpointrecv.go).
const (
	// JoinFailedWrongCode: MaxCodeAttempts wrong codes. Security warning.
	JoinFailedWrongCode = "wrong_code"
	// JoinFailedCodeExpired: no matching code within CheckpointCodeWait of
	// fixing the file.
	JoinFailedCodeExpired = "code_expired"
	// JoinFailedOtherClub: club_id or root_sign_pub of the checkpoint differ
	// from the genesis pinned when joining (check 4): the folder showed
	// another club. Security warning.
	JoinFailedOtherClub = "other_club"
	// JoinFailedACL: a different file at the checkpoint's ACL version, or a
	// chain to it that does not verify (check 5). Security warning.
	JoinFailedACL = "acl_mismatch"
	// JoinFailedNotAdmitted: in the checkpoint's ACL version the device,
	// the author, the signature or the scopes do not match (check 6).
	// Security warning.
	JoinFailedNotAdmitted = "not_admitted"
	// JoinFailedOutdatedRequest: the request was sent by an app before the
	// checkpoint; its hash is unknown, so no checkpoint can ever be checked.
	// The device joins again with a new request.
	JoinFailedOutdatedRequest = "outdated_request"
)

// CheckpointCodeWait is how long after fixing a file the device accepts its
// code (ADR 0005, section 4).
const CheckpointCodeWait = 14 * 24 * time.Hour

// MaxCodeAttempts is the number of wrong codes after which the join fails.
const MaxCodeAttempts = 3

var (
	// ErrNoCheckpointFixed is returned for a code typed before a checkpoint
	// file is fixed: no code is accepted then (ADR 0005, section 4).
	ErrNoCheckpointFixed = errors.New("club: no checkpoint file received yet; no code is accepted")
	// ErrBadCodeFormat is returned for typed text that is not eight digits
	// (spaces and hyphens aside). It consumes no attempt.
	ErrBadCodeFormat = errors.New("club: a confirmation code has eight digits")
	// ErrJoinFailed matches every JoinFailedError.
	ErrJoinFailed = errors.New("club: the join failed")
)

// JoinFailedError is returned when the join failed (ADR 0005, section 7).
// The local club state has been removed, as after a rejection; the device is
// no longer part of a club. The admin has to revoke this device; a new join
// needs a new invitation.
type JoinFailedError struct {
	Reason          string
	SecurityWarning bool
}

func (e *JoinFailedError) Error() string { return "club: the join failed: " + e.Reason }

// Is makes errors.Is(err, ErrJoinFailed) true.
func (e *JoinFailedError) Is(target error) bool { return target == ErrJoinFailed }

// JoinStep moves a joining device on after a Refresh: it receives and fixes
// the checkpoint file (ReceiveCheckpoint), fails the join when no code was
// typed within CheckpointCodeWait of fixing, and pins a checkpoint whose code
// matched once the ACL version it names is there. A failed join removes the
// local club state and returns a *JoinFailedError.
func (c *Club) JoinStep(ctx context.Context) (*CheckpointStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.requireJoining(); err != nil {
		return nil, err
	}
	out, err := c.receiveCheckpoint(ctx)
	if errors.Is(err, ErrNoJoinRequestHash) {
		out, err = c.failJoin(ctx, JoinFailedOutdatedRequest)
	}
	if err != nil {
		return nil, err
	}
	if out.State == CheckpointFixed || out.State == CheckpointConfirmed {
		st, err := c.readReceiveState(ctx)
		if err != nil {
			return nil, err
		}
		if st.codeOK.Valid {
			out, err = c.pin(ctx, st)
		} else {
			out, err = c.checkCodeWait(ctx, st)
		}
		if err != nil {
			return nil, err
		}
	}
	return c.settle(ctx, out)
}

// EnterCheckpointCode checks the confirmation code the new member typed
// against the fixed file (check 3), in constant time. A wrong code costs one
// attempt and returns the status with WrongCode and the attempts left; after
// MaxCodeAttempts wrong codes, or CheckpointCodeWait after fixing, the join
// fails. A matching code is recorded and checks 4 to 6 run on the fixed
// plaintext; if they pass, the checkpoint is pinned (CheckpointPinned) and
// the device is a member. If the ACL version is not there yet, the status
// is CheckpointConfirmed and JoinStep pins later. A failed join removes the
// local club state and returns a *JoinFailedError.
func (c *Club) EnterCheckpointCode(ctx context.Context, typed string) (*CheckpointStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.requireJoining(); err != nil {
		return nil, err
	}
	if !codeShape(typed) {
		return nil, ErrBadCodeFormat
	}
	st, err := c.readReceiveState(ctx)
	if errors.Is(err, ErrNoJoinRequestHash) {
		out, err := c.failJoin(ctx, JoinFailedOutdatedRequest)
		if err != nil {
			return nil, err
		}
		return c.settle(ctx, out)
	}
	if err != nil {
		return nil, err
	}
	switch {
	case st.failed.Valid || st.pinned.Valid:
		out, err := st.status()
		if err != nil {
			return nil, err
		}
		return c.settle(ctx, out)
	case !st.path.Valid:
		return nil, ErrNoCheckpointFixed
	case st.codeOK.Valid:
		out, err := c.pin(ctx, st)
		if err != nil {
			return nil, err
		}
		return c.settle(ctx, out)
	}
	if out, err := c.checkCodeWait(ctx, st); err != nil || out.State == CheckpointFailed {
		if err != nil {
			return nil, err
		}
		return c.settle(ctx, out)
	}
	if st.attempts >= MaxCodeAttempts {
		out, err := c.failJoin(ctx, JoinFailedWrongCode)
		if err != nil {
			return nil, err
		}
		return c.settle(ctx, out)
	}

	// Check 3. MatchCode compares in constant time.
	if !checkpoint.MatchCode(checkpoint.Code(st.plaintext), typed) {
		res, err := c.db.ExecContext(ctx, `UPDATE sync_club SET checkpoint_code_attempts = checkpoint_code_attempts + 1
			WHERE id = 1 AND checkpoint_code_attempts = ? AND checkpoint_code_ok_at IS NULL AND join_failed IS NULL`, st.attempts)
		if err != nil {
			return nil, err
		}
		if err := oneRow(res, "counting a wrong code"); err != nil {
			return nil, err
		}
		if st.attempts+1 >= MaxCodeAttempts {
			out, err := c.failJoin(ctx, JoinFailedWrongCode)
			if err != nil {
				return nil, err
			}
			return c.settle(ctx, out)
		}
		return &CheckpointStatus{State: CheckpointFixed, Receipt: st.receipt.String,
			AttemptsLeft: MaxCodeAttempts - st.attempts - 1, WrongCode: true}, nil
	}
	at := db.FormatTime(c.Now().UTC())
	res, err := c.db.ExecContext(ctx, `UPDATE sync_club SET checkpoint_code_ok_at = ?
		WHERE id = 1 AND checkpoint_path = ? AND checkpoint_code_ok_at IS NULL AND join_failed IS NULL`, at, st.path.String)
	if err != nil {
		return nil, err
	}
	if err := oneRow(res, "accepting the code"); err != nil {
		return nil, err
	}
	st.codeOK = sql.NullString{String: at, Valid: true}
	out, err := c.pin(ctx, st)
	if err != nil {
		return nil, err
	}
	return c.settle(ctx, out)
}

// codeShape reports whether typed is eight digits once spaces and hyphens
// are removed.
func codeShape(typed string) bool { return digitShape(typed, checkpoint.CodeDigits) }

// digitShape is codeShape for want digits.
func digitShape(typed string, want int) bool {
	n := 0
	for _, r := range typed {
		switch {
		case r == ' ' || r == '-':
		case r >= '0' && r <= '9':
			n++
		default:
			return false
		}
	}
	return n == want
}

// checkCodeWait fails the join when no matching code was typed within
// CheckpointCodeWait of fixing the file. Otherwise it returns the stored
// status.
func (c *Club) checkCodeWait(ctx context.Context, st *receiveState) (*CheckpointStatus, error) {
	fixed, ok := db.ParseTime(st.fixedAt.String)
	if !ok {
		return nil, fmt.Errorf("club: stored fixing time %q", st.fixedAt.String)
	}
	if !c.Now().UTC().Before(fixed.Add(CheckpointCodeWait)) {
		return c.failJoin(ctx, JoinFailedCodeExpired)
	}
	return st.status()
}

// pin runs checks 4 to 6 of ADR 0005 section 5 on the fixed plaintext of a
// checkpoint whose code matched, in order, and pins it if all pass. The
// signature is verified here, with the key of the author in the ACL version
// the checkpoint names: nothing is pinned without it. If that ACL version
// is not in the accepted chain yet, the device waits (CheckpointConfirmed).
func (c *Club) pin(ctx context.Context, st *receiveState) (*CheckpointStatus, error) {
	file, err := checkpoint.Open(st.plaintext)
	if err != nil {
		return nil, fmt.Errorf("club: stored checkpoint: %w", err)
	}
	cp := file.Checkpoint

	// Check 4: the genesis pinned at Join.
	if cp.ClubID != c.genesis.ClubID || !bytes.Equal(cp.RootSignPub, c.genesis.RootPub()) {
		return c.failJoin(ctx, JoinFailedOtherClub)
	}

	// Check 5: the accepted chain (§8.2, verified from club.json on) reaches
	// acl.version, and that version has exactly the named bytes.
	have := uint64(len(c.chain))
	if c.fork != nil && (have < cp.ACL.Version || c.chain[cp.ACL.Version-1].Sum != cp.ACL.Hash) {
		// The root key may still select the branch the checkpoint names
		// (§8.3).
		return &CheckpointStatus{State: CheckpointConfirmed}, nil
	}
	if have < cp.ACL.Version {
		if have == cp.ACL.Version-1 && c.aclSeen[cp.ACL.Hash] == cp.ACL.Version {
			// The named file is in the folder but does not verify as the
			// successor of the accepted chain.
			return c.failJoin(ctx, JoinFailedACL)
		}
		return &CheckpointStatus{State: CheckpointConfirmed}, nil
	}
	v := c.chain[cp.ACL.Version-1]
	if v.Sum != cp.ACL.Hash {
		return c.failJoin(ctx, JoinFailedACL)
	}

	// Check 6: device, author, signature and scopes in that version.
	if !c.admits(v, file) {
		return c.failJoin(ctx, JoinFailedNotAdmitted)
	}

	// The completion note (ADR 0005, section 3) is built once, here, and
	// stored with the pin.
	note, _, err := c.buildNote(st.path.String, st.fileHash, true)
	if err != nil {
		return nil, err
	}

	// Pin: body and author with the time, the note, and the status the head
	// gives, in one statement. The highest accepted ACL version and hash are
	// the head's, which Refresh stored and which is at or beyond acl.version.
	status := StatusMember
	if d := c.head().Device(c.dev.ID); d == nil || !d.Active() {
		status = StatusRevoked
	}
	res, err := c.db.ExecContext(ctx, `UPDATE sync_club SET checkpoint_pinned_at = ?, checkpoint_body = ?, checkpoint_author = ?, checkpoint_done = ?, status = ?
		WHERE id = 1 AND status = ? AND checkpoint_code_ok_at IS NOT NULL AND checkpoint_pinned_at IS NULL AND join_failed IS NULL`,
		db.FormatTime(c.Now().UTC()), file.Body, cp.Author, note, status, StatusJoining)
	if err != nil {
		return nil, err
	}
	if err := oneRow(res, "pinning"); err != nil {
		return nil, err
	}
	c.status, c.awaitsCheckpoint = status, false

	// The first attempt to write the note follows pinning directly; scope
	// keys are unwrapped only on the next Refresh. Unwrapping waits for this
	// attempt, not for its success: a failure is retried on every sync
	// (FinishJoin), and the checkpoint is pinned either way.
	_ = c.finishJoin(ctx, true)
	return &CheckpointStatus{State: CheckpointPinned}, nil
}

// admits runs check 6 on v, the ACL version the checkpoint names: this
// device is active with its own keys, the author is an active device with rw
// on admin, the signature verifies with the author's key, and the scopes are
// exactly those the device's role can read.
func (c *Club) admits(v *acl.Version, file *checkpoint.File) bool {
	cp := file.Checkpoint
	d := v.Device(c.dev.ID)
	if d == nil || !d.Active() || d.SignPub != c.dev.SignPubB64() || d.AgeRecipient != c.dev.AgeRecipient() {
		return false
	}
	a := v.Device(cp.Author)
	if a == nil || !a.Active() || !v.IsAdmin(cp.Author) {
		return false
	}
	pub, err := wire.ParsePublicKey(a.SignPub)
	if err != nil || file.Verify(pub) != nil {
		return false
	}
	n := 0
	for _, s := range db.Scopes {
		_, named := cp.Scopes[s]
		if named != v.Perm(c.dev.ID, s).CanRead() {
			return false
		}
		if named {
			n++
		}
	}
	return n == len(cp.Scopes)
}

// settle removes the local club state of a failed join and returns a
// *JoinFailedError; any other status is returned as it is.
func (c *Club) settle(ctx context.Context, st *CheckpointStatus) (*CheckpointStatus, error) {
	if st.State != CheckpointFailed {
		return st, nil
	}
	if err := c.leave(ctx); err != nil {
		return nil, err
	}
	return st, &JoinFailedError{Reason: st.Reason, SecurityWarning: st.SecurityWarning}
}

// checkPinnedChain is the rollback protection of a device that pinned its
// checkpoint at ACL version pinned with hash sum (§8.4, ADR 0005 section 7):
// the new chain must hold exactly that version. A chain that leaves it is
// accepted only when a version after the fork with the accepted chain is
// signed by the root key, the fork resolution of §8.3. Once such a
// resolution was accepted, the accepted chain is the reference below the
// pinned version. Versions above the pinned one follow the rules every
// device follows.
//
// Rollback protection does not rest on this check but on acl.Resolve:
// refresh always passes it the stored acl_hash as the accepted version and
// the whole of sync_acl as candidates, and it refuses a chain that leaves
// that version without a root-signed decision, or that lacks it. This check
// only holds the pinned version against the result.
func checkPinnedChain(accepted, chain []*acl.Version, pinned uint64, sum [32]byte) error {
	if uint64(len(chain)) < pinned || chain[pinned-1].Sum == sum {
		return nil
	}
	for i := range min(pinned, uint64(len(accepted))) {
		if chain[i].Sum == accepted[i].Sum {
			continue
		}
		for _, v := range chain[i+1:] {
			if v.ACL.Author == acl.AuthorRoot {
				return nil
			}
		}
		return fmt.Errorf("%w: ACL version %d differs from the accepted one and no root-signed version selects it", acl.ErrRollback, i+1)
	}
	// The accepted chain left the pinned version through a root-signed
	// resolution before, and the new chain keeps it. The resolution may have
	// led to a chain that ended below the pinned version.
	if uint64(len(accepted)) >= pinned || slices.ContainsFunc(accepted, func(v *acl.Version) bool {
		return v.ACL.Version > 1 && v.Author == acl.AuthorRoot
	}) {
		return nil
	}
	return fmt.Errorf("%w: no accepted chain up to the pinned ACL version %d", acl.ErrRollback, pinned)
}

// pinnedACL returns the ACL version and hash of the pinned checkpoint body.
func pinnedACL(body []byte) (uint64, [32]byte, error) {
	cp, err := checkpoint.DecodeBody(body)
	if err != nil {
		return 0, [32]byte{}, fmt.Errorf("club: pinned checkpoint: %w", err)
	}
	return cp.ACL.Version, cp.ACL.Hash, nil
}

// PinnedCheckpoint returns the enrollment checkpoint this device pinned
// (ADR 0005, section 5), from which the engine starts the scopes it names
// (section 6); nil if the device pinned none (it created the club, recovered
// with the root key, joined before the checkpoint, or is still joining).
func (c *Club) PinnedCheckpoint(ctx context.Context) (*checkpoint.Checkpoint, error) {
	var body []byte
	err := c.db.QueryRowContext(ctx, `SELECT checkpoint_body FROM sync_club WHERE id = 1 AND checkpoint_pinned_at IS NOT NULL`).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cp, err := checkpoint.DecodeBody(body)
	if err != nil {
		return nil, fmt.Errorf("club: pinned checkpoint: %w", err)
	}
	return cp, nil
}
