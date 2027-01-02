package club

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// ErrSyncBlocked is returned by every sync and admin action of a club whose
// database was restored from a backup whose sync state could not be checked
// against the replaced one (docs/sync-protocol.md §8.4, "Restoring a
// database backup"). Restoring a database the block can be checked against
// (such as the copy kept before the restore) lifts it; a joining device can
// also cancel its join. A switch to another database file can also block and
// lift, but is refused in some cases instead (CarryOverSwitched).
var ErrSyncBlocked = errors.New("club: sync is blocked after restoring a backup")

// Reasons why sync is blocked after a restore (sync_club.restore_blocked).
const (
	// BlockUnverified: no sync state of an earlier database is known to
	// check the restored one against (no previous database, it could not be
	// opened, or it was itself blocked without remembered marks).
	BlockUnverified = "unverified"
	// BlockOtherClub: the backup belongs to another club than the replaced
	// database.
	BlockOtherClub = "other_club"
	// BlockOtherDevice: the backup was made with another device identity.
	BlockOtherDevice = "other_device"
	// BlockACLMismatch: the backup's ACL chain is newer than the replaced
	// one but does not extend it.
	BlockACLMismatch = "acl_mismatch"
	// BlockStreamMismatch: the backup holds a different own segment at a
	// sequence number the replaced database had already used.
	BlockStreamMismatch = "stream_mismatch"
)

// RestoreMarks are the high-water marks of a database's sync state that a
// restore must never move backwards (§8.4, §11.3): the accepted ACL chain,
// this device's stream positions and the files still to upload, invites, scope
// keys and key drafts, clock epochs.
type RestoreMarks struct {
	ClubID      string       `json:"club_id"`
	RootSignPub string       `json:"root_sign_pub"`
	DeviceID    string       `json:"device_id"`
	Status      string       `json:"status"`
	ACLVersion  uint64       `json:"acl_version"`
	ACLHash     string       `json:"acl_hash,omitempty"`
	ACL         []markACL    `json:"acl"`
	Streams     []markStream `json:"streams"`
	Uploads     []markUpload `json:"uploads"`
	Invites     []markInvite `json:"invites"`
	Keys        []markKey    `json:"keys"`
	KeyDrafts   []markKey    `json:"key_drafts"`
	// SpareKeys are the keys an earlier restore found no room for
	// (sync_spare_keys); absent in marks of older app versions.
	SpareKeys   []markKey         `json:"spare_keys,omitempty"`
	ClockEpochs map[string]uint64 `json:"clock_epochs"`
	// KeyRecipients are the devices this one stored as maybe having a key
	// (sync_key_recipients; ADR 0012, section 4). A restore never forgets one.
	KeyRecipients []markRecipient `json:"key_recipients,omitempty"`
	// Join is the state of the enrollment checkpoint (ADR 0005, section 8);
	// nil in marks remembered before it existed.
	Join *markJoin `json:"join,omitempty"`
	// RebuildPending are the scopes whose rebuild after a revocation is
	// pending (sync_rebuild_pending, §17.4). A restore never drops one: the
	// restored data may still hold effects of the invalidated segments.
	RebuildPending []markPending `json:"rebuild_pending,omitempty"`
	// UnreachedFloors are the floors of the pinned enrollment checkpoint not
	// reached yet (sync_checkpoint_floors without reached_at; ADR 0005,
	// section 8). A restore never marks one reached: the restored data may
	// lack what the pinning admin had.
	UnreachedFloors []markFloor `json:"unreached_floors,omitempty"`
	// StartFloors are the floors this device named in its approvals
	// (sync_start_floors, §8.4). A later approval never names lower ones, also not
	// after a restore.
	StartFloors []markStartFloor `json:"start_floors,omitempty"`
	// Issued are the enrollment checkpoints this admin device wrote or
	// planned (sync_issued_checkpoints; ADR 0005, section 8). A restore
	// neither lets one be built a second time nor gives a rejected receipt
	// new attempts.
	Issued []markIssued `json:"issued_checkpoints,omitempty"`
	// Branches are the ACL versions outside the accepted chain
	// (sync_acl_branches, §8.3). A restore never forgets an undecided fork,
	// nor the versions the root key made this device leave.
	Branches []markBranch `json:"acl_branches,omitempty"`
	// Voids are the recorded runs of void segments (sync_void_runs, §13.2).
	Voids []markVoid `json:"void_runs,omitempty"`
	// BaseInvalid are the invalid segments found below the bases of the scopes
	// (sync_base_invalid, §15.1).
	BaseInvalid []markBaseInvalid `json:"base_invalid,omitempty"`
	// Verdicts say whether snapshots hold the changes they claim to hold
	// (sync_snapshot_verdicts; ADR 0015, section 1).
	Verdicts []markVerdict `json:"snapshot_verdicts,omitempty"`
	// FloorsReached are the scopes that reached all their floors once
	// (sync_scope_marks.floors_reached; ADR 0014, section 5). The mark beside it is not
	// carried over: it belongs to the restored state.
	FloorsReached []string `json:"floors_reached,omitempty"`
	// PinnedTypes are the known types of pinned snapshots (sync_pinned_types).
	PinnedTypes []markPinnedType `json:"pinned_types,omitempty"`
	// Undone are the final erasures that did not count (sync_undone_purges, §8.3).
	Undone []markUndone `json:"undone_purges,omitempty"`

	// remembered is set for marks read from sync_restore_marks, which hold no
	// secrets (forRemembering).
	remembered bool
}

// markFloor is a row of sync_checkpoint_floors whose floor is not reached.
type markFloor struct {
	Scope    string `json:"scope"`
	DeviceID string `json:"device_id"`
	Seq      int64  `json:"seq"`
	Hash     string `json:"hash"`
	// ForkSeenAt is set when the stream's device signed another segment at
	// seq (fork_seen_at): the floor is never reached and every sync warns.
	ForkSeenAt *string `json:"fork_seen_at,omitempty"`
	// BaseForkSeq and BaseForkAuthor are set when the segment right after
	// the pinned snapshot's frontier forks from its header (base_fork_seq,
	// base_fork_author): the floor is never reached and every sync warns.
	BaseForkSeq    *int64  `json:"base_fork_seq,omitempty"`
	BaseForkAuthor *string `json:"base_fork_author,omitempty"`
}

// markPending is a row of sync_rebuild_pending.
type markPending struct {
	Scope           string  `json:"scope"`
	DeviceID        string  `json:"device_id"`
	CauseScope      string  `json:"cause_scope"`
	CutoffSeq       *int64  `json:"cutoff_seq"`
	CutoffHash      *string `json:"cutoff_hash"`
	Reason          string  `json:"reason"`
	SecurityWarning bool    `json:"security_warning"`
	// Branch is sync_rebuild_pending.acl_branch.
	Branch bool `json:"acl_branch,omitempty"`
	// Unchecked is sync_rebuild_pending.unchecked. Marks remembered by an
	// earlier app version lack it; the check is due again after a restore.
	Unchecked bool `json:"unchecked,omitempty"`
	// Checked tells a row with Branch that is not unchecked, because only its
	// base lacks changes (§8.3), from one of such marks.
	Checked   bool   `json:"checked,omitempty"`
	Since     string `json:"since"`
	UpdatedAt string `json:"updated_at"`
}

// markJoin is the enrollment checkpoint state of sync_club: the fixed file,
// the code attempts, a failed join and the pinned checkpoint. Once a file is
// fixed, the join failed or a checkpoint is pinned, a restore never takes
// that back (ADR 0005, sections 4 and 8): otherwise a backup from before
// fixing would let a second file be fixed, a second chance for someone who
// overheard the code.
type markJoin struct {
	RequestHash []byte  `json:"request_hash,omitempty"`
	ActiveSeen  *string `json:"active_seen_at"`
	Path        *string `json:"path"`
	FileHash    []byte  `json:"file_hash,omitempty"`
	Plaintext   []byte  `json:"plaintext,omitempty"`
	Receipt     *string `json:"receipt"`
	FixedAt     *string `json:"fixed_at"`
	Failed      *string `json:"failed"`
	Attempts    int     `json:"attempts"`
	CodeOK      *string `json:"code_ok_at"`
	PinnedAt    *string `json:"pinned_at"`
	Body        []byte  `json:"body,omitempty"`
	Author      *string `json:"author"`
	// Done is the exact bytes of the completion note, DoneAt when it was
	// recorded as written and DeletedAt when the fixed checkpoint file was
	// deleted (ADR 0005, section 3).
	Done      []byte  `json:"done,omitempty"`
	DoneAt    *string `json:"done_at,omitempty"`
	DeletedAt *string `json:"deleted_at,omitempty"`
	// Required is sync_club.checkpoint_required: the device joined with an
	// invite and has to pin a checkpoint. A restore never drops it.
	Required bool `json:"checkpoint_required,omitempty"`
}

// settled reports whether j holds state a restore must keep: a fixed file,
// a failed join or a pinned checkpoint.
func (j *markJoin) settled() bool {
	return j != nil && (j.Path != nil || j.Failed != nil || j.PinnedAt != nil)
}

type markACL struct {
	Version uint64 `json:"version"`
	Hash    string `json:"hash"`
	Body    []byte `json:"body"`
	Sig     []byte `json:"sig"`
}

// markBranch is a row of sync_acl_branches.
type markBranch struct {
	markACL
	SeenAt string  `json:"seen_at"`
	LeftAt *string `json:"left_at,omitempty"`
	// Accepted is set when data was applied under the version: the replaced
	// database had left it, or the backup had it in its chain.
	Accepted bool `json:"accepted,omitempty"`
}

// markVoid is a row of sync_void_runs.
type markVoid struct {
	DeviceID    string `json:"device_id"`
	Scope       string `json:"scope"`
	First       uint64 `json:"first_seq"`
	Last        uint64 `json:"last_seq"`
	PrevHash    string `json:"prev_hash"`
	LastHash    string `json:"last_hash"`
	Causes      string `json:"causes"`
	ChainBroken bool   `json:"chain_broken,omitempty"`
}

// markBaseInvalid is a row of sync_base_invalid.
type markBaseInvalid struct {
	Scope    string `json:"scope"`
	BaseHash string `json:"base_hash"`
	DeviceID string `json:"device_id"`
	Seq      uint64 `json:"seq"`
	// ACLHead is empty if it is not known, as in marks of an app version before migration
	// 72.
	ACLHead string `json:"acl_head,omitempty"`
}

// markVerdict is a row of sync_snapshot_verdicts.
type markVerdict struct {
	Hash     string          `json:"hash"`
	ACLHead  string          `json:"acl_head"`
	Scope    string          `json:"scope"`
	Path     string          `json:"path"`
	Verdict  string          `json:"verdict"`
	Gap      bool            `json:"gap,omitempty"`
	Segments json.RawMessage `json:"segments"`
}

// markPinnedType is a row of sync_pinned_types.
type markPinnedType struct {
	Scope string `json:"scope"`
	Hash  string `json:"hash"`
	Type  string `json:"type"`
}

// markUndone is a row of sync_undone_purges.
type markUndone struct {
	Table string `json:"t"`
	PK    string `json:"pk"`
	// HLC names the erasure, or is "" if that is not known: in marks of older app
	// versions, and for an erasure of another device.
	HLC     string `json:"hlc,omitempty"`
	Scope   string `json:"scope"`
	Own     bool   `json:"own,omitempty"`
	NotedAt string `json:"noted_at"`
	// Sent is whether a segment of this device held it, or nil if not known, as in
	// marks of older app versions.
	Sent *bool `json:"sent,omitempty"`
	// Changes are the HLCs of the changes it took values from before they were sent
	// (sync_erased_changes); absent in marks of older app versions.
	Changes []string `json:"changes,omitempty"`
}

type markStream struct {
	Scope    string  `json:"scope"`
	Seq      uint64  `json:"seq"`
	Hash     *string `json:"hash"`
	Status   string  `json:"status"`
	Failures int     `json:"failures"`
	Detail   string  `json:"detail"`
	// SnapshotOwed: the device read own segments of the scope back and has
	// written no snapshot since (migration 52). Absent in older marks.
	SnapshotOwed bool `json:"snapshot_owed,omitempty"`
	// SnapshotFloor is the HLC from which on the device's own snapshots of the
	// scope count (migration 66), or "". Absent in older marks.
	SnapshotFloor string `json:"snapshot_floor,omitempty"`
}

// markStartFloor is a row of sync_start_floors.
type markStartFloor struct {
	Scope    string `json:"scope"`
	DeviceID string `json:"device_id"`
	Author   string `json:"author"`
	Seq      uint64 `json:"seq"`
	Hash     string `json:"hash"`
}

type markUpload struct {
	Path      string `json:"path"`
	Data      []byte `json:"data"`
	CreatedAt string `json:"created_at"`
}

// markInvite is an invite of the replaced database. Remembered marks
// (sync_restore_marks) keep only InviteID, UsedAt and UsedBy: the secret
// stays only in sync_invites (see forRemembering).
type markInvite struct {
	InviteID  string  `json:"invite_id"`
	Secret    []byte  `json:"secret,omitempty"`
	Role      string  `json:"role,omitempty"`
	Person    string  `json:"person,omitempty"`
	CreatedAt string  `json:"created_at,omitempty"`
	ExpiresAt string  `json:"expires_at,omitempty"`
	UsedAt    *string `json:"used_at"`
	UsedBy    *string `json:"used_by"`
	// Version of the invite code; 0 in marks of older app versions (v1).
	Version int `json:"version,omitempty"`
}

type markKey struct {
	Scope   string `json:"scope"`
	Epoch   uint64 `json:"epoch"`
	Wrapped []byte `json:"wrapped"`
	// Draft is set for a spare key that was a draft (sync_spare_keys.draft).
	Draft bool `json:"draft,omitempty"`
}

// markRecipient is a row of sync_key_recipients.
type markRecipient struct {
	Scope     string `json:"scope"`
	Check     string `json:"key_check"`
	Recipient string `json:"recipient"`
	Found     bool   `json:"found,omitempty"`
}

// PreviousSyncState is what a restore carries over from the database it
// replaces.
type PreviousSyncState struct {
	// HLC is the replaced database's clock; the restored clock never falls
	// behind it (§12).
	HLC string
	// Trusted are the newest high-water marks known for the replaced
	// database, or nil if there are none (no club, or blocked without
	// remembered marks).
	Trusted *RestoreMarks
	// own are the marks of the club in the replaced database, also if it is
	// blocked; nil without a club. They only say which club and device it is
	// (CarryOverSwitched).
	own *RestoreMarks
	// location is the storage location (sync_club.transport) of own, or "" if
	// none is recorded.
	location string
}

// TxBeginner is a database or one connection to it.
type TxBeginner interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

// ReadPreviousSyncState reads the sync state of the database a restore is
// about to replace, or a switch to leave. For a club that is not blocked these
// are its own marks; otherwise the marks it remembered from an earlier restore
// or switch, if any. Those were always set from a database in use on this
// device, never taken from a backup. The caller makes sure nothing writes to
// conn meanwhile.
func ReadPreviousSyncState(ctx context.Context, conn TxBeginner) (*PreviousSyncState, error) {
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	prev := &PreviousSyncState{}
	if err := tx.QueryRowContext(ctx, `SELECT hlc FROM sync_device WHERE id = 1`).Scan(&prev.HLC); err != nil {
		return nil, fmt.Errorf("club: read clock: %w", err)
	}
	own, blocked, err := readMarks(ctx, tx)
	if err != nil {
		return nil, err
	}
	prev.own = own
	if own != nil {
		if err := tx.QueryRowContext(ctx, `SELECT iif(transport = '{}', '', transport) FROM sync_club WHERE id = 1`).Scan(&prev.location); err != nil {
			return nil, fmt.Errorf("club: read storage location: %w", err)
		}
	}
	if own != nil && blocked == "" {
		prev.Trusted = own
		return prev, nil
	}
	prev.Trusted, err = readRemembered(ctx, tx)
	if err != nil {
		return nil, err
	}
	return prev, nil
}

// readMarks returns the marks of the club in this database and its block
// reason, or nil if there is no club.
func readMarks(ctx context.Context, q queryer) (*RestoreMarks, string, error) {
	m := &RestoreMarks{ClockEpochs: map[string]uint64{}}
	var aclHash, blocked, deviceID sql.NullString
	err := q.QueryRowContext(ctx,
		`SELECT c.club_id, c.root_sign_pub, c.status, c.acl_version, c.acl_hash, c.restore_blocked, d.device_id
		 FROM sync_club c, sync_device d WHERE c.id = 1 AND d.id = 1`).
		Scan(&m.ClubID, &m.RootSignPub, &m.Status, &m.ACLVersion, &aclHash, &blocked, &deviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("club: read club state: %w", err)
	}
	m.ACLHash, m.DeviceID = aclHash.String, deviceID.String

	j := &markJoin{}
	var seen, path, receipt, fixedAt, failed, codeOK, pinnedAt, author, doneAt, deletedAt sql.NullString
	if err := q.QueryRowContext(ctx,
		`SELECT join_request_hash, join_active_seen_at, checkpoint_path, checkpoint_file_hash, checkpoint_plaintext, checkpoint_receipt,
		   checkpoint_fixed_at, join_failed, checkpoint_code_attempts, checkpoint_code_ok_at, checkpoint_pinned_at, checkpoint_body, checkpoint_author,
		   checkpoint_required = 1, checkpoint_done, checkpoint_done_at, checkpoint_deleted_at
		 FROM sync_club WHERE id = 1`).
		Scan(&j.RequestHash, &seen, &path, &j.FileHash, &j.Plaintext, &receipt, &fixedAt, &failed, &j.Attempts, &codeOK, &pinnedAt, &j.Body, &author,
			&j.Required, &j.Done, &doneAt, &deletedAt); err != nil {
		return nil, "", fmt.Errorf("club: read checkpoint state: %w", err)
	}
	j.ActiveSeen, j.Path, j.Receipt, j.FixedAt = nullPtr(seen), nullPtr(path), nullPtr(receipt), nullPtr(fixedAt)
	j.Failed, j.CodeOK, j.PinnedAt, j.Author = nullPtr(failed), nullPtr(codeOK), nullPtr(pinnedAt), nullPtr(author)
	j.DoneAt, j.DeletedAt = nullPtr(doneAt), nullPtr(deletedAt)
	m.Join = j

	if err := scanAll(ctx, q, `SELECT version, hash, body, sig FROM sync_acl ORDER BY version`, func(r scanner) error {
		var a markACL
		if err := r.Scan(&a.Version, &a.Hash, &a.Body, &a.Sig); err != nil {
			return err
		}
		m.ACL = append(m.ACL, a)
		return nil
	}); err != nil {
		return nil, "", fmt.Errorf("club: read ACL chain: %w", err)
	}
	if err := scanAll(ctx, q, `SELECT version, hash, body, sig, seen_at, left_at, recheck IS NOT NULL FROM sync_acl_branches ORDER BY version, hash`, func(r scanner) error {
		var b markBranch
		var left sql.NullString
		if err := r.Scan(&b.Version, &b.Hash, &b.Body, &b.Sig, &b.SeenAt, &left, &b.Accepted); err != nil {
			return err
		}
		b.LeftAt = nullPtr(left)
		m.Branches = append(m.Branches, b)
		return nil
	}); err != nil {
		return nil, "", fmt.Errorf("club: read competing ACL versions: %w", err)
	}
	if err := scanAll(ctx, q,
		`SELECT device_id, scope, first_seq, last_seq, prev_hash, last_hash, causes, chain_broken FROM sync_void_runs ORDER BY device_id, scope, first_seq`,
		func(r scanner) error {
			var v markVoid
			if err := r.Scan(&v.DeviceID, &v.Scope, &v.First, &v.Last, &v.PrevHash, &v.LastHash, &v.Causes, &v.ChainBroken); err != nil {
				return err
			}
			m.Voids = append(m.Voids, v)
			return nil
		}); err != nil {
		return nil, "", fmt.Errorf("club: read void segments: %w", err)
	}
	if err := scanAll(ctx, q, `SELECT scope, base_hash, device_id, seq, acl_head FROM sync_base_invalid ORDER BY scope, base_hash, device_id, seq, acl_head`, func(r scanner) error {
		var b markBaseInvalid
		if err := r.Scan(&b.Scope, &b.BaseHash, &b.DeviceID, &b.Seq, &b.ACLHead); err != nil {
			return err
		}
		m.BaseInvalid = append(m.BaseInvalid, b)
		return nil
	}); err != nil {
		return nil, "", fmt.Errorf("club: read invalid segments below the bases: %w", err)
	}
	if err := scanAll(ctx, q, `SELECT hash, acl_head, scope, path, verdict, gap, segments FROM sync_snapshot_verdicts ORDER BY hash, acl_head`, func(r scanner) error {
		var v markVerdict
		var segments string
		err := r.Scan(&v.Hash, &v.ACLHead, &v.Scope, &v.Path, &v.Verdict, &v.Gap, &segments)
		v.Segments = json.RawMessage(segments)
		m.Verdicts = append(m.Verdicts, v)
		return err
	}); err != nil {
		return nil, "", fmt.Errorf("club: read checks of snapshots: %w", err)
	}
	if err := scanAll(ctx, q, `SELECT scope FROM sync_scope_marks WHERE floors_reached = 1 ORDER BY scope`, func(r scanner) error {
		var s string
		err := r.Scan(&s)
		m.FloorsReached = append(m.FloorsReached, s)
		return err
	}); err != nil {
		return nil, "", fmt.Errorf("club: read scopes that reached their floors: %w", err)
	}
	if err := scanAll(ctx, q, `SELECT scope, hash, type FROM sync_pinned_types ORDER BY scope, hash`, func(r scanner) error {
		var p markPinnedType
		err := r.Scan(&p.Scope, &p.Hash, &p.Type)
		m.PinnedTypes = append(m.PinnedTypes, p)
		return err
	}); err != nil {
		return nil, "", fmt.Errorf("club: read types of pinned snapshots: %w", err)
	}
	if m.Undone, err = readUndone(ctx, q); err != nil {
		return nil, "", err
	}
	if err := scanAll(ctx, q,
		`SELECT scope, seq, hash, status, failures, detail, snapshot_owed, snapshot_floor FROM sync_streams WHERE device_id = ? ORDER BY scope`,
		func(r scanner) error {
			var s markStream
			var hash sql.NullString
			if err := r.Scan(&s.Scope, &s.Seq, &hash, &s.Status, &s.Failures, &s.Detail, &s.SnapshotOwed, &s.SnapshotFloor); err != nil {
				return err
			}
			s.Hash = nullPtr(hash)
			m.Streams = append(m.Streams, s)
			return nil
		}, m.DeviceID); err != nil {
		return nil, "", fmt.Errorf("club: read own streams: %w", err)
	}
	if err := scanAll(ctx, q, `SELECT scope, device_id, author, seq, hash FROM sync_start_floors ORDER BY scope, device_id, author`, func(r scanner) error {
		var f markStartFloor
		err := r.Scan(&f.Scope, &f.DeviceID, &f.Author, &f.Seq, &f.Hash)
		m.StartFloors = append(m.StartFloors, f)
		return err
	}); err != nil {
		return nil, "", fmt.Errorf("club: read floors of approvals: %w", err)
	}
	if err := scanAll(ctx, q, `SELECT path, data, created_at FROM sync_uploads ORDER BY path`, func(r scanner) error {
		var u markUpload
		if err := r.Scan(&u.Path, &u.Data, &u.CreatedAt); err != nil {
			return err
		}
		m.Uploads = append(m.Uploads, u)
		return nil
	}); err != nil {
		return nil, "", fmt.Errorf("club: read pending uploads: %w", err)
	}
	if err := scanAll(ctx, q,
		`SELECT invite_id, secret, role, person, created_at, expires_at, used_at, used_by, version FROM sync_invites ORDER BY invite_id`,
		func(r scanner) error {
			var i markInvite
			var usedAt, usedBy sql.NullString
			if err := r.Scan(&i.InviteID, &i.Secret, &i.Role, &i.Person, &i.CreatedAt, &i.ExpiresAt, &usedAt, &usedBy, &i.Version); err != nil {
				return err
			}
			i.UsedAt, i.UsedBy = nullPtr(usedAt), nullPtr(usedBy)
			m.Invites = append(m.Invites, i)
			return nil
		}); err != nil {
		return nil, "", fmt.Errorf("club: read invites: %w", err)
	}
	for _, t := range []struct {
		table string
		dst   *[]markKey
	}{{"sync_keys", &m.Keys}, {"sync_key_drafts", &m.KeyDrafts}} {
		if err := scanAll(ctx, q, `SELECT scope, epoch, wrapped FROM `+t.table+` ORDER BY scope, epoch`, func(r scanner) error {
			var k markKey
			if err := r.Scan(&k.Scope, &k.Epoch, &k.Wrapped); err != nil {
				return err
			}
			*t.dst = append(*t.dst, k)
			return nil
		}); err != nil {
			return nil, "", fmt.Errorf("club: read %s: %w", t.table, err)
		}
	}
	if m.SpareKeys, err = readSpares(ctx, q); err != nil {
		return nil, "", fmt.Errorf("club: read spare keys: %w", err)
	}
	if err := scanAll(ctx, q, `SELECT scope, key_check, recipient, found FROM sync_key_recipients ORDER BY scope, key_check, recipient`, func(r scanner) error {
		var k markRecipient
		err := r.Scan(&k.Scope, &k.Check, &k.Recipient, &k.Found)
		m.KeyRecipients = append(m.KeyRecipients, k)
		return err
	}); err != nil {
		return nil, "", fmt.Errorf("club: read recipients of keys: %w", err)
	}
	if err := scanAll(ctx, q, `SELECT scope, clock_epoch FROM sync_clock_epochs`, func(r scanner) error {
		var s string
		var e uint64
		if err := r.Scan(&s, &e); err != nil {
			return err
		}
		m.ClockEpochs[s] = e
		return nil
	}); err != nil {
		return nil, "", fmt.Errorf("club: read clock epochs: %w", err)
	}
	if err := scanAll(ctx, q,
		`SELECT scope, device_id, cause_scope, cutoff_seq, cutoff_hash, reason, security_warning, acl_branch, unchecked, since, updated_at
		 FROM sync_rebuild_pending ORDER BY scope`,
		func(r scanner) error {
			var p markPending
			var seq sql.NullInt64
			var hash sql.NullString
			if err := r.Scan(&p.Scope, &p.DeviceID, &p.CauseScope, &seq, &hash, &p.Reason, &p.SecurityWarning, &p.Branch, &p.Unchecked, &p.Since, &p.UpdatedAt); err != nil {
				return err
			}
			if seq.Valid {
				p.CutoffSeq = &seq.Int64
			}
			p.CutoffHash = nullPtr(hash)
			p.Checked = p.Branch && !p.Unchecked
			m.RebuildPending = append(m.RebuildPending, p)
			return nil
		}); err != nil {
		return nil, "", fmt.Errorf("club: read pending rebuilds: %w", err)
	}
	if err := scanAll(ctx, q,
		`SELECT scope, device_id, seq, hash, fork_seen_at, base_fork_seq, base_fork_author FROM sync_checkpoint_floors WHERE reached_at IS NULL ORDER BY scope, device_id`,
		func(r scanner) error {
			var f markFloor
			if err := r.Scan(&f.Scope, &f.DeviceID, &f.Seq, &f.Hash, &f.ForkSeenAt, &f.BaseForkSeq, &f.BaseForkAuthor); err != nil {
				return err
			}
			m.UnreachedFloors = append(m.UnreachedFloors, f)
			return nil
		}); err != nil {
		return nil, "", fmt.Errorf("club: read checkpoint floors: %w", err)
	}
	if m.Issued, err = readIssuedMarks(ctx, q); err != nil {
		return nil, "", fmt.Errorf("club: read issued checkpoints: %w", err)
	}
	return m, blocked.String, nil
}

// readUndone returns the final erasures noted as not counting, with the changes they
// took values from before they were sent.
func readUndone(ctx context.Context, q queryer) ([]markUndone, error) {
	var out []markUndone
	err := scanAll(ctx, q,
		`SELECT tbl, pk, hlc, scope, own, noted_at, sent, (SELECT json_group_array(c.hlc) FROM sync_erased_changes c
		   WHERE c.tbl = u.tbl AND c.pk = u.pk AND c.purge_hlc = u.hlc)
		 FROM sync_undone_purges u ORDER BY tbl, pk, hlc`, func(r scanner) error {
			var u markUndone
			var changes string
			if err := r.Scan(&u.Table, &u.PK, &u.HLC, &u.Scope, &u.Own, &u.NotedAt, &u.Sent, &changes); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(changes), &u.Changes); err != nil {
				return err
			}
			out = append(out, u)
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("club: read undone erasures: %w", err)
	}
	return out, nil
}

var errMarksUnreadable = errors.New("remembered marks are unreadable")

func readRemembered(ctx context.Context, q queryer) (*RestoreMarks, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT marks FROM sync_restore_marks WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("club: read remembered marks: %w", err)
	}
	var m RestoreMarks
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, fmt.Errorf("club: %w: %w", errMarksUnreadable, err)
	}
	m.remembered = true
	return &m, nil
}

// CarryOverSyncState brings the sync state of a restored database (conn, not
// yet in use) up to the marks of the database it replaces (§8.4): the ACL
// chain, own stream positions and pending uploads, invites, scope keys and
// clock never fall behind. The positions of the other devices stay those of the
// backup, so every scope counts as unread until a sync has gone through it
// (§17.4). If the marks cannot be carried over safely, sync
// of the restored club is blocked and the marks are remembered, so a later
// restore can still be checked against them; the returned reason is then not
// empty. Everything happens in one transaction: on error nothing is changed.
func CarryOverSyncState(ctx context.Context, conn *sql.DB, prev *PreviousSyncState) (string, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	reason, err := carryOver(ctx, tx, prev)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return reason, nil
}

func carryOver(ctx context.Context, tx *sql.Tx, prev *PreviousSyncState) (string, error) {
	var trusted *RestoreMarks
	if prev != nil {
		trusted = prev.Trusted
		if err := raiseClock(ctx, tx, prev.HLC); err != nil {
			return "", err
		}
	}
	for _, q := range forgetAccepted {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return "", err
		}
	}
	// The positions of the other devices are those of the backup, which may lie
	// behind what they wrote since. Until the next sync has read on from them,
	// no cutoff may be taken from them without asking (§17.4). This comes before
	// all branches, as a blocked club can be released by a later restore.
	if err := markAllUnread(ctx, tx); err != nil {
		return "", err
	}
	res, _, err := readMarks(ctx, tx)
	if err != nil {
		return "", err
	}
	// Marks that came with the backup (its sync_restore_marks) are never
	// trusted: otherwise a backup could bring the marks that lift its own
	// block. Only marks of the replaced database are remembered.
	if res == nil {
		// The backup has no club. Keep the marks of the replaced database
		// for a later restore of a club backup.
		return "", remember(ctx, tx, trusted)
	}

	// A backup that was blocked itself is released only by marks it can be
	// raised to: they are newer than anything it was blocked against.
	reason := incompatible(trusted, res)
	if reason != "" {
		if err := remember(ctx, tx, trusted); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sync_club SET restore_blocked = ? WHERE id = 1`, reason); err != nil {
			return "", err
		}
		return reason, discardJoinState(ctx, tx)
	}
	// Before apply, which can add what only a club in use has.
	var unconfirmed bool
	if err := tx.QueryRowContext(ctx, creationPending).Scan(&unconfirmed); err != nil {
		return "", err
	}
	if err := apply(ctx, tx, trusted, res); err != nil {
		return "", err
	}
	if unconfirmed {
		if err := keepConfirmed(ctx, tx, prev, res); err != nil {
			return "", err
		}
	}
	if err := discardJoinState(ctx, tx); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sync_club SET restore_blocked = NULL WHERE id = 1`); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_restore_marks`); err != nil {
		return "", err
	}
	return "", nil
}

// keepConfirmed takes the restored club res into use if the backup is from before
// ConfirmCreate and the club was confirmed since: a confirmed club stays in use
// (§17.1). That is known if the replaced database has its storage location, or, if
// only its marks are remembered, once these raised the backup to a state that only
// a club in use has. ConfirmCreate takes the location from the noted folder, so the
// note of the backup names it then.
func keepConfirmed(ctx context.Context, tx *sql.Tx, prev *PreviousSyncState, res *RestoreMarks) error {
	if prev.location != "" && sameDevice(prev.own, res) {
		return takeIntoUse(ctx, tx, prev.location)
	}
	var unconfirmed bool
	if err := tx.QueryRowContext(ctx, creationPending).Scan(&unconfirmed); err != nil || unconfirmed {
		return err
	}
	folder, err := UnfinishedFolder(ctx, tx)
	if err != nil || folder == "" {
		return err
	}
	return takeIntoUse(ctx, tx, FolderLocation(folder))
}

// incompatible returns why the restored marks res cannot be brought up to
// trusted, or "" if they can.
func incompatible(trusted, res *RestoreMarks) string {
	switch {
	case trusted == nil:
		return BlockUnverified
	case trusted.ClubID != res.ClubID || trusted.RootSignPub != res.RootSignPub:
		return BlockOtherClub
	case trusted.DeviceID == "" || trusted.DeviceID != res.DeviceID:
		return BlockOtherDevice
	}
	// A newer chain in the backup must extend the trusted one; an older or
	// equal one is replaced by the trusted chain, and so is one the replaced
	// database had left because the root key selected another branch.
	if res.ACLVersion > trusted.ACLVersion && trusted.ACLVersion > 0 && !hadLeft(trusted, res.ACLHash) {
		ok := false
		for _, a := range res.ACL {
			if a.Version == trusted.ACLVersion {
				ok = a.Hash == trusted.ACLHash
			}
		}
		if !ok {
			return BlockACLMismatch
		}
	}
	resStreams := map[string]markStream{}
	for _, s := range res.Streams {
		resStreams[s.Scope] = s
	}
	for _, t := range trusted.Streams {
		r, ok := resStreams[t.Scope]
		switch {
		case !ok:
		case r.Seq == t.Seq && strOr(r.Hash) != strOr(t.Hash):
			return BlockStreamMismatch
		case r.Seq > t.Seq && t.Seq > 0 && !continuesStream(res, t):
			// The backup is further along than the replaced database: it
			// must continue exactly the trusted position, or the two hold
			// different segments at the same seq.
			return BlockStreamMismatch
		}
	}
	return ""
}

// hadLeft reports whether the replaced database had accepted the ACL version
// with the given hash and left it for a branch the root key selected.
func hadLeft(trusted *RestoreMarks, hash string) bool {
	return slices.ContainsFunc(trusted.Branches, func(b markBranch) bool { return b.LeftAt != nil && b.Hash == hash })
}

// applyBranches keeps every ACL version outside the accepted chain that
// either database knows: those of the replaced one, and those of the backup's
// chain that the replaced database's chain does not hold. They only decide
// which fork is known; Refresh verifies each of them again.
//
// The restored data is not the data the replaced database had checked after
// leaving a branch: it may come from the time on that branch. So every
// version one of the databases had applied data under is due to be checked
// again (recheck; §8.3), which changes nothing when the data is fine.
func applyBranches(ctx context.Context, tx *sql.Tx, trusted, res *RestoreMarks) error {
	all := slices.Clone(trusted.Branches)
	if trusted.ACLVersion >= res.ACLVersion || hadLeft(trusted, res.ACLHash) {
		for _, a := range res.ACL {
			if !slices.ContainsFunc(trusted.ACL, func(t markACL) bool { return t.Hash == a.Hash }) {
				all = append(all, markBranch{markACL: a, Accepted: true})
			}
		}
	}
	for _, b := range all {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_acl_branches (hash, version, body, sig, seen_at, left_at, recheck)
			 VALUES (?, ?, ?, ?, COALESCE(NULLIF(?, ''), strftime('%Y-%m-%dT%H:%M:%fZ', 'now')), ?, CASE WHEN ? THEN 'due' END)
			 ON CONFLICT (hash) DO UPDATE SET left_at = COALESCE(excluded.left_at, left_at), seen_at = MIN(seen_at, excluded.seen_at),
			   recheck = COALESCE(excluded.recheck, recheck)`,
			b.Hash, b.Version, b.Body, b.Sig, b.SeenAt, b.LeftAt, b.Accepted || b.LeftAt != nil); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sync_acl_branches SET recheck = 'due' WHERE recheck = 'done'`); err != nil {
		return err
	}
	// A scope of the backup may have started from a snapshot that lacks changes
	// although the device never followed the lost branch (§8.3, migration 65).
	if _, err := tx.ExecContext(ctx, `UPDATE sync_scopes SET base_due = 1 WHERE EXISTS (SELECT 1 FROM sync_acl_branches)`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE sync_streams SET own_checked = 0 WHERE own_checked = 1`)
	return err
}

// applyVoids keeps the runs of void segments (§13.2) of both databases: they
// say something about files, not about positions. The engine passes over one
// only where it follows the stream's position. Of two runs from the same
// segment on, the longer one stays.
func applyVoids(ctx context.Context, tx *sql.Tx, trusted *RestoreMarks) error {
	for _, v := range trusted.Voids {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_void_runs (device_id, scope, first_seq, last_seq, prev_hash, last_hash, causes, chain_broken) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (device_id, scope, first_seq) DO UPDATE SET last_seq = excluded.last_seq, prev_hash = excluded.prev_hash,
			   last_hash = excluded.last_hash, causes = excluded.causes, chain_broken = excluded.chain_broken, warning = 1
			 WHERE excluded.last_seq >= last_seq`,
			v.DeviceID, v.Scope, v.First, v.Last, v.PrevHash, v.LastHash, v.Causes, v.ChainBroken); err != nil {
			return err
		}
	}
	return nil
}

// applyBaseInvalid keeps the invalid segments found below a base (§15.1) of both
// databases. Each names its base by hash, so it says nothing about another one
// the restored scope may have started from.
func applyBaseInvalid(ctx context.Context, tx *sql.Tx, trusted *RestoreMarks) error {
	for _, b := range trusted.BaseInvalid {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq, acl_head) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			b.Scope, b.BaseHash, b.DeviceID, b.Seq, b.ACLHead); err != nil {
			return err
		}
	}
	return nil
}

// applyVerdicts keeps what either database found out about snapshots (ADR 0015, section
// 1). Each row names its snapshot by hash and the version of the access list it was found
// under, and holds only while that one is accepted. Both should say the same of the same
// snapshot and version. If not, the one that found more stands: lacking before complete,
// and without a gap before one with a gap. Of two with a gap the segments of both count.
func applyVerdicts(ctx context.Context, tx *sql.Tx, trusted *RestoreMarks) error {
	for _, v := range trusted.Verdicts {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_snapshot_verdicts (hash, acl_head, scope, path, verdict, gap, segments) VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (hash, acl_head) DO UPDATE SET verdict = excluded.verdict, gap = excluded.gap,
			   segments = CASE WHEN gap = 1 AND excluded.gap = 1 THEN
			     (SELECT json_group_array(json(value)) FROM (SELECT value FROM json_each(segments) UNION SELECT value FROM json_each(excluded.segments)))
			     ELSE excluded.segments END
			 WHERE excluded.verdict = 'lacking' AND (verdict = 'complete' OR gap = 1)`,
			v.Hash, v.ACLHead, v.Scope, v.Path, v.Verdict, v.Gap, string(v.Segments)); err != nil {
			return err
		}
	}
	return nil
}

// applyScopeMarks carries over what the mark of an unverified state depends on (ADR
// 0014, section 5). The mark itself comes with the restored state. That a scope reached
// all its floors once counts only if both databases say so, like the floors; marks
// remembered by an app version without it say so of none. The type of a pinned snapshot
// is known if either database knows it. It names the file by hash, so both should tell
// the same; if not, the file counts as unverified.
func applyScopeMarks(ctx context.Context, tx *sql.Tx, trusted *RestoreMarks) error {
	reached := make([]any, 0, len(trusted.FloorsReached))
	for _, s := range trusted.FloorsReached {
		reached = append(reached, s)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE sync_scope_marks SET floors_reached = 0 WHERE floors_reached = 1 AND scope NOT IN (SELECT value FROM json_each(?))`,
		jsonList(reached)); err != nil {
		return err
	}
	for _, p := range trusted.PinnedTypes {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_pinned_types (scope, hash, type) VALUES (?, ?, ?)
			 ON CONFLICT (scope, hash) DO UPDATE SET type = excluded.type WHERE excluded.type = 'unverified'`,
			p.Scope, p.Hash, p.Type); err != nil {
			return err
		}
	}
	return nil
}

// applyUndone keeps the final erasures noted as not counting (§8.3) of both
// databases: a deletion to repeat is named until that is done, and an own erasure
// noted in one of them is never sent, also if the backup still holds it. So are the
// changes such an erasure took values from before they were sent: the backup may still
// have these values.
//
// If only one of the two knows whether an erasure was sent, that it was is certain, and
// else it stays open.
//
// An own note that does not tell which erasure it was (migration 60) stands for all of
// the row that wait in the outbox of the backup. These are noted by their clock here,
// so that they can be told from one the person confirms later.
func applyUndone(ctx context.Context, tx *sql.Tx, trusted *RestoreMarks) error {
	for _, u := range trusted.Undone {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_undone_purges (tbl, pk, hlc, scope, own, noted_at, sent) VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (tbl, pk, hlc) DO UPDATE SET own = MAX(own, excluded.own), noted_at = MIN(noted_at, excluded.noted_at),
			   sent = CASE WHEN sent = 1 OR excluded.sent = 1 THEN 1 WHEN sent = 0 AND excluded.sent = 0 THEN 0 END`,
			u.Table, u.PK, u.HLC, u.Scope, u.Own, u.NotedAt, u.Sent); err != nil {
			return err
		}
		for _, change := range u.Changes {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO sync_erased_changes (tbl, pk, purge_hlc, hlc) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				u.Table, u.PK, u.HLC, change); err != nil {
				return err
			}
		}
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO sync_undone_purges (tbl, pk, hlc, scope, own, noted_at)
		 SELECT u.tbl, u.pk, o.hlc, o.scope, 1, u.noted_at FROM sync_undone_purges u JOIN sync_outbox o
		   ON CASE WHEN json_valid(o.op) THEN json_extract(o.op, '$.purge') IS NOT NULL
		     AND json_extract(o.op, '$.t') = u.tbl AND json_extract(o.op, '$.pk') = u.pk END
		 WHERE u.own = 1 AND u.hlc = ''
		 ON CONFLICT (tbl, pk, hlc) DO UPDATE SET own = 1`)
	return err
}

// continuesStream reports whether the own stream in the restored marks res
// provably continues the trusted position t: its segment t.Seq+1 is still
// waiting for upload and chains to t.Hash. Without that file the backup
// cannot be checked and is treated as a fork.
func continuesStream(res *RestoreMarks, t markStream) bool {
	if t.Hash == nil {
		return false
	}
	path := layout.SegmentPath(res.DeviceID, db.Scope(t.Scope), t.Seq+1)
	for _, u := range res.Uploads {
		if u.Path != path {
			continue
		}
		f, err := segment.Parse(u.Data)
		if err != nil {
			return false
		}
		h, err := f.SegmentHeader()
		if err != nil {
			return false
		}
		return h.ClubID == res.ClubID && h.DeviceID == res.DeviceID && string(h.Scope) == t.Scope &&
			h.Seq == t.Seq+1 && h.Prev != nil && *h.Prev == *t.Hash
	}
	return false
}

// applySnapshotFloors keeps the higher snapshot floor of both databases per own
// stream, so that the device's snapshots from before its corrected one do not count
// again. A value that is no HLC is dropped: the device clock could not go on from it.
// If that leaves none, the device owes a snapshot again, since it does not know any
// more which of its own may be incomplete.
func applySnapshotFloors(ctx context.Context, tx *sql.Tx, trusted, res *RestoreMarks) error {
	floors, dropped := map[string]string{}, map[string]bool{}
	for _, s := range slices.Concat(trusted.Streams, res.Streams) {
		if s.SnapshotFloor == "" {
			continue
		}
		if _, err := hlc.Parse(s.SnapshotFloor); err != nil {
			dropped[s.Scope] = true
			continue
		}
		floors[s.Scope] = max(floors[s.Scope], s.SnapshotFloor)
	}
	for _, s := range slices.Concat(trusted.Streams, res.Streams) {
		floor := floors[s.Scope]
		if _, err := tx.ExecContext(ctx, `UPDATE sync_streams SET snapshot_floor = ?1, snapshot_owed = MAX(snapshot_owed, ?2) WHERE device_id = ?3 AND scope = ?4`,
			floor, floor == "" && dropped[s.Scope], trusted.DeviceID, s.Scope); err != nil {
			return err
		}
	}
	return nil
}

// applyStartFloors keeps the higher floor this device named in its approvals (§8.4,
// "Floors of earlier approvals") of both databases, per stream and device that vouched
// for it. The restored data may lack the change, and the floor says so.
func applyStartFloors(ctx context.Context, tx *sql.Tx, trusted *RestoreMarks) error {
	for _, f := range trusted.StartFloors {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_start_floors (scope, device_id, author, seq, hash) VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT (scope, device_id, author) DO UPDATE SET seq = excluded.seq, hash = excluded.hash
			 WHERE excluded.seq >= seq`,
			f.Scope, f.DeviceID, f.Author, f.Seq, f.Hash); err != nil {
			return err
		}
	}
	return nil
}

// apply raises the restored state to trusted. Both belong to the same club
// and device (see incompatible).
func apply(ctx context.Context, tx *sql.Tx, trusted, res *RestoreMarks) error {
	if err := applyBranches(ctx, tx, trusted, res); err != nil {
		return err
	}
	if err := applyVoids(ctx, tx, trusted); err != nil {
		return err
	}
	if err := applyBaseInvalid(ctx, tx, trusted); err != nil {
		return err
	}
	if err := applyVerdicts(ctx, tx, trusted); err != nil {
		return err
	}
	if err := applyScopeMarks(ctx, tx, trusted); err != nil {
		return err
	}
	if err := applyUndone(ctx, tx, trusted); err != nil {
		return err
	}
	if (trusted.ACLVersion >= res.ACLVersion || hadLeft(trusted, res.ACLHash)) && len(trusted.ACL) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_acl`); err != nil {
			return err
		}
		for _, a := range trusted.ACL {
			if _, err := tx.ExecContext(ctx, `INSERT INTO sync_acl (version, hash, body, sig) VALUES (?, ?, ?, ?)`,
				a.Version, a.Hash, a.Body, a.Sig); err != nil {
				return err
			}
		}
		var hash any
		if trusted.ACLHash != "" {
			hash = trusted.ACLHash
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sync_club SET acl_version = ?, acl_hash = ?, status = ? WHERE id = 1`,
			trusted.ACLVersion, hash, trusted.Status); err != nil {
			return err
		}
	}

	// Own streams: the next seq is seq + 1 (§11.3), so the higher position
	// wins and a used seq is never handed out again.
	for _, s := range trusted.Streams {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_streams (device_id, scope, seq, hash, status, failures, detail) VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (device_id, scope) DO UPDATE SET seq = excluded.seq, hash = excluded.hash,
			   status = excluded.status, failures = excluded.failures, detail = excluded.detail
			 WHERE excluded.seq > sync_streams.seq`,
			trusted.DeviceID, s.Scope, s.Seq, s.Hash, s.Status, s.Failures, s.Detail); err != nil {
			return err
		}
		// A snapshot owed in either database stays owed: the one in the folder
		// that lacks changes read back is still there, whatever the backup holds.
		if s.SnapshotOwed {
			if _, err := tx.ExecContext(ctx, `UPDATE sync_streams SET snapshot_owed = 1 WHERE device_id = ? AND scope = ?`,
				trusted.DeviceID, s.Scope); err != nil {
				return err
			}
		}
	}
	if err := applySnapshotFloors(ctx, tx, trusted, res); err != nil {
		return err
	}
	if err := applyStartFloors(ctx, tx, trusted); err != nil {
		return err
	}
	// Files written but not yet uploaded: a segment whose seq is already
	// counted must still be uploaded with exactly these bytes. Own segments
	// the backup still wanted to upload at a seq the replaced database had
	// already used are dropped unless they are the replaced database's own:
	// that seq belongs to the replaced database's segment.
	trustedSeq := map[db.Scope]uint64{}
	for _, s := range trusted.Streams {
		trustedSeq[db.Scope(s.Scope)] = s.Seq
	}
	trustedUpload := map[string]bool{}
	for _, u := range trusted.Uploads {
		trustedUpload[u.Path] = true
	}
	for _, u := range res.Uploads {
		e, ok := layout.Parse(u.Path)
		if !ok || e.Kind != layout.KindSegment || e.DeviceID != trusted.DeviceID ||
			e.Seq > trustedSeq[e.Scope] || trustedUpload[u.Path] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_uploads WHERE path = ?`, u.Path); err != nil {
			return err
		}
	}
	for _, u := range trusted.Uploads {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_uploads (path, data, created_at) VALUES (?, ?, ?)
			 ON CONFLICT (path) DO UPDATE SET data = excluded.data, created_at = excluded.created_at`,
			u.Path, u.Data, u.CreatedAt); err != nil {
			return err
		}
	}

	// Invites: used stays used, and an invite the replaced database no
	// longer had (withdrawn) does not come back as open. Remembered marks
	// carry no secret: they only mark an invite the backup has as used; an
	// open invite the backup lacks cannot be brought back and is dropped.
	for _, i := range trusted.Invites {
		if i.Secret == nil {
			if _, err := tx.ExecContext(ctx,
				`UPDATE sync_invites SET used_at = COALESCE(?, used_at), used_by = COALESCE(?, used_by) WHERE invite_id = ?`,
				i.UsedAt, i.UsedBy, i.InviteID); err != nil {
				return err
			}
			continue
		}
		version := max(i.Version, 1)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_invites (invite_id, secret, role, person, created_at, expires_at, used_at, used_by, version)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (invite_id) DO UPDATE SET secret = excluded.secret, role = excluded.role,
			   person = excluded.person, created_at = excluded.created_at, expires_at = excluded.expires_at,
			   used_at = COALESCE(excluded.used_at, sync_invites.used_at),
			   used_by = COALESCE(excluded.used_by, sync_invites.used_by), version = excluded.version`,
			i.InviteID, i.Secret, i.Role, i.Person, i.CreatedAt, i.ExpiresAt, i.UsedAt, i.UsedBy, version); err != nil {
			return err
		}
	}
	known := make([]any, 0, len(trusted.Invites))
	for _, i := range trusted.Invites {
		known = append(known, i.InviteID)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM sync_invites WHERE used_at IS NULL AND invite_id NOT IN (SELECT value FROM json_each(?))`,
		jsonList(known)); err != nil {
		return err
	}

	// Scope keys and drafts of both databases are kept. Refresh verifies every
	// key against the ACL's key checks. The texts of the backup's key files may
	// belong to another draft; without them the next rotation skips the epoch.
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_key_files`); err != nil {
		return err
	}
	if err := applyKeys(ctx, tx, trusted); err != nil {
		return err
	}
	for _, k := range trusted.KeyRecipients {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_key_recipients (scope, key_check, recipient, found) VALUES (?, ?, ?, ?)
			 ON CONFLICT (scope, key_check, recipient) DO UPDATE SET found = MIN(found, excluded.found)`,
			k.Scope, k.Check, k.Recipient, k.Found); err != nil {
			return err
		}
	}
	for s, e := range trusted.ClockEpochs {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_clock_epochs (scope, clock_epoch) VALUES (?, ?)
			 ON CONFLICT (scope) DO UPDATE SET clock_epoch = MAX(clock_epoch, excluded.clock_epoch)`, s, e); err != nil {
			return err
		}
	}
	// Pending rebuilds (§17.4): only a successful rebuild lifts one, never a
	// restore. The replaced database's state wins for a scope both hold, and
	// the restored database's own pending scopes stay. A scope that one of
	// them holds for a revocation is never pending only for a branch left, and
	// one that is unchecked in either of them stays so.
	for _, p := range trusted.RebuildPending {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, cutoff_seq, cutoff_hash, reason, security_warning, acl_branch, unchecked, since, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (scope) DO UPDATE SET device_id = excluded.device_id, cause_scope = excluded.cause_scope,
			   cutoff_seq = excluded.cutoff_seq, cutoff_hash = excluded.cutoff_hash, reason = excluded.reason,
			   security_warning = excluded.security_warning, acl_branch = MIN(acl_branch, excluded.acl_branch),
			   unchecked = MAX(unchecked, excluded.unchecked),
			   since = MIN(since, excluded.since), updated_at = excluded.updated_at`,
			p.Scope, p.DeviceID, p.CauseScope, p.CutoffSeq, p.CutoffHash, p.Reason, p.SecurityWarning, p.Branch, p.Unchecked || (p.Branch && !p.Checked), p.Since, p.UpdatedAt); err != nil {
			return err
		}
	}
	// Floors of the enrollment checkpoint (ADR 0005, section 8): a floor the
	// replaced database had not reached is not reached after the restore
	// either, also when the backup reached it or predates the join; the
	// restored database's own unreached floors stay. A fork seen at a floor
	// (fork_seen_at) is carried over with it, so that the floor stays
	// unreached and every sync warns again, also when the backup predates
	// the finding and the file is gone from the folder by now. A base fork
	// (base_fork_seq: the segment after the pinned snapshot's frontier forks
	// from its header) is carried over the same way; the restored row's own
	// base fork stays while its seq lies at or below the floor taken over.
	//
	// The floor's seq and hash are taken over too: the replaced database is
	// the newer state, and a fork belongs to the floor it was seen at. If
	// they differ from the restored row's, that row's floor was lowered in
	// between (a revocation's cutoff), and its fork, seen beyond the cutoff,
	// no longer counts; its base_seq describes the restored base and stays.
	// The engine derives every floor from the pinned checkpoint again on the
	// next sync (syncFloors) and checks it anew against the restored state
	// and the folder; a floor that differs from what it derives is reset to
	// unreached, so taking over the replaced database's floor never marks
	// one reached.
	for _, f := range trusted.UnreachedFloors {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, fork_seen_at, base_fork_seq, base_fork_author) VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (scope, device_id) DO UPDATE SET reached_at = NULL, seq = excluded.seq, hash = excluded.hash,
			     fork_seen_at = CASE WHEN excluded.fork_seen_at IS NOT NULL THEN excluded.fork_seen_at
			                         WHEN seq = excluded.seq AND hash = excluded.hash THEN fork_seen_at END,
			     base_fork_author = CASE WHEN excluded.base_fork_seq IS NOT NULL THEN excluded.base_fork_author
			                             WHEN base_fork_seq <= excluded.seq THEN base_fork_author END,
			     base_fork_seq = CASE WHEN excluded.base_fork_seq IS NOT NULL THEN excluded.base_fork_seq
			                          WHEN base_fork_seq <= excluded.seq THEN base_fork_seq END`,
			f.Scope, f.DeviceID, f.Seq, f.Hash, f.ForkSeenAt, f.BaseForkSeq, f.BaseForkAuthor); err != nil {
			return err
		}
	}
	// A quarantine of the backup is checked once more, like after a change of
	// branch. After the floors, whose forks are a reason to keep it.
	if _, err := tx.ExecContext(ctx, releaseQuarantines); err != nil {
		return err
	}
	if err := applyIssued(ctx, tx, trusted, res); err != nil {
		return err
	}
	return applyJoin(ctx, tx, trusted, res)
}

// Stages of the enrollment checkpoint state, in the order a restore keeps
// them (ADR 0005, section 8): a failed join beats a pinned checkpoint, which
// beats an accepted code, which beats a fixed file.
const (
	joinStageNone = iota
	joinStageFixed
	joinStageCodeOK
	joinStagePinned
	joinStageFailed
)

// stage returns the stage of j.
func (j *markJoin) stage() int {
	switch {
	case j.Failed != nil:
		return joinStageFailed
	case j.PinnedAt != nil:
		return joinStagePinned
	case j.CodeOK != nil:
		return joinStageCodeOK
	case j.Path != nil:
		return joinStageFixed
	}
	return joinStageNone
}

// applyJoin carries the enrollment checkpoint state of the replaced
// database over (ADR 0005, section 8), also from marks remembered without
// it (trusted.Join nil). The merge is monotonic: the replaced
// database's duty to pin a checkpoint is never dropped, the code attempts never go down and the
// earlier time the device first saw itself active is kept, so the 14 days
// for a checkpoint file never restart. Of the fixed file, the accepted code,
// the pinned checkpoint and a failed join, the database at the later stage
// wins (of two pinned checkpoints, the one at the higher ACL version; on a
// tie the replaced database), and a value the restored database has is
// never removed by one the replaced database lacks. The completion note's
// bytes, its record and the deletion of the checkpoint file go with the
// pinned checkpoint that wins; for the same checkpoint the set value wins.
func applyJoin(ctx context.Context, tx *sql.Tx, trusted, res *RestoreMarks) error {
	// The duty to pin a checkpoint: the replaced database's duty is never
	// dropped. The backup's duty stays only while the replaced database is
	// itself still a pending join without scope keys and streams (the rule
	// of migration 34). Otherwise the replaced database shows that the
	// device became a member without a checkpoint (it joined before the
	// checkpoint existed), and a backup from while its request was still
	// open (migrated with the duty) must not lock it out: apply took over
	// its status, keys and streams.
	//
	// Migration 34 looks at all rows of sync_streams, the marks hold only
	// this device's own streams. Rows of other devices' streams are
	// positions of pulled segments, and pulling needs a scope key, so a
	// replaced database with such rows also has keys and fails the check
	// on the keys.
	keepBackupDuty := trusted.Status == StatusJoining && len(trusted.Keys) == 0 && len(trusted.Streams) == 0
	j := trusted.Join
	if j == nil {
		// Marks remembered before the join state existed: the replaced
		// database had no duty to carry over (Required false), but the
		// rule above still decides on the backup's duty.
		_, err := tx.ExecContext(ctx, `UPDATE sync_club SET
			  checkpoint_required = CASE WHEN ? THEN checkpoint_required ELSE 0 END
			WHERE id = 1`, keepBackupDuty)
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sync_club SET
		  checkpoint_required = CASE WHEN ? THEN 1 WHEN ? THEN checkpoint_required ELSE 0 END,
		  checkpoint_code_attempts = MAX(checkpoint_code_attempts, ?),
		  join_active_seen_at = CASE WHEN ? IS NOT NULL AND (join_active_seen_at IS NULL OR join_active_seen_at > ?) THEN ? ELSE join_active_seen_at END
		WHERE id = 1`, j.Required, keepBackupDuty, j.Attempts, j.ActiveSeen, j.ActiveSeen, j.ActiveSeen); err != nil {
		return err
	}
	if !j.settled() {
		// The restored database's state stays. If it pinned its checkpoint,
		// its own status does too: apply may have taken over the replaced
		// database's "joining" with its ACL chain.
		if res.Join != nil && res.Join.PinnedAt != nil && res.Status != StatusJoining {
			return setPinnedStatus(ctx, tx, res.Status)
		}
		return nil
	}
	have := &markJoin{}
	var path, codeOK, pinnedAt, failed sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT checkpoint_path, checkpoint_code_ok_at, checkpoint_pinned_at, checkpoint_body, join_failed FROM sync_club WHERE id = 1`).
		Scan(&path, &codeOK, &pinnedAt, &have.Body, &failed); err != nil {
		return err
	}
	have.Path, have.CodeOK, have.PinnedAt, have.Failed = nullPtr(path), nullPtr(codeOK), nullPtr(pinnedAt), nullPtr(failed)
	keep, err := laterJoinStage(have, j)
	if err != nil {
		return err
	}
	if keep {
		// The restored database's later state stays. If it pinned its
		// checkpoint, its own status does too: apply may have taken over
		// the replaced database's "joining" with its ACL chain, but a
		// pinned device never returns to "joining".
		if have.PinnedAt != nil && res.Status != StatusJoining {
			return setPinnedStatus(ctx, tx, res.Status)
		}
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sync_club SET join_request_hash = COALESCE(?, join_request_hash),
		  checkpoint_path = COALESCE(?, checkpoint_path), checkpoint_file_hash = COALESCE(?, checkpoint_file_hash),
		  checkpoint_plaintext = COALESCE(?, checkpoint_plaintext), checkpoint_receipt = COALESCE(?, checkpoint_receipt),
		  checkpoint_fixed_at = COALESCE(?, checkpoint_fixed_at),
		  checkpoint_reread_path = NULL, checkpoint_reread_count = 0, checkpoint_reread_at = NULL,
		  join_failed = COALESCE(?, join_failed), checkpoint_code_ok_at = COALESCE(?, checkpoint_code_ok_at),
		  checkpoint_pinned_at = COALESCE(?, checkpoint_pinned_at), checkpoint_body = COALESCE(?, checkpoint_body),
		  checkpoint_author = COALESCE(?, checkpoint_author),
		  -- The completion note belongs to the pinned checkpoint: the
		  -- replaced database's note state wins, and the restored one's is
		  -- kept only for the same checkpoint body (checkpoint_body is read
		  -- before this statement changes it).
		  checkpoint_done = CASE WHEN ? IS NOT NULL THEN ? WHEN checkpoint_body = ? THEN checkpoint_done END,
		  checkpoint_done_at = CASE WHEN ? IS NOT NULL THEN ? WHEN checkpoint_body = ? THEN checkpoint_done_at END,
		  checkpoint_deleted_at = CASE WHEN ? IS NOT NULL THEN ? WHEN checkpoint_body = ? THEN checkpoint_deleted_at END
		WHERE id = 1`,
		blob(j.RequestHash), j.Path, blob(j.FileHash), blob(j.Plaintext), j.Receipt, j.FixedAt, j.Failed,
		j.CodeOK, j.PinnedAt, blob(j.Body), j.Author,
		blob(j.Done), blob(j.Done), blob(j.Body), j.DoneAt, j.DoneAt, blob(j.Body), j.DeletedAt, j.DeletedAt, blob(j.Body)); err != nil {
		return err
	}
	if j.PinnedAt != nil && trusted.Status != StatusJoining {
		// A pinned device never returns to "joining".
		return setPinnedStatus(ctx, tx, trusted.Status)
	}
	return nil
}

// discardJoinState withdraws, after a restore, everything a backup could
// hold in an older state than the safety code exchange already reached
// (ADR 0006, section 7): every invite still open in the restored database is
// withdrawn (its marker is removed on the next refresh, the admin creates a
// new invitation), the pinned join requests are dropped, and a pending join
// of this device is discarded (its files are removed on the next refresh).
// Otherwise an invite record without the "challenge issued" flag could allow
// a second challenge.
func discardJoinState(ctx context.Context, tx *sql.Tx) error {
	for _, q := range []string{
		`UPDATE sync_invites SET withdrawn = 1 WHERE used_at IS NULL`,
		`DELETE FROM sync_join_pins`,
		`UPDATE sync_club SET join_discarded = 1, join_nonce = NULL, join_challenge = NULL, join_reveal_written = 0
		 WHERE id = 1 AND status = 'joining'`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// setPinnedStatus sets the status of a device with a pinned checkpoint that
// the restore left at "joining".
func setPinnedStatus(ctx context.Context, tx *sql.Tx, status string) error {
	_, err := tx.ExecContext(ctx, `UPDATE sync_club SET status = ? WHERE id = 1 AND status = ?`, status, StatusJoining)
	return err
}

// laterJoinStage reports whether the restored database's checkpoint state
// have is at a later stage than the replaced database's j, so the restore
// keeps it. Of two pinned checkpoints the one at the higher ACL version is
// later (§8.4).
func laterJoinStage(have, j *markJoin) (bool, error) {
	if have.stage() != j.stage() {
		return have.stage() > j.stage(), nil
	}
	if j.stage() != joinStagePinned {
		return false, nil
	}
	mine, _, err := pinnedACL(have.Body)
	if err != nil {
		return false, err
	}
	theirs, _, err := pinnedACL(j.Body)
	if err != nil {
		return false, err
	}
	return mine > theirs, nil
}

// blob is b as a query argument: NULL for a nil slice.
func blob(b []byte) any {
	if b == nil {
		return nil
	}
	return b
}

// raiseClock sets the restored HLC to the replaced one if that is later.
func raiseClock(ctx context.Context, tx *sql.Tx, prevHLC string) error {
	if prevHLC == "" {
		return nil
	}
	p, err := hlc.Parse(prevHLC)
	if err != nil {
		return fmt.Errorf("club: clock of the replaced database: %w", err)
	}
	var stored string
	if err := tx.QueryRowContext(ctx, `SELECT hlc FROM sync_device WHERE id = 1`).Scan(&stored); err != nil {
		return err
	}
	cur, err := hlc.Parse(stored)
	if err != nil {
		return fmt.Errorf("club: clock of the restored database: %w", err)
	}
	if cur.Compare(p) >= 0 {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE sync_device SET hlc = ? WHERE id = 1`, p.String())
	return err
}

// remember sets sync_restore_marks to exactly m, or clears it if m is nil.
func remember(ctx context.Context, tx *sql.Tx, m *RestoreMarks) error {
	if m == nil {
		_, err := tx.ExecContext(ctx, `DELETE FROM sync_restore_marks`)
		return err
	}
	raw, err := json.Marshal(forRemembering(m))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO sync_restore_marks (id, marks) VALUES (1, ?)
		 ON CONFLICT (id) DO UPDATE SET marks = excluded.marks,
		   created_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`, string(raw))
	return err
}

// forgetRestoreMarks deletes the marks remembered from a restore. A device
// that starts, joins or recovers a club, or leaves one, no longer needs the
// marks of the club it had before: a later restore of such a backup is then
// blocked as unverified instead.
func forgetRestoreMarks(ctx context.Context, conn *sql.DB) error {
	_, err := conn.ExecContext(ctx, `DELETE FROM sync_restore_marks`)
	return err
}

// forRemembering returns the part of m that is kept in sync_restore_marks:
// invites only with their id and used state and issued checkpoints without
// their confirmation code, so that no invite secret, code or name stays in
// that table. The ACL chain, wrapped scope keys and pending
// uploads are kept as they are: they are needed to raise a later restore,
// and they are the signed or encrypted files the storage location also sees.
func forRemembering(m *RestoreMarks) *RestoreMarks {
	out := *m
	out.Invites = make([]markInvite, 0, len(m.Invites))
	for _, i := range m.Invites {
		out.Invites = append(out.Invites, markInvite{InviteID: i.InviteID, UsedAt: i.UsedAt, UsedBy: i.UsedBy})
	}
	out.Issued = make([]markIssued, 0, len(m.Issued))
	for _, i := range m.Issued {
		i.Code = nil
		out.Issued = append(out.Issued, i)
	}
	return &out
}

// SyncBlocked returns why sync is blocked after a restore, or "".
func SyncBlocked(ctx context.Context, conn *sql.DB) (string, error) {
	var reason sql.NullString
	err := conn.QueryRowContext(ctx, `SELECT restore_blocked FROM sync_club WHERE id = 1`).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return reason.String, err
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func scanAll(ctx context.Context, q queryer, query string, fn func(scanner) error, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func nullPtr(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	v := s.String
	return &v
}

func strOr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func jsonList(v []any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// blockedTransport stands in for the storage location of a blocked club: the
// device neither reads files that its rolled-back state could misjudge nor
// writes files that could fork its streams or the ACL.
type blockedTransport struct{}

func (blockedTransport) List(context.Context, string) ([]transport.FileInfo, error) {
	return nil, ErrSyncBlocked
}
func (blockedTransport) NonDirs(context.Context, string) ([]string, error) {
	return nil, ErrSyncBlocked
}
func (blockedTransport) Get(context.Context, string) ([]byte, error) { return nil, ErrSyncBlocked }
func (blockedTransport) GetLimited(context.Context, string, int64) ([]byte, error) {
	return nil, ErrSyncBlocked
}
func (blockedTransport) Create(context.Context, string, []byte) error { return ErrSyncBlocked }
func (blockedTransport) Delete(context.Context, string) error         { return ErrSyncBlocked }
