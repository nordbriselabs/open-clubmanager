package club

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file implements the safety code with commitment and admin challenge
// of ADR 0006 (docs/sync-protocol.md §17.2 steps 3 and 4):
//
//  1. The new device commits to a secret nonce n_N in its signed request.
//  2. The admin device pins the request and only then draws n_A and writes
//     it as the challenge requests/<device_id>.challenge.json.
//  3. The new device fixes the first matching challenge and only then writes
//     n_N as the reveal requests/<device_id>.reveal.json.
//
// Both compute the code from the pinned request bytes, n_A and n_N
// (identity.SafetyCode). Neither side can steer the code after it has seen
// what the other committed to, so trying key pairs no longer helps.

var (
	// ErrJoinForeignChallenge is returned by Refresh on a joining device that
	// found a complete challenge an honest admin never writes (it does not
	// match its own request, or its nonce is malformed). The join failed as
	// after a rejection: the local club state and the device's files in the
	// folder have been removed; the person starts again with a new invitation.
	ErrJoinForeignChallenge = errors.New("club: a foreign challenge is in the folder; the join failed")
	// ErrJoinDiscarded is returned by Refresh on a joining device whose
	// database was restored from a backup: the join state was discarded and
	// the device's files removed; the person starts again with a new
	// invitation (ADR 0006, section 7).
	ErrJoinDiscarded = errors.New("club: the join was discarded after restoring a backup")
)

const (
	challengeType = "ocm.join.challenge"
	revealType    = "ocm.join.reveal"
)

// Reasons a pinned request can no longer be approved (sync_join_pins.failed).
const (
	pinForeignChallenge = "foreign_challenge"
	pinBadReveal        = "bad_reveal"
)

// handFile is a challenge or a reveal: unsigned, created once, decoded
// strictly. Nonce is n_A in a challenge and n_N in a reveal.
type handFile struct {
	Type        string `json:"type"`
	ClubID      string `json:"club_id"`
	DeviceID    string `json:"device_id"`
	RequestHash string `json:"request_hash"`
	Nonce       string `json:"nonce"`
}

// handBytes returns the exact bytes of a challenge or reveal. The same
// inputs always give the same bytes, so a file is republished identically.
func (c *Club) handBytes(typ, deviceID string, requestHash [32]byte, nonce []byte) []byte {
	raw, _ := json.MarshalIndent(handFile{
		Type: typ, ClubID: c.genesis.ClubID, DeviceID: deviceID,
		RequestHash: wire.FormatHash(requestHash), Nonce: wire.EncodeB64(nonce),
	}, "", "  ")
	return raw
}

// readHandFile parses a challenge or reveal for deviceID's request with
// requestHash and returns its nonce. ok is false for a file that does not
// match or whose nonce is not canonical b64 of exactly 32 bytes.
func (c *Club) readHandFile(raw []byte, typ, deviceID string, requestHash [32]byte) (nonce []byte, ok bool) {
	var f handFile
	if err := wire.DecodeStrict(raw, &f); err != nil || f.Type != typ || f.ClubID != c.genesis.ClubID ||
		f.DeviceID != deviceID || f.RequestHash != wire.FormatHash(requestHash) {
		return nil, false
	}
	n, err := decodeCanonicalB64(f.Nonce)
	if err != nil || len(n) != nonceSize {
		return nil, false
	}
	return n, true
}

// errNotCanonical reports a b64 field that decodes but is not the one
// encoding of its bytes.
var errNotCanonical = errors.New("club: b64 value is not canonical")

// decodeCanonicalB64 decodes s and accepts it only if it is exactly the
// encoding of the result (ADR 0006, section 2). The decoder alone skips
// embedded line breaks even in strict mode, so a field with a "\n" would
// otherwise stand for the same bytes as the honest one.
func decodeCanonicalB64(s string) ([]byte, error) {
	b, err := wire.DecodeB64(s)
	if err != nil {
		return nil, err
	}
	if wire.EncodeB64(b) != s {
		return nil, errNotCanonical
	}
	return b, nil
}

// incomplete reports whether raw is not even well-formed JSON yet: a file a
// sync program is still writing. It is read again on the next refresh
// instead of being treated as a foreign file.
func incomplete(raw []byte) bool { return !json.Valid(raw) }

// --- Admin device -----------------------------------------------------------

// pin is the pinned request of one invite (sync_join_pins).
type pin struct {
	inviteID  string
	deviceID  string
	request   []byte
	hash      [32]byte
	challenge []byte
	reveal    []byte
	failed    string
}

func (c *Club) loadPin(ctx context.Context, inviteID string) (*pin, error) {
	p := &pin{inviteID: inviteID}
	var hash []byte
	var failed sql.NullString
	err := c.db.QueryRowContext(ctx,
		`SELECT device_id, request, request_hash, challenge, reveal, failed FROM sync_join_pins WHERE invite_id = ?`, inviteID).
		Scan(&p.deviceID, &p.request, &hash, &p.challenge, &p.reveal, &failed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(hash) != len(p.hash) {
		return nil, fmt.Errorf("club: pinned request of invite %s has a malformed hash", inviteID)
	}
	copy(p.hash[:], hash)
	p.failed = failed.String
	return p, nil
}

// handshake runs the admin side of ADR 0006 section 4 for the valid requests
// out[idx] of one invite: it pins a single request, refuses others as
// contested, writes and republishes the challenge and verifies the reveal.
func (c *Club) handshake(ctx context.Context, inviteID string, out []JoinRequest, idx []int) error {
	var issued, contested bool
	if err := c.db.QueryRowContext(ctx, `SELECT challenge_issued, contested FROM sync_invites WHERE invite_id = ?`, inviteID).
		Scan(&issued, &contested); err != nil {
		return err
	}
	p, err := c.loadPin(ctx, inviteID)
	if err != nil {
		return err
	}
	match, others := -1, 0
	for _, i := range idx {
		if p != nil && bytes.Equal(out[i].raw, p.request) {
			match = i
		} else {
			others++
		}
	}
	switch {
	case contested:
	case others > 0 && (p != nil || issued || len(idx) > 1):
		// Another request than the pinned one, a request after the challenge
		// was issued, or several requests at once: someone else holds the
		// code. A conflict once seen stays.
		if _, err := c.db.ExecContext(ctx, `UPDATE sync_invites SET contested = 1 WHERE invite_id = ?`, inviteID); err != nil {
			return err
		}
		contested = true
	case p == nil:
		if p, err = c.pinRequest(ctx, inviteID, &out[idx[0]]); err != nil {
			return err
		}
		match = idx[0]
	}
	if contested {
		for _, i := range idx {
			out[i].Err = ErrContested
		}
		return nil
	}
	return c.advance(ctx, p, &out[match])
}

// pinRequest pins r and draws n_A. Pin, n_A and the invite's "challenge
// issued" flag are written in one transaction before the challenge file is
// created, so no crash leaves a challenge in the folder without the flag.
func (c *Club) pinRequest(ctx context.Context, inviteID string, r *JoinRequest) (*pin, error) {
	p := &pin{inviteID: inviteID, deviceID: r.DeviceID, request: r.raw, hash: sha256.Sum256(r.raw), challenge: make([]byte, nonceSize)}
	if _, err := rand.Read(p.challenge); err != nil {
		return nil, err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE sync_invites SET challenge_issued = 1 WHERE invite_id = ? AND challenge_issued = 0 AND contested = 0`, inviteID)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, fmt.Errorf("club: invite %s cannot get a challenge", inviteID)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_join_pins (invite_id, device_id, request, request_hash, challenge) VALUES (?, ?, ?, ?, ?)`,
		inviteID, p.deviceID, p.request, p.hash[:], p.challenge); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return p, nil
}

// failPin records why the pinned request can no longer be approved.
func (c *Club) failPin(ctx context.Context, p *pin, reason string) error {
	_, err := c.db.ExecContext(ctx, `UPDATE sync_join_pins SET failed = ? WHERE invite_id = ?`, reason, p.inviteID)
	p.failed = reason
	return err
}

// advance (re)publishes the challenge of the pinned request r and verifies
// the reveal. r is Ready once the reveal matched the commitment.
func (c *Club) advance(ctx context.Context, p *pin, r *JoinRequest) error {
	if p.failed != "" {
		r.Err = ErrForeignFile
		return nil
	}
	want := c.handBytes(challengeType, p.deviceID, p.hash, p.challenge)
	path := layout.ChallengePath(p.deviceID)
	have, err := c.tr.GetLimited(ctx, path, maxJoinFile)
	switch {
	case errors.Is(err, transport.ErrNotExist):
		// First write, or republishing a challenge the sync program lost.
		if err := c.tr.Create(ctx, path, want); err != nil && !errors.Is(err, transport.ErrExists) {
			return fmt.Errorf("club: write challenge: %w", err)
		}
		return nil
	case err != nil && !errors.Is(err, transport.ErrTooLarge):
		return err
	case !bytes.Equal(have, want): // have is nil if the file is too large
		// Never overwritten: someone else wrote this file.
		r.Err = ErrForeignFile
		return c.failPin(ctx, p, pinForeignChallenge)
	}
	if p.reveal == nil {
		raw, err := c.tr.GetLimited(ctx, layout.RevealPath(p.deviceID), maxJoinFile)
		if errors.Is(err, transport.ErrNotExist) {
			return nil
		}
		if err != nil && !errors.Is(err, transport.ErrTooLarge) {
			return err
		}
		// One that is too large is no part of a reveal, but a foreign file.
		if err == nil && incomplete(raw) {
			return nil
		}
		nN, ok := c.readHandFile(raw, revealType, p.deviceID, p.hash)
		if !ok || !bytes.Equal(Commitment(nN), r.commit) {
			r.Err = ErrForeignFile
			return c.failPin(ctx, p, pinBadReveal)
		}
		if _, err := c.db.ExecContext(ctx, `UPDATE sync_join_pins SET reveal = ? WHERE invite_id = ?`, nN, p.inviteID); err != nil {
			return err
		}
		p.reveal = nN
	}
	r.Ready = true
	r.SafetyCode = identity.SafetyCode(p.hash, p.challenge, p.reveal)
	return nil
}

// tidyPins deletes this device's own challenge of a pinned request whose
// request file is gone from the folder (never a warning), and the pinned
// state of invites that expired, were used or no longer exist. Until then a
// pin keeps the invite contested against later requests.
func (c *Club) tidyPins(ctx context.Context, present map[string]bool) error {
	rows, err := c.db.QueryContext(ctx, `SELECT invite_id FROM sync_join_pins ORDER BY invite_id`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		p, err := c.loadPin(ctx, id)
		if err != nil {
			return err
		}
		if !present[p.deviceID] {
			path := layout.ChallengePath(p.deviceID)
			have, err := c.tr.GetLimited(ctx, path, maxJoinFile)
			switch {
			case err == nil && bytes.Equal(have, c.handBytes(challengeType, p.deviceID, p.hash, p.challenge)):
				if err := c.tr.Delete(ctx, path); err != nil {
					return err
				}
			case err != nil && !errors.Is(err, transport.ErrNotExist) && !errors.Is(err, transport.ErrTooLarge):
				return err
			}
		}
		inv, err := c.invite(ctx, id)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (inv.UsedAt != nil || !c.Now().Before(inv.ExpiresAt))) {
			if _, err := c.db.ExecContext(ctx, `DELETE FROM sync_join_pins WHERE invite_id = ?`, id); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// --- New device ---------------------------------------------------------------

// joinState is the local state of a pending join (sync_club).
type joinState struct {
	hash      []byte
	nonce     []byte
	challenge []byte
	revealed  bool
	discarded bool
}

func (c *Club) loadJoinState(ctx context.Context) (*joinState, error) {
	s := &joinState{}
	err := c.db.QueryRowContext(ctx,
		`SELECT join_request_hash, join_nonce, join_challenge, join_reveal_written, join_discarded FROM sync_club WHERE id = 1`).
		Scan(&s.hash, &s.nonce, &s.challenge, &s.revealed, &s.discarded)
	return s, err
}

func (s *joinState) requestHash() (out [32]byte, ok bool) {
	if len(s.hash) != len(out) {
		return out, false
	}
	copy(out[:], s.hash)
	return out, true
}

// joinProgress runs the new device's side of ADR 0006 section 4 on refresh,
// while the device waits for admission: it fixes the first matching
// challenge, writes and republishes its reveal, and reports a later
// challenge with other bytes as a warning. A complete challenge that does
// not match its request ends the join (ErrJoinForeignChallenge). Callers
// hold c.mu.
func (c *Club) joinProgress(ctx context.Context) error {
	c.joinWarning = false
	s, err := c.loadJoinState(ctx)
	if err != nil {
		return err
	}
	if s.discarded {
		if err := c.leave(ctx); err != nil {
			return err
		}
		return ErrJoinDiscarded
	}
	hash, ok := s.requestHash()
	if s.nonce == nil || !ok {
		// A v1 request of an older app version: no code can be shown, the
		// person cancels and joins again (ADR 0006, section 6).
		return nil
	}
	path := layout.ChallengePath(c.dev.ID)
	have, err := c.tr.GetLimited(ctx, path, maxJoinFile)
	switch {
	case errors.Is(err, transport.ErrNotExist):
		if s.challenge == nil {
			return nil
		}
	case err != nil && !errors.Is(err, transport.ErrTooLarge):
		return err
	case s.challenge == nil:
		// One that is too large is no part of a challenge, but a foreign file.
		if err == nil && incomplete(have) {
			return nil
		}
		if _, ok := c.readHandFile(have, challengeType, c.dev.ID, hash); !ok {
			// Never written by an honest admin: the join fails.
			if err := c.leave(ctx); err != nil {
				return err
			}
			return ErrJoinForeignChallenge
		}
		// Fixed: from now on no other challenge is accepted.
		if _, err := c.db.ExecContext(ctx, `UPDATE sync_club SET join_challenge = ? WHERE id = 1`, have); err != nil {
			return err
		}
		s.challenge = have
	case !bytes.Equal(have, s.challenge):
		c.joinWarning = true
	}

	// n_N is revealed only after the challenge is fixed. The reveal is
	// recreated with identical bytes while the join runs and never
	// overwritten.
	want := c.handBytes(revealType, c.dev.ID, hash, s.nonce)
	rpath := layout.RevealPath(c.dev.ID)
	cur, err := c.tr.GetLimited(ctx, rpath, maxJoinFile)
	switch {
	case errors.Is(err, transport.ErrNotExist):
		if err := c.tr.Create(ctx, rpath, want); err != nil && !errors.Is(err, transport.ErrExists) {
			return fmt.Errorf("club: write reveal: %w", err)
		}
	case err != nil && !errors.Is(err, transport.ErrTooLarge):
		return err
	case !bytes.Equal(cur, want): // cur is nil if the file is too large
		c.joinWarning = true
		return nil
	}
	if !s.revealed {
		if _, err := c.db.ExecContext(ctx, `UPDATE sync_club SET join_reveal_written = 1 WHERE id = 1`); err != nil {
			return err
		}
	}
	return nil
}

// finishHandshake runs once the device found itself in an accepted ACL
// version: it stops republishing and deletes its reveal and leftover request
// from the folder, then forgets the handshake state. join_request_hash stays:
// the enrollment checkpoint is checked against it (ADR 0005, section 5,
// check 2). If the folder cannot be reached the state is kept and the next
// refresh tries again. Callers hold c.mu.
func (c *Club) finishHandshake(ctx context.Context) error {
	s, err := c.loadJoinState(ctx)
	if err != nil {
		return err
	}
	if s.nonce == nil && s.challenge == nil && !s.revealed && !s.discarded {
		return nil
	}
	req := layout.RequestPath(c.dev.ID)
	for _, p := range []string{layout.RevealPath(c.dev.ID), req, layout.SigPath(req)} {
		if c.tr.Delete(ctx, p) != nil {
			return nil
		}
	}
	_, err = c.db.ExecContext(ctx,
		`UPDATE sync_club SET join_nonce = NULL, join_challenge = NULL,
		   join_reveal_written = 0, join_discarded = 0 WHERE id = 1`)
	return err
}

// JoinState is what a joining device shows while it waits for admission.
type JoinState struct {
	// Code is the safety code to read out to the admin. It is set only once
	// the challenge is fixed.
	Code string
	// Waiting is set while no challenge is fixed yet ("Warte auf das
	// Admin-Gerät").
	Waiting bool
	// Outdated is set for a join request of an older app version, or one a
	// restore discarded: the person cancels and joins again with a new
	// invitation.
	Outdated bool
	// ChallengeFixed means the admin device has issued its one challenge for
	// the invite: cancelling now needs a new invitation for the next try.
	ChallengeFixed bool
	// Warning is set when the last refresh found a challenge or reveal with
	// other bytes than the fixed ones in the folder.
	Warning bool
}

// JoinState returns the state of this device's pending join.
func (c *Club) JoinState(ctx context.Context) (*JoinState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status != StatusJoining {
		return nil, ErrNotJoining
	}
	if head := c.head(); head != nil && head.Device(c.dev.ID) != nil {
		// Admitted, the enrollment checkpoint is still pending (ADR 0005):
		// the exchange is over and its state forgotten, nothing is outdated.
		return &JoinState{Waiting: true, ChallengeFixed: true}, nil
	}
	s, err := c.loadJoinState(ctx)
	if err != nil {
		return nil, err
	}
	out := &JoinState{Warning: c.joinWarning}
	hash, ok := s.requestHash()
	switch {
	case s.discarded || s.nonce == nil || !ok:
		out.Outdated = true
	case s.challenge == nil:
		out.Waiting = true
	default:
		nA, ok := c.readHandFile(s.challenge, challengeType, c.dev.ID, hash)
		if !ok {
			return nil, errors.New("club: the fixed challenge is unreadable")
		}
		out.ChallengeFixed = true
		out.Code = identity.SafetyCode(hash, nA, s.nonce)
	}
	return out, nil
}
