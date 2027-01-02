package club

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"filippo.io/age"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// DefaultInviteTTL is how long an invite stays valid (§17.2).
const DefaultInviteTTL = 7 * 24 * time.Hour

// MaxApproveAttempts is the number of wrong safety codes after which a join
// request is rejected (§17.2 step 4, UX F5).
const MaxApproveAttempts = 3

var (
	ErrBadInviteCode = errors.New("club: malformed invite code")
	// ErrOutdatedInviteCode is a 24-character invite code of an admin app
	// without ADR 0006: the admin app must be updated and create a new
	// invitation. Nothing is written.
	ErrOutdatedInviteCode = errors.New("club: invite code of an older app version")
	// ErrNewerInviteCode is an invite code with an unknown version byte: this
	// app must be updated.
	ErrNewerInviteCode = errors.New("club: invite code of a newer app version")
	ErrUnknownRole     = errors.New("club: unknown role")
	ErrInviteUnknown   = errors.New("club: request refers to an unknown invite")
	ErrInviteExpired   = errors.New("club: invite has expired")
	ErrInviteUsed      = errors.New("club: invite has already been used")
	ErrBadProof        = errors.New("club: invite proof does not verify")
	ErrBadRequest      = errors.New("club: malformed or forged join request")
	ErrAlreadyListed   = errors.New("club: device is already in the ACL")
	// ErrOutdatedRequest is a join request of an app without ADR 0006
	// (type "ocm.join"). It is never approved: the new device must update
	// the app and join again.
	ErrOutdatedRequest = errors.New("club: join request of an older app version")
	// ErrContested is set on every request of an invite that more than one
	// request used: two valid requests when the admin device would pin, or
	// any other request once a challenge was issued for the invite (ADR 0006,
	// section 4). Someone else holds the invite code; the admin must create
	// a new invite. A contested invite stays contested.
	ErrContested = errors.New("club: several join requests use the same invite")
	// ErrForeignFile is set on a pinned request when the folder holds a
	// challenge this device did not write or a reveal that does not match
	// the commitment: a security warning, the request cannot be approved.
	ErrForeignFile = errors.New("club: a foreign file is in the folder for this join request")
	// ErrRevealPending is returned by Approve before the new device revealed
	// its nonce: no code can be accepted yet ("Warte auf das neue Gerät").
	ErrRevealPending = errors.New("club: waiting for the new device")
	// ErrWrongSafetyCode is returned by Approve for a code that does not match.
	ErrWrongSafetyCode = errors.New("club: safety code does not match")
	// ErrTooManyAttempts is returned by Approve after MaxApproveAttempts wrong
	// codes; the request has been rejected.
	ErrTooManyAttempts = errors.New("club: too many wrong safety codes; request rejected")
	ErrNoRequest       = errors.New("club: no such join request")
)

// InviteVersion is the version byte of invite codes this app creates and
// accepts (ADR 0006, section 2).
const InviteVersion = 2

// Invite is an invite created by this admin device.
type Invite struct {
	ID        []byte
	Secret    []byte
	Role      string
	Person    string
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
	UsedBy    string
	// Version is the invite code version: 1 for codes of older app versions,
	// InviteVersion for new ones.
	Version int
	// Withdrawn is set for invites that a restore withdrew (ADR 0006,
	// section 7).
	Withdrawn bool
	// Code is the text to hand to the new member, only in person or read out
	// on the phone. Only set on the invite returned by CreateInvite.
	Code string
}

// Outdated reports whether an unused invite can no longer be used: it was
// created by an older app version (v1 code) or withdrawn by a restore. It is
// shown as "veraltet"; the admin creates a new invitation.
func (inv *Invite) Outdated() bool {
	return inv.UsedAt == nil && (inv.Version != InviteVersion || inv.Withdrawn)
}

// Sizes of the invite parts (§17.2 step 1). With the version byte they are
// 16 bytes, exactly 26 base32 characters; the v1 code without version byte
// had 15 bytes and 24 characters.
const (
	inviteIDSize     = 5
	inviteSecretSize = 10
	inviteCodeLen    = 26
	inviteCodeLenV1  = 24
)

var inviteEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// FormatInviteCode returns the invite code of §17.2: invite_version ||
// invite_id || invite_secret as 26 characters of uppercase base32 (RFC 4648
// alphabet A–Z, 2–7) in groups of four, the last group of two, e.g.
// "AK2P-QX3M-…-QE". The code names neither the club nor the storage: the new
// device reads club.json from the storage location the user selects.
func FormatInviteCode(id, secret []byte) string {
	raw := append([]byte{InviteVersion}, id...)
	s := inviteEncoding.EncodeToString(append(raw, secret...))
	var groups []string
	for i := 0; i < len(s); i += 4 {
		groups = append(groups, s[i:min(i+4, len(s))])
	}
	return strings.Join(groups, "-")
}

// ParseInviteCode returns invite_id and invite_secret of a v2 code. Case,
// dashes and white space are ignored, so a code read out over the phone or
// copied with line breaks still works. A 24-character code of an older admin
// app fails with ErrOutdatedInviteCode, another version byte with
// ErrNewerInviteCode, and a non-canonical encoding with ErrBadInviteCode
// (ADR 0006, section 2).
func ParseInviteCode(code string) (id, secret []byte, err error) {
	s := strings.ToUpper(strings.Join(strings.FieldsFunc(code, func(r rune) bool {
		return r == '-' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}), ""))
	switch len(s) {
	case inviteCodeLen:
	case inviteCodeLenV1:
		if _, err := inviteEncoding.DecodeString(s); err == nil {
			return nil, nil, ErrOutdatedInviteCode
		}
		return nil, nil, ErrBadInviteCode
	default:
		return nil, nil, ErrBadInviteCode
	}
	b, err := inviteEncoding.DecodeString(s)
	// The two padding bits of the last character must be zero: only the
	// canonical encoding re-encodes to the same text.
	if err != nil || len(b) != 1+inviteIDSize+inviteSecretSize || inviteEncoding.EncodeToString(b) != s {
		return nil, nil, ErrBadInviteCode
	}
	if b[0] != InviteVersion {
		return nil, nil, ErrNewerInviteCode
	}
	return b[1 : 1+inviteIDSize], b[1+inviteIDSize:], nil
}

// CreateInvite creates an invite for a role (§17.2 step 1). The invite
// (with its secret) is stored only locally; the storage gets its marker
// only (see InviteMarker). ttl <= 0 means DefaultInviteTTL.
func (c *Club) CreateInvite(ctx context.Context, role, person string, ttl time.Duration) (*Invite, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blocked != "" {
		return nil, ErrSyncBlocked
	}
	head := c.head()
	if !c.isAdmin(head) {
		return nil, ErrNotAdmin
	}
	if _, ok := head.Roles[role]; !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownRole, role)
	}
	if ttl <= 0 {
		ttl = DefaultInviteTTL
	}
	inv := &Invite{ID: make([]byte, inviteIDSize), Secret: make([]byte, inviteSecretSize), Role: role, Person: person, Version: InviteVersion}
	if _, err := rand.Read(inv.ID); err != nil {
		return nil, err
	}
	if _, err := rand.Read(inv.Secret); err != nil {
		return nil, err
	}
	inv.CreatedAt = c.Now().UTC()
	inv.ExpiresAt = inv.CreatedAt.Add(ttl)
	if _, err := c.db.ExecContext(ctx,
		`INSERT INTO sync_invites (invite_id, secret, role, person, created_at, expires_at, version) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		wire.EncodeB64(inv.ID), inv.Secret, role, person, db.FormatTime(inv.CreatedAt), db.FormatTime(inv.ExpiresAt), InviteVersion); err != nil {
		return nil, err
	}
	if err := c.publishInviteMarker(ctx, inv); err != nil {
		_, _ = c.db.ExecContext(ctx, `DELETE FROM sync_invites WHERE invite_id = ?`, wire.EncodeB64(inv.ID))
		return nil, err
	}
	inv.Code = FormatInviteCode(inv.ID, inv.Secret)
	return inv, nil
}

// ErrNoInvite is returned when withdrawing an invite that does not exist.
var ErrNoInvite = errors.New("club: no such invite")

// WithdrawInvite deletes an unused invite, so requests using its code are
// no longer accepted. inviteID is the b64 id as returned by Invites.
func (c *Club) WithdrawInvite(ctx context.Context, inviteID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blocked != "" {
		return ErrSyncBlocked
	}
	inv, err := c.invite(ctx, inviteID)
	if err == nil && inv.UsedAt != nil {
		err = sql.ErrNoRows
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoInvite
	}
	if err != nil {
		return err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_invites WHERE invite_id = ? AND used_at IS NULL`, inviteID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_join_pins WHERE invite_id = ?`, inviteID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return c.tr.Delete(ctx, layout.InvitePath(InviteMarker(inv.Version, inv.ID, inv.Secret)))
}

// Invites lists the invites this device created, newest first.
func (c *Club) Invites(ctx context.Context) ([]Invite, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT `+inviteCols+` FROM sync_invites ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *inv)
	}
	return out, rows.Err()
}

// inviteCols are the columns scanInvite reads, in its order.
const inviteCols = `invite_id, secret, role, person, created_at, expires_at, used_at, used_by, version, withdrawn`

// invite reads the invite with the b64 id; sql.ErrNoRows if there is none.
func (c *Club) invite(ctx context.Context, inviteID string) (*Invite, error) {
	return scanInvite(c.db.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM sync_invites WHERE invite_id = ?`, inviteID))
}

type scanner interface{ Scan(...any) error }

func scanInvite(r scanner) (*Invite, error) {
	var id, created, expires string
	var usedAt, usedBy sql.NullString
	inv := &Invite{}
	if err := r.Scan(&id, &inv.Secret, &inv.Role, &inv.Person, &created, &expires, &usedAt, &usedBy, &inv.Version, &inv.Withdrawn); err != nil {
		return nil, err
	}
	var err error
	if inv.ID, err = wire.DecodeB64(id); err != nil {
		return nil, err
	}
	if inv.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if inv.ExpiresAt, err = parseTime(expires); err != nil {
		return nil, err
	}
	if usedAt.Valid {
		t, err := parseTime(usedAt.String)
		if err != nil {
			return nil, err
		}
		inv.UsedAt = &t
	}
	inv.UsedBy = usedBy.String
	return inv, nil
}

func parseTime(s string) (time.Time, error) {
	t, ok := db.ParseTime(s)
	if !ok {
		return time.Time{}, fmt.Errorf("club: malformed time %q", s)
	}
	return t, nil
}

// joinRequest is requests/<device_id>.json (§17.2 step 3). Commit is set in
// v2 requests only.
type joinRequest struct {
	Type         string `json:"type"`
	ClubID       string `json:"club_id"`
	InviteID     string `json:"invite_id"`
	DeviceID     string `json:"device_id"`
	SignPub      string `json:"sign_pub"`
	AgeRecipient string `json:"age_recipient"`
	Person       string `json:"person"`
	DeviceName   string `json:"device_name,omitempty"`
	Commit       string `json:"commit,omitempty"`
	Proof        string `json:"proof"`
}

const (
	joinType = "ocm.join.v2"
	// joinTypeV1 is the request of older app versions, refused with
	// ErrOutdatedRequest (ADR 0006, section 6).
	joinTypeV1 = "ocm.join"
)

// encodeJoinRequest returns the content of requests/<device_id>.json. The
// format is frozen by the test vectors (package vectors).
func encodeJoinRequest(req joinRequest) ([]byte, error) { return json.MarshalIndent(req, "", "  ") }

// Domain strings of ADR 0006 (sections 2 and 3).
const (
	proofDomain  = "ocm.join.v2\x00"
	commitDomain = "ocm.join-commit.v2\x00"
)

// nonceSize is the size of the nonces n_N and n_A and of the commitment.
const nonceSize = 32

// Proof computes HMAC-SHA-256(invite_secret, "ocm.join.v2\0" || 0x02 ||
// invite_id || sign_pub || commit || age_recipient) over the raw 5-byte
// invite id, the raw 32-byte public key, the raw 32-byte commitment and the
// ASCII recipient string (ADR 0006, section 2). All fields before the
// recipient have fixed lengths, so the concatenation is unambiguous.
func Proof(secret, inviteID []byte, signPub ed25519.PublicKey, commit []byte, ageRecipient string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(proofDomain))
	m.Write([]byte{InviteVersion})
	m.Write(inviteID)
	m.Write(signPub)
	m.Write(commit)
	m.Write([]byte(ageRecipient))
	return m.Sum(nil)
}

// Commitment returns SHA-256("ocm.join-commit.v2\0" || nN), the commitment
// to the new device's nonce in its join request.
func Commitment(nN []byte) []byte {
	h := sha256.New()
	h.Write([]byte(commitDomain))
	h.Write(nN)
	return h.Sum(nil)
}

// Join sends a join request with an invite code (§17.2 step 3) to the club
// whose files are in tr, the storage location the user selected. It pins
// that club.json (trust on first use: the code does not name the club) and
// returns the club in status joining. The safety code appears once the
// admin's challenge has arrived (JoinState); Refresh drives the exchange and
// picks up the approval or a rejection.
//
// A code of an older admin app fails with ErrOutdatedInviteCode before
// anything is written. A code without an invite marker in the storage fails
// with ErrInviteUnknown (ErrInviteUsed, ErrInviteExpired for markers saying
// so) and leaves the device without a club.
func Join(ctx context.Context, conn *sql.DB, dev *identity.Device, tr transport.Transport, code, person, deviceName string) (*Club, error) {
	return join(ctx, conn, dev, tr, code, person, deviceName, true, nil)
}

// JoinMakingRoom is Join on a device that still holds synced data. room
// removes it, once the invite was checked and nothing but writing the request
// is left to do. If JoinMakingRoom fails before that, room was not called and
// nothing was written. If it fails later, the data is gone, and the caller's
// backup holds it.
func JoinMakingRoom(ctx context.Context, conn *sql.DB, dev *identity.Device, tr transport.Transport, code, person, deviceName string, room func(ctx context.Context) error) (*Club, error) {
	return join(ctx, conn, dev, tr, code, person, deviceName, true, room)
}

// CheckJoin fails with the error of Join if the club in tr cannot be joined
// with code, or not by this device. It does not look at synced data the device
// still holds, and writes nothing, neither to the folder nor to the database.
func CheckJoin(ctx context.Context, conn *sql.DB, tr transport.Transport, code string) error {
	inviteID, secret, err := ParseInviteCode(code)
	if err != nil {
		return err
	}
	if err := RequireNoClub(ctx, conn); err != nil {
		return err
	}
	g, _, _, err := fetchGenesis(ctx, tr)
	if err != nil {
		return err
	}
	return checkInviteMarker(ctx, tr, g, inviteID, secret, time.Now())
}

// join is Join, or JoinMakingRoom if room is not nil. checkMarker false skips
// the invite marker check, so tests can send requests the admin has to refuse.
func join(ctx context.Context, conn *sql.DB, dev *identity.Device, tr transport.Transport, code, person, deviceName string, checkMarker bool, room func(ctx context.Context) error) (*Club, error) {
	inviteID, secret, err := ParseInviteCode(code)
	if err != nil {
		return nil, err
	}
	// The admin device would refuse the request (checkRequest).
	if err := acl.CheckNames(person, deviceName); err != nil {
		return nil, err
	}
	// One club per device (v1), and a joining device starts empty (§15.4).
	if err := RequireNoClub(ctx, conn); err != nil {
		return nil, err
	}
	if room == nil {
		if err := requireEmptySyncedData(ctx, conn); err != nil {
			return nil, err
		}
	}
	g, gRaw, gSig, err := fetchGenesis(ctx, tr)
	if err != nil {
		return nil, err
	}
	if checkMarker {
		if err := checkInviteMarker(ctx, tr, g, inviteID, secret, time.Now()); err != nil {
			return nil, err
		}
	}
	nN := make([]byte, nonceSize)
	if _, err := rand.Read(nN); err != nil {
		return nil, err
	}
	commit := Commitment(nN)
	req := joinRequest{
		Type: joinType, ClubID: g.ClubID, InviteID: wire.EncodeB64(inviteID), DeviceID: dev.ID,
		SignPub: dev.SignPubB64(), AgeRecipient: dev.AgeRecipient(), Person: person, DeviceName: deviceName,
		Commit: wire.EncodeB64(commit),
		Proof:  wire.EncodeB64(Proof(secret, inviteID, dev.SignPub(), commit, dev.AgeRecipient())),
	}
	raw, err := encodeJoinRequest(req)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(raw)
	if room != nil {
		if err := room(ctx); err != nil {
			return nil, err
		}
		if err := requireEmptySyncedData(ctx, conn); err != nil {
			return nil, err
		}
	}
	// Files of an earlier, cancelled or rejected request of this device
	// would block the new request or reject it at once.
	if err := deleteOwnJoinFiles(ctx, tr, dev.ID); err != nil {
		return nil, fmt.Errorf("club: remove earlier join request: %w", err)
	}
	// n_N and the request hash are stored before the request is written
	// (ADR 0006, section 4); n_N leaves the device only in the reveal. The
	// hash is also what the enrollment checkpoint names in request_hash
	// (ADR 0005, section 5, check 2). The device has to pin that checkpoint
	// before it is a member (checkpoint_required).
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status, join_invite_id,
		   join_request_hash, join_nonce, checkpoint_required)
		 VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
		g.ClubID, g.Name, g.RootSignPub, g.RootAgeRecipient, gRaw, gSig, StatusJoining, req.InviteID, hash[:], nN); err != nil {
		return nil, err
	}
	// A failed write undoes only the row above: the device is back where it
	// was, including the marks of an earlier restore.
	path := layout.RequestPath(dev.ID)
	if err := tr.Create(ctx, layout.SigPath(path), wire.Sign(dev.Sign, raw)); err != nil {
		_ = undoJoinStart(ctx, conn)
		return nil, fmt.Errorf("club: write join request: %w", err)
	}
	if err := tr.Create(ctx, path, raw); err != nil {
		_ = undoJoinStart(ctx, conn)
		return nil, fmt.Errorf("club: write join request: %w", err)
	}
	// The request is out: the marks of the club before are no longer needed.
	if err := forgetRestoreMarks(ctx, conn); err != nil {
		return nil, err
	}
	return &Club{db: conn, dev: dev, tr: tr, genesis: g, status: StatusJoining, awaitsCheckpoint: true, Now: time.Now}, nil
}

// RemoveEarlierRequest removes the files of an earlier join request of this
// device from the folder, for a device about to get a new identity: nobody but
// an admin could remove them after that, and another request with the same
// invite would be contested.
func RemoveEarlierRequest(ctx context.Context, conn *sql.DB, tr transport.Transport) error {
	var id sql.NullString
	if err := conn.QueryRowContext(ctx, `SELECT device_id FROM sync_device WHERE id = 1`).Scan(&id); err != nil {
		return err
	}
	if !id.Valid {
		return nil
	}
	if err := deleteOwnJoinFiles(ctx, tr, id.String); err != nil {
		return fmt.Errorf("club: remove earlier join request: %w", err)
	}
	return nil
}

// deleteOwnJoinFiles removes the request, challenge, reveal and rejection
// files of deviceID from the folder.
func deleteOwnJoinFiles(ctx context.Context, tr transport.Transport, deviceID string) error {
	req, rej := layout.RequestPath(deviceID), layout.RejectionPath(deviceID)
	for _, p := range []string{req, layout.SigPath(req), layout.ChallengePath(deviceID), layout.RevealPath(deviceID), rej, layout.SigPath(rej)} {
		if err := tr.Delete(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// undoJoinStart removes the sync_club row join wrote before its request
// failed to reach the storage. Nothing else was written yet, so unlike
// AbandonJoin it leaves the other tables, such as sync_restore_marks, alone.
func undoJoinStart(ctx context.Context, conn *sql.DB) error {
	_, err := conn.ExecContext(ctx, `DELETE FROM sync_club WHERE id = 1 AND status = ?`, StatusJoining)
	return err
}

func fetchGenesis(ctx context.Context, tr transport.Transport) (*acl.Genesis, []byte, []byte, error) {
	raw, err := ReadGenesisFile(ctx, tr, layout.Genesis)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("club: read %s: %w", layout.Genesis, unreadable(err))
	}
	sig, err := ReadGenesisFile(ctx, tr, layout.GenesisSig)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("club: read %s: %w", layout.GenesisSig, unreadable(err))
	}
	g, err := acl.ParseGenesis(raw, sig)
	if err != nil {
		return nil, nil, nil, err
	}
	return g, raw, sig, nil
}

// JoinRequest is a pending join request as seen by an admin device.
type JoinRequest struct {
	DeviceID     string
	SignPub      string
	AgeRecipient string
	Person       string
	DeviceName   string
	InviteID     string
	// Role is the role of the invite, if the invite is known.
	Role string
	// Ready is set once the new device's reveal was verified: only then is
	// SafetyCode set and a typed code accepted. A request without Err that
	// is not Ready waits for the new device ("Warte auf das neue Gerät").
	Ready bool
	// SafetyCode is the 6-digit code to compare with the new member.
	SafetyCode string
	// Err is nil if the request can be approved; otherwise it says why not.
	Err error

	// raw and commit are nil if Err is set.
	raw    []byte
	commit []byte
}

// proven returns the id of the invite whose secret the request proves to know, or "". It is
// for the result of checkRequest.
func (r *JoinRequest) proven() string {
	if r.Err == nil || errors.Is(r.Err, ErrInviteUsed) || errors.Is(r.Err, ErrInviteExpired) {
		return r.InviteID
	}
	return ""
}

// JoinRequests lists and checks the pending join requests (§17.2 step 4).
// It also drives the admin side of the safety code exchange (ADR 0006,
// section 4): it pins a valid request, writes its challenge and verifies the
// reveal. Requests whose file is not yet complete are skipped, and so are those
// beyond maxShownRequests. That hides no request that could be approved: if
// several have the proof of one unused invite, all of them are contested.
func (c *Club) JoinRequests(ctx context.Context) ([]JoinRequest, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blocked != "" {
		return nil, ErrSyncBlocked
	}
	return c.joinRequests(ctx)
}

func (c *Club) joinRequests(ctx context.Context) ([]JoinRequest, error) {
	head := c.head()
	if !c.isAdmin(head) {
		return nil, ErrNotAdmin
	}
	files, err := c.tr.List(ctx, layout.RequestsDir)
	if err != nil {
		return nil, err
	}
	var out []JoinRequest
	present := map[string]bool{}
	byInvite := map[string][]int{}
	shown := map[string]int{} // by JoinRequest.proven
	add := func(r JoinRequest) {
		id := r.proven()
		if shown[id] == maxShownRequests {
			return
		}
		shown[id]++
		if r.Err == nil {
			if len(byInvite[id]) > 0 {
				r.raw, r.commit = nil, nil // contested, so handshake pins none of them
			}
			byInvite[id] = append(byInvite[id], len(out))
		}
		out = append(out, r)
	}
	for _, f := range files {
		e, ok := layout.Parse(f.Path)
		if !ok || e.Kind != layout.KindRequest {
			continue
		}
		present[e.DeviceID] = true
		raw, err := c.tr.GetLimited(ctx, f.Path, maxRequestFile)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if errors.Is(err, transport.ErrTooLarge) {
			add(JoinRequest{DeviceID: e.DeviceID, Err: ErrBadRequest})
			continue
		}
		if err != nil {
			return nil, err
		}
		sig, err := c.tr.GetLimited(ctx, layout.SigPath(f.Path), acl.MaxSigFile)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if errors.Is(err, transport.ErrTooLarge) {
			sig, err = nil, nil // no signature verifies
		}
		if err != nil {
			return nil, err
		}
		add(c.checkRequest(ctx, head, e.DeviceID, raw, sig))
	}
	for _, inviteID := range slices.Sorted(maps.Keys(byInvite)) {
		if err := c.handshake(ctx, inviteID, out, byInvite[inviteID]); err != nil {
			return nil, err
		}
	}
	for i := range out {
		if out[i].Err != nil { // refused by handshake
			out[i].raw, out[i].commit = nil, nil
		}
	}
	if err := c.tidyPins(ctx, present); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeviceID < out[j].DeviceID })
	return out, nil
}

// checkRequest verifies one request: format, file name, self-signature,
// length of the names (acl.MaxName), invite (known, unexpired, unused v2
// invite) and HMAC proof. A v1 request is checked up to the names and then
// refused as outdated.
func (c *Club) checkRequest(ctx context.Context, head *acl.Version, fileDeviceID string, raw, sig []byte) JoinRequest {
	out := JoinRequest{DeviceID: fileDeviceID}
	var req joinRequest
	if err := wire.DecodeStrict(raw, &req); err != nil || (req.Type != joinType && req.Type != joinTypeV1) {
		out.Err = ErrBadRequest
		return out
	}
	pub, err := wire.ParsePublicKey(req.SignPub)
	if err != nil || req.DeviceID != fileDeviceID || identity.DeviceID(pub) != req.DeviceID ||
		req.ClubID != c.genesis.ClubID {
		out.Err = ErrBadRequest
		return out
	}
	if _, err := age.ParseX25519Recipient(req.AgeRecipient); err != nil {
		out.Err = ErrBadRequest
		return out
	}
	if wire.Verify(pub, raw, sig) != nil || acl.CheckNames(req.Person, req.DeviceName) != nil {
		out.Err = ErrBadRequest
		return out
	}
	out.SignPub, out.AgeRecipient, out.Person, out.DeviceName, out.InviteID = req.SignPub, req.AgeRecipient, req.Person, req.DeviceName, req.InviteID
	if req.Type == joinTypeV1 {
		out.Err = ErrOutdatedRequest
		return out
	}
	commit, err := decodeCanonicalB64(req.Commit)
	if err != nil || len(commit) != nonceSize {
		out.Err = ErrBadRequest
		return out
	}
	if head.Device(req.DeviceID) != nil {
		out.Err = ErrAlreadyListed
		return out
	}

	inv, err := c.invite(ctx, req.InviteID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (inv.Version != InviteVersion || inv.Withdrawn)) {
		out.Err = ErrInviteUnknown
		return out
	}
	if err != nil {
		out.Err = err
		return out
	}
	out.Role = inv.Role
	proof, err := wire.DecodeB64(req.Proof)
	if err != nil || !hmac.Equal(proof, Proof(inv.Secret, inv.ID, pub, commit, req.AgeRecipient)) {
		out.Err = ErrBadProof
		return out
	}
	switch {
	case inv.UsedAt != nil:
		out.Err = ErrInviteUsed
	case !c.Now().Before(inv.ExpiresAt):
		out.Err = ErrInviteExpired
	default:
		out.raw, out.commit = raw, commit
	}
	return out
}

// Approval is the outcome of Approve.
type Approval struct {
	// Version is the ACL version that added the device.
	Version *acl.Version
	// RequestHash is the SHA-256 of the pinned request bytes the safety code
	// was confirmed for. The enrollment checkpoint names it in request_hash
	// (ADR 0005, section 5, check 2). It must never be read from the folder
	// instead: someone with access to the folder may have replaced the
	// request file by then.
	RequestHash [32]byte
}

// errPinMismatch is returned by Approve if the request that handshake
// marked ready is not the pinned one. handshake rules this out; Approve
// checks it again because it builds the ACL entry from the pin.
var errPinMismatch = errors.New("club: join request differs from the pinned one")

// Approve admits the device of a pinned join request (§17.2 step 5) if code
// is the safety code the new member read out: a new ACL version adds it with
// the invite's role, the scope keys of all epochs it may read are wrapped for
// it, the invite is marked used, and the request with its challenge and
// reveal is deleted. The code is compared in constant time and accepted only
// after the reveal was verified (ErrRevealPending). A wrong code returns
// ErrWrongSafetyCode; after MaxApproveAttempts wrong codes the request is
// rejected and ErrTooManyAttempts returned.
//
// The ACL entry is built from the pinned request bytes the code was computed
// from (§17.2 step 4). If the request in the folder differs from them, the
// approval is aborted (ErrContested, ErrBadRequest or ErrNoRequest) before
// anything is written. Once the ACL version is accepted, the Approval is
// returned even if a later step (marking the invite used, its marker,
// deleting the request files) fails: the device is in the ACL and the pin
// is gone, so the returned RequestHash is the only source for its
// enrollment checkpoint.
//
// Approve writes no enrollment checkpoint, without which the device cannot
// finish its join. The app approves with engine.Engine.Approve, which uses
// ApproveWithCheckpoint; Approve alone is for tests that write their own.
func (c *Club) Approve(ctx context.Context, deviceID, code string) (*Approval, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.approve(ctx, deviceID, code, nil)
}

// ApproveWithCheckpoint is Approve that also writes the device's enrollment
// checkpoint (ADR 0005) with the scopes starts returns. If starts fails,
// nothing is approved. If an earlier attempt failed or crashed after its ACL
// version was published, the device is already listed: that approval is then
// finished from its record, without asking for the code again. Whatever an
// error leaves open, a further call or ResumeCheckpoints completes.
func (c *Club) ApproveWithCheckpoint(ctx context.Context, deviceID, code string, starts ScopeStarts) (*Approval, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.approve(ctx, deviceID, code, starts)
}

// approve is Approve (starts nil) and ApproveWithCheckpoint. Callers hold
// c.mu.
func (c *Club) approve(ctx context.Context, deviceID, code string, starts ScopeStarts) (*Approval, error) {
	if c.blocked != "" {
		return nil, ErrSyncBlocked
	}
	if _, err := c.refresh(ctx); err != nil {
		return nil, err
	}
	if head := c.head(); starts != nil && c.isAdmin(head) && head.Device(deviceID) != nil {
		r, err := c.loadIssued(ctx, deviceID)
		if err != nil {
			return nil, err
		}
		if r != nil && (!r.closed.Valid || !r.uploaded.Valid && r.code.Valid) {
			return c.completeApproval(ctx, r, nil, starts)
		}
	}
	// Checked before the code, so that no attempt is used up; mutate checks
	// again after its own refresh.
	if c.fork != nil {
		return nil, &ForkError{c.fork}
	}
	reqs, err := c.joinRequests(ctx)
	if err != nil {
		return nil, err
	}
	var req *JoinRequest
	for i := range reqs {
		if reqs[i].DeviceID == deviceID {
			req = &reqs[i]
		}
	}
	if req == nil {
		return nil, ErrNoRequest
	}
	if req.Err != nil {
		return nil, req.Err
	}
	if !req.Ready {
		return nil, ErrRevealPending
	}
	p, err := c.loadPin(ctx, req.InviteID)
	if err != nil {
		return nil, err
	}
	if p == nil || p.deviceID != deviceID || p.failed != "" || p.reveal == nil || !bytes.Equal(p.request, req.raw) {
		return nil, errPinMismatch
	}
	entry, err := pinnedDevice(p)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(identity.SafetyCode(p.hash, p.challenge, p.reveal))) != 1 {
		var n int
		if err := c.db.QueryRowContext(ctx,
			`UPDATE sync_join_pins SET wrong_codes = wrong_codes + 1 WHERE invite_id = ? RETURNING wrong_codes`,
			p.inviteID).Scan(&n); err != nil {
			return nil, err
		}
		if n >= MaxApproveAttempts {
			if err := c.rejectRequest(ctx, deviceID); err != nil {
				return nil, err
			}
			return nil, ErrTooManyAttempts
		}
		return nil, fmt.Errorf("%w (%d of %d attempts)", ErrWrongSafetyCode, n, MaxApproveAttempts)
	}
	// The role comes from the invite the pinned request names (req.Role was
	// read for req.InviteID, which equals p.inviteID).
	entry.Role = req.Role
	var scopes map[db.Scope]checkpoint.Scope
	v, err := c.mutate(ctx, nil, "", nil, func(next *acl.ACL) error {
		if _, ok := next.Roles[entry.Role]; !ok {
			return fmt.Errorf("%w: %s", ErrUnknownRole, entry.Role)
		}
		d := entry
		d.AddedIn = next.Version
		next.Devices = append(next.Devices, d)
		if starts == nil {
			return nil
		}
		// Before anything is written to the folder: the checkpoint's content,
		// so that an approval it cannot be built for fails here, and then its
		// planned id with the pinned request hash.
		var err error
		if scopes, err = starts(ctx, c.checkpointView(next, d.DeviceID)); err != nil {
			return err
		}
		return c.planCheckpoint(ctx, p)
	})
	if err != nil {
		return nil, err
	}
	if starts != nil {
		r, err := c.loadIssued(ctx, deviceID)
		if err == nil && r == nil {
			err = errors.New("club: the planned checkpoint is gone")
		}
		if err != nil {
			return &Approval{Version: v, RequestHash: p.hash}, err
		}
		return c.completeApproval(ctx, r, scopes, starts)
	}
	out := &Approval{Version: v, RequestHash: p.hash}
	if _, err := c.db.ExecContext(ctx, `UPDATE sync_invites SET used_at = ?, used_by = ? WHERE invite_id = ?`,
		db.FormatTime(c.Now().UTC()), entry.DeviceID, p.inviteID); err != nil {
		return out, err
	}
	if _, err := c.db.ExecContext(ctx, `DELETE FROM sync_join_pins WHERE invite_id = ?`, p.inviteID); err != nil {
		return out, err
	}
	if err := c.publishInviteMarkerByID(ctx, p.inviteID); err != nil {
		return out, err
	}
	return out, c.deleteRequest(ctx, entry.DeviceID)
}

// pinnedDevice returns the ACL entry for the pinned request p, decoded from
// the pinned bytes (without role and AddedIn). The bytes passed
// checkRequest when they were pinned; the fields that name the device are
// checked again so an entry can never name another device than the pin.
func pinnedDevice(p *pin) (acl.Device, error) {
	var req joinRequest
	if err := wire.DecodeStrict(p.request, &req); err != nil || req.Type != joinType ||
		req.DeviceID != p.deviceID || req.InviteID != p.inviteID {
		return acl.Device{}, errPinMismatch
	}
	pub, err := wire.ParsePublicKey(req.SignPub)
	if err != nil || identity.DeviceID(pub) != req.DeviceID {
		return acl.Device{}, errPinMismatch
	}
	// An app version without this limit may have pinned it.
	if acl.CheckNames(req.Person, req.DeviceName) != nil {
		return acl.Device{}, ErrBadRequest
	}
	return acl.Device{
		DeviceID: req.DeviceID, SignPub: req.SignPub, AgeRecipient: req.AgeRecipient,
		Person: req.Person, DeviceName: req.DeviceName, Status: acl.StatusActive,
	}, nil
}

// RejectRequest deletes a join request without admitting the device. The
// device learns about it from a signed rejection notice next to the request.
// A device that is already in the ACL cannot be rejected (ErrAlreadyListed),
// only revoked: the notice would make it leave a club that lists it as
// active. The ACL is read again first, since an approval may have failed
// right after publishing its version.
func (c *Club) RejectRequest(ctx context.Context, deviceID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blocked != "" {
		return ErrSyncBlocked
	}
	if _, err := c.refresh(ctx); err != nil {
		return err
	}
	head := c.head()
	if !c.isAdmin(head) {
		return ErrNotAdmin
	}
	if !layout.ValidDeviceID(deviceID) {
		return ErrNoRequest
	}
	if head.Device(deviceID) != nil {
		return ErrAlreadyListed
	}
	return c.rejectRequest(ctx, deviceID)
}

// rejectRequest writes the rejection notice, then deletes the request with
// its challenge and reveal and the pinned state. The invite keeps its
// "challenge issued" flag, so any later request for it contests it.
func (c *Club) rejectRequest(ctx context.Context, deviceID string) error {
	if err := c.writeRejection(ctx, deviceID); err != nil {
		return err
	}
	if err := c.deleteRequest(ctx, deviceID); err != nil {
		return err
	}
	_, err := c.db.ExecContext(ctx, `DELETE FROM sync_join_pins WHERE device_id = ?`, deviceID)
	return err
}

// deleteRequest deletes the request of deviceID with its signature,
// challenge and reveal.
func (c *Club) deleteRequest(ctx context.Context, deviceID string) error {
	path := layout.RequestPath(deviceID)
	for _, p := range []string{path, layout.SigPath(path), layout.ChallengePath(deviceID), layout.RevealPath(deviceID)} {
		if err := c.tr.Delete(ctx, p); err != nil {
			return err
		}
	}
	return nil
}
