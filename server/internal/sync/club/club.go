// Package club implements the device lifecycle of the sync protocol
// (docs/sync-protocol.md §17) on top of the local SQLite state (§20):
// creating a club, inviting and approving devices, changing roles, revoking
// devices and recovering with the root key. It keeps the accepted ACL chain
// and this device's scope keys up to date (Refresh).
package club

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

var (
	// ErrNoClub is returned by Open when this device has neither created
	// nor joined a club.
	ErrNoClub = errors.New("club: device is not part of a club")
	// ErrAlreadyInClub is returned when creating or joining a second club.
	ErrAlreadyInClub = errors.New("club: device already belongs to a club")
	// ErrNotAdmin is returned for admin actions on a device without rw on
	// admin in the current ACL.
	ErrNotAdmin = errors.New("club: this device is not an admin device")
	// ErrNotMember is returned when the device is not active in the ACL.
	ErrNotMember = errors.New("club: this device is not an active member")
	// ErrMissingKey is returned when a scope key needed for an action is not
	// available on this device.
	ErrMissingKey = errors.New("club: scope key not available")
	// ErrKeyConflict is returned when a key file of a new epoch is not the
	// one this device wrote, or when too many epochs are occupied. No ACL
	// version was published; a retry takes the next free epoch.
	ErrKeyConflict = errors.New("club: a key file in the folder is not the one this device wrote")
)

// Status of this device in its club, as stored in sync_club.
const (
	StatusJoining = "joining"
	StatusMember  = "member"
	StatusRevoked = "revoked"
)

// Club is this device's view of its club.
type Club struct {
	mu      sync.Mutex
	db      *sql.DB
	dev     *identity.Device
	tr      transport.Transport
	genesis *acl.Genesis
	chain   []*acl.Version
	status  string
	// blocked is why sync is blocked after a restore, or "" (see
	// CarryOverSyncState).
	blocked string
	// joinWarning is set by a refresh of a joining device that found a
	// challenge or reveal with other bytes than its fixed ones (ADR 0006).
	joinWarning bool
	// aclSeen maps the SHA-256 of every ACL file the last Refresh found in
	// the storage to its version, so pinning can tell a named file that does
	// not verify from one still syncing.
	aclSeen map[[32]byte]uint64
	// fork is the undecided ACL fork this device knows, or nil (§8.3). While
	// it is set no ACL version is written without the root key and no data is
	// exchanged.
	fork *acl.Fork
	// beside are the known versions outside the accepted chain, and unchecked
	// the scopes for which the last change could not look in the folder who may
	// have the current key (KeyHolders).
	beside    []*acl.Version
	unchecked []db.Scope
	// outvoted collects, for one RevokeWithRoot, the root-signed versions
	// that arrived while a version of this device was written and lost to it.
	outvoted []*acl.Version
	// awaitsCheckpoint is set while this device joined with an invite
	// (sync_club.checkpoint_required) and has not pinned its enrollment
	// checkpoint (ADR 0005, section 5). It does not depend on the status:
	// a revoked or reorged device that never pinned still waits for one.
	awaitsCheckpoint bool
	// Now is the wall clock, replaceable in tests.
	Now func() time.Time
	// CheckpointRereads replaces DefaultCheckpointRereads in tests.
	CheckpointRereads []time.Duration
}

// Genesis returns the pinned club.json.
func (c *Club) Genesis() *acl.Genesis { return c.genesis }

// Head returns the newest accepted ACL version, or nil while joining before
// any version was seen.
func (c *Club) Head() *acl.Version {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.head()
}

func (c *Club) head() *acl.Version {
	if len(c.chain) == 0 {
		return nil
	}
	return c.chain[len(c.chain)-1]
}

// isAdmin reports whether this device may act as an admin device: a member
// (a joining device has not pinned its checkpoint yet, ADR 0005 section 5)
// with rw on admin in head. Callers hold c.mu.
func (c *Club) isAdmin(head *acl.Version) bool {
	return head != nil && c.status == StatusMember && head.IsAdmin(c.dev.ID)
}

// Chain returns the accepted ACL chain, version 1 first.
func (c *Club) Chain() []*acl.Version {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.chain)
}

// Status returns StatusJoining, StatusMember or StatusRevoked.
func (c *Club) Status() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

// AwaitsCheckpoint reports whether this device joined with an invite and has
// not pinned its enrollment checkpoint yet (ADR 0005, section 5). Only such
// a device runs JoinStep; a device that created its club, recovered with the
// root key or joined before the checkpoint never does.
func (c *Club) AwaitsCheckpoint() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.awaitsCheckpoint
}

// Device returns this device.
func (c *Club) Device() *identity.Device { return c.dev }

// SyncBlocked returns why sync is blocked after restoring a backup, or "".
// A blocked club returns ErrSyncBlocked for every action that would read
// from or write to the storage location.
func (c *Club) SyncBlocked() string { return c.blocked }

// Create creates a new club (§17.1): it generates the root key, writes
// club.json, the keys of epoch 1 of every scope for this device and root, and
// ACL version 1 with this device as board. Rows already in the synced
// tables become the club's initial state (field clocks at the creation HLC,
// outbox cleared, §15.4).
//
// The returned kit holds the root private key. It is not stored anywhere; the
// caller shows kit.Text(), lets the user confirm they printed or saved it and
// then calls kit.Wipe().
func Create(ctx context.Context, conn *sql.DB, dev *identity.Device, tr transport.Transport, name, person, deviceName string) (*Club, *identity.RecoveryKit, error) {
	return CreateIn(ctx, conn, dev, tr, "", name, person, deviceName)
}

// CreateIn is Create with the path of the folder tr is. It is only noted, in
// case the creation stops halfway (UnfinishedFolder).
func CreateIn(ctx context.Context, conn *sql.DB, dev *identity.Device, tr transport.Transport, folder, name, person, deviceName string) (*Club, *identity.RecoveryKit, error) {
	if err := RequireNoClub(ctx, conn); err != nil {
		return nil, nil, err
	}
	if err := acl.CheckNames(person, deviceName); err != nil {
		return nil, nil, err
	}
	root, err := identity.Generate()
	if err != nil {
		return nil, nil, err
	}
	kit := &identity.RecoveryKit{Root: root, ClubName: name, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	fail := func(err error) (*Club, *identity.RecoveryKit, error) {
		kit.Wipe()
		return nil, nil, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fail(err)
	}
	kit.ClubID = id.String()

	gRaw, gSig, err := acl.NewGenesis(kit.ClubID, name, kit.CreatedAt, root.Sign, root.AgeRecipient())
	if err != nil {
		return fail(err)
	}
	g, err := acl.ParseGenesis(gRaw, gSig)
	if err != nil {
		return fail(err)
	}
	// Before the first file: from now on the folder may hold a part of the club.
	if err := noteUnfinished(ctx, conn, g.ClubID, folder); err != nil {
		return fail(err)
	}
	if err := tr.Create(ctx, layout.GenesisSig, gSig); err != nil {
		return fail(fmt.Errorf("club: write %s: %w", layout.GenesisSig, err))
	}
	if err := tr.Create(ctx, layout.Genesis, gRaw); err != nil {
		return fail(fmt.Errorf("club: write %s: %w", layout.Genesis, err))
	}

	c := &Club{db: conn, dev: dev, tr: tr, genesis: g, status: StatusJoining, Now: time.Now}
	ts, err := c.tick(ctx)
	if err != nil {
		return fail(err)
	}
	first := &acl.ACL{
		Type:       "ocm.acl",
		ClubID:     g.ClubID,
		Version:    1,
		Author:     acl.AuthorRoot,
		CreatedHLC: ts.String(),
		Roles:      acl.DefaultRoles(),
		Devices: []acl.Device{{
			DeviceID: dev.ID, SignPub: dev.SignPubB64(), AgeRecipient: dev.AgeRecipient(),
			Person: person, DeviceName: deviceName, Role: acl.RoleBoard, Status: acl.StatusActive, AddedIn: 1,
		}},
		Epochs:      map[db.Scope]uint64{},
		ClockEpochs: map[db.Scope]uint64{},
		KeyChecks:   map[db.Scope][]string{},
		MinSchema:   1,
	}
	scopeKeys := map[db.Scope][]byte{}
	defer func() {
		for _, k := range scopeKeys {
			clear(k)
		}
	}()
	for _, s := range db.Scopes {
		k, err := keys.New()
		if err != nil {
			return fail(err)
		}
		scopeKeys[s] = k
		first.Epochs[s] = 1
		first.ClockEpochs[s] = 1
		first.KeyChecks[s] = []string{keys.Check(s, 1, k)}
		for rid, rcpt := range map[string]string{dev.ID: dev.AgeRecipient(), layout.RootRecipient: root.AgeRecipient()} {
			if err := writeKey(ctx, tr, s, 1, rid, rcpt, k); err != nil {
				return fail(err)
			}
		}
	}
	raw, sig, err := acl.Sign(first, root.Sign)
	if err != nil {
		return fail(err)
	}
	v, err := acl.Verify(g, nil, raw, sig)
	if err != nil {
		return fail(fmt.Errorf("club: own ACL version 1 is invalid: %w", err))
	}
	if err := publish(ctx, tr, v); err != nil {
		return fail(err)
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status)
		 VALUES (1, ?, ?, ?, ?, ?, ?, ?)`,
		g.ClubID, g.Name, g.RootSignPub, g.RootAgeRecipient, gRaw, gSig, StatusJoining); err != nil {
		return fail(err)
	}
	// §17.1 / §15.4: existing local data becomes the club's initial state.
	if err := adoptLocalData(ctx, tx, dev.ID, ts); err != nil {
		return fail(err)
	}
	// §15.4 steps 3 and 4: one snapshot per scope with epoch 1 and an empty
	// streams map, and the next seq of every scope is 1.
	if err := initialSnapshots(ctx, tx, g.ClubID, dev, ts, scopeKeys); err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	// A failed upload is retried by the next sync with the identical files.
	if _, err := replica.Upload(ctx, conn, tr); err != nil {
		return fail(fmt.Errorf("club: upload initial snapshots: %w", err))
	}
	if _, err := c.Refresh(ctx); err != nil {
		return fail(err)
	}
	if c.Status() != StatusMember {
		return fail(errors.New("club: creating device is not a member of its own club"))
	}
	return c, kit, nil
}

// RequireNoClub returns ErrAlreadyInClub on a device that belongs to a club or
// joins one, ErrCreationPending if creating it stopped halfway, and
// ErrRecoveryPending while a recovery is interrupted.
func RequireNoClub(ctx context.Context, conn *sql.DB) error {
	if err := RequireNothingPending(ctx, conn); err != nil {
		return err
	}
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_club`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrAlreadyInClub
	}
	return nil
}

// Open loads the club this device created or joined. It uses only local
// state; call Refresh to pick up remote changes.
func Open(ctx context.Context, conn *sql.DB, dev *identity.Device, tr transport.Transport) (*Club, error) {
	var gRaw, gSig []byte
	var status string
	var blocked sql.NullString
	var awaits bool
	err := conn.QueryRowContext(ctx, `SELECT genesis, genesis_sig, status, restore_blocked,
		  checkpoint_required = 1 AND checkpoint_pinned_at IS NULL FROM sync_club WHERE id = 1`).
		Scan(&gRaw, &gSig, &status, &blocked, &awaits)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoClub
	}
	if err != nil {
		return nil, err
	}
	g, err := acl.ParseGenesis(gRaw, gSig)
	if err != nil {
		return nil, err
	}
	c := &Club{db: conn, dev: dev, tr: tr, genesis: g, status: status, awaitsCheckpoint: awaits, Now: time.Now}
	if blocked.String != "" {
		// After a restore that could not be checked (§8.4): no file is
		// read from or written to the storage location.
		c.blocked, c.tr = blocked.String, blockedTransport{}
	}
	cached, err := c.cachedCandidates(ctx, `SELECT version, body, sig FROM sync_acl ORDER BY version`)
	if err != nil {
		return nil, err
	}
	own, err := acl.Resolve(g, cached, nil)
	if err != nil {
		return nil, err
	}
	if len(own.Rejected) > 0 || own.Fork != nil || len(own.Chain) != len(cached) {
		err := acl.ErrBadPrev
		if len(own.Rejected) > 0 {
			err = fmt.Errorf("%s: %w", own.Rejected[0].Path, own.Rejected[0].Err)
		}
		return nil, fmt.Errorf("club: local ACL cache is inconsistent: %w", err)
	}
	c.chain = own.Chain
	if head := c.head(); head != nil {
		// A fork found before stays known without the folder (§8.3). Whatever
		// the remembered versions decide is taken over by the next Refresh.
		branches, err := c.cachedCandidates(ctx, branchCandidates)
		if err != nil {
			return nil, err
		}
		res, err := acl.Resolve(g, append(cached, branches...), &head.Sum)
		if err != nil {
			return nil, err
		}
		c.fork, c.beside = res.Fork, competing(res.Rejected, res.Fork, c.chain)
	}
	return c, nil
}

// publish writes an ACL version: the signature first, so that a reader that
// sees the JSON file usually finds its signature too.
func publish(ctx context.Context, tr transport.Transport, v *acl.Version) error {
	if err := tr.Create(ctx, layout.SigPath(v.Path()), v.Sig); err != nil {
		return fmt.Errorf("club: write ACL signature: %w", err)
	}
	if err := tr.Create(ctx, v.Path(), v.Raw); err != nil {
		return fmt.Errorf("club: write ACL: %w", err)
	}
	return nil
}

// writeKey wraps k for one recipient and writes its key file.
func writeKey(ctx context.Context, tr transport.Transport, s db.Scope, epoch uint64, rid, recipient string, k []byte) error {
	w, err := keys.Wrap(k, recipient)
	if err != nil {
		return err
	}
	return tr.Create(ctx, layout.KeyPath(s, epoch, rid), w)
}

// tick advances the device's persisted HLC (§12) for a local event.
func (c *Club) tick(ctx context.Context) (hlc.Timestamp, error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return hlc.Timestamp{}, err
	}
	defer tx.Rollback()
	var stored string
	if err := tx.QueryRowContext(ctx, `SELECT hlc FROM sync_device WHERE id = 1`).Scan(&stored); err != nil {
		return hlc.Timestamp{}, err
	}
	last, err := hlc.Parse(stored)
	if err != nil {
		return hlc.Timestamp{}, err
	}
	ts := hlc.NewWithSource(last, c.Now, time.Sleep).Now()
	if _, err := tx.ExecContext(ctx, `UPDATE sync_device SET hlc = ? WHERE id = 1`, ts.String()); err != nil {
		return hlc.Timestamp{}, err
	}
	return ts, tx.Commit()
}

// cachedCandidates returns the locally stored ACL versions query selects
// (version, body, sig).
func (c *Club) cachedCandidates(ctx context.Context, query string) ([]acl.Candidate, error) {
	rows, err := c.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []acl.Candidate
	for rows.Next() {
		var version uint64
		var cand acl.Candidate
		if err := rows.Scan(&version, &cand.Raw, &cand.Sig); err != nil {
			return nil, err
		}
		cand.Path = layout.ACLPath(version, sha256.Sum256(cand.Raw))
		out = append(out, cand)
	}
	return out, rows.Err()
}

// RefreshResult reports what Refresh found.
type RefreshResult struct {
	// Head is the newest accepted version (nil if none yet).
	Head *acl.Version
	// Reorged is true when a root-signed version moved this device off
	// versions it had accepted before (§8.3).
	Reorged bool
	// Rejected lists ACL files that are invalid or on a losing branch.
	Rejected []acl.Rejection
	// Fork is the ACL fork the root key has not decided, or nil (§8.3). Until
	// it is decided Head does not advance.
	Fork *acl.Fork
	// LostOwn lists versions authored by this device on a branch the root key
	// decided against; the user must redo those changes (§8.3).
	LostOwn []*acl.Version
	// MissingKeys lists scope keys this device may read but whose key file
	// has not arrived yet. Streams of these epochs wait (§13.2 rule 7).
	MissingKeys []KeyRef
	// BadKeys lists key files that do not decrypt or do not match the key
	// check in the ACL: a security warning.
	BadKeys []KeyRef
	// CopyErr is why this device could not write key copies (§9): for other
	// devices, or of a key it had to make room for, whose epoch is then in
	// BadKeys. It keeps nothing else from working and the next refresh tries
	// again.
	CopyErr error
}

// KeyRef names one scope key.
type KeyRef struct {
	Scope db.Scope
	Epoch uint64
}

// Refresh reads club.json and the ACL files from the transport, resolves the
// chain to follow, stopping at an undecided fork (§8.3), enforces rollback
// protection (§8.4), updates the local state and fetches this device's scope
// keys (§9). A fork is reported in the result and by Fork, not as an error.
func (c *Club) Refresh(ctx context.Context) (*RefreshResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refresh(ctx)
}

func (c *Club) refresh(ctx context.Context) (*RefreshResult, error) {
	return c.refreshOwn(ctx, nil, nil)
}

// resolve reads the ACL files in the folder and resolves them together with
// the versions this device remembers. It changes nothing. own is as in
// refreshOwn.
func (c *Club) resolve(ctx context.Context, own *acl.Version) (*folderState, error) {
	found, err := c.checkRemoteGenesis(ctx)
	if err != nil {
		return nil, err
	}
	local, err := c.cachedCandidates(ctx, `SELECT version, body, sig FROM sync_acl UNION ALL `+branchCandidates)
	if err != nil {
		return nil, err
	}
	var acceptedHash, pinnedAt sql.NullString
	var pinnedBody []byte
	var required bool
	if err := c.db.QueryRowContext(ctx, `SELECT acl_hash, checkpoint_required = 1, checkpoint_pinned_at, checkpoint_body FROM sync_club WHERE id = 1`).
		Scan(&acceptedHash, &required, &pinnedAt, &pinnedBody); err != nil {
		return nil, err
	}
	if own != nil {
		local = append(local, acl.Candidate{Path: own.Path(), Raw: own.Raw, Sig: own.Sig})
	}
	// Rollback protection (§8.4): the accepted version stays in the chain
	// unless the root key decided for another branch.
	var accepted *[32]byte
	if acceptedHash.String != "" {
		sum, err := wire.ParseHash(acceptedHash.String)
		if err != nil {
			return nil, fmt.Errorf("club: accepted ACL version: %w", err)
		}
		if accepted = &sum; own != nil && *own.Prev == acceptedHash.String {
			accepted = &own.Sum
		}
	}
	s, err := c.readACL(ctx, local, accepted)
	if err != nil {
		return nil, err
	}
	pinned := pinnedAt.Valid
	if pinned {
		// After pinning the checkpoint, its ACL version is kept unless the
		// root key selects another branch (§8.4).
		version, sum, err := pinnedACL(pinnedBody)
		if err != nil {
			return nil, err
		}
		if err := checkPinnedChain(c.chain, s.Chain, version, sum); err != nil {
			return nil, err
		}
	}
	s.read, s.required, s.pinned = s.read && found, required, pinned
	return s, nil
}

// refreshOwn is refresh right after this device published own, or with nil.
// If own follows the accepted head, it is accepted first: this device knows
// its own version before it can see a competing one, so a fork found now
// does not take it off its own branch. use may refuse what was read before
// anything is changed (recovery.check).
func (c *Club) refreshOwn(ctx context.Context, own *acl.Version, use *recovery) (*RefreshResult, error) {
	if c.status == "" {
		// This device left the club (cancelled or rejected join).
		return nil, ErrNoClub
	}
	if c.blocked != "" {
		return nil, ErrSyncBlocked
	}
	resolved, err := c.resolve(ctx, own)
	if err != nil {
		return nil, err
	}
	if err := use.check(resolved); err != nil {
		return nil, err
	}
	chain, required, pinned := resolved.Chain, resolved.required, resolved.pinned
	// A device that joined with an invite stays "joining" until it pinned
	// its checkpoint (ADR 0005, section 5), also once an ACL version lists
	// it active. The duty is stored when joining and does not depend on the
	// status, so a device that was revoked before pinning and then sees an
	// ACL version that lists it active again (e.g. after a reorg) still
	// waits: there is no trust-on-first-use fallback (section 9). A device
	// that created the club, recovered with the root key or joined before
	// the checkpoint has no duty.
	awaitsCheckpoint := required && !pinned

	res := &RefreshResult{Rejected: resolved.Rejected, Fork: resolved.Fork}
	var lost []*acl.Version
	for _, r := range resolved.Rejected {
		if r.Lost != nil {
			lost = append(lost, r.Lost)
		}
		if r.Lost != nil && r.Lost.Author == c.dev.ID {
			res.LostOwn = append(res.LostOwn, r.Lost)
		}
	}
	if len(c.chain) > 0 {
		for i, v := range c.chain {
			if i >= len(chain) || chain[i].Sum != v.Sum {
				res.Reorged = true
				break
			}
		}
	}

	status := StatusJoining
	var head *acl.Version
	if len(chain) > 0 {
		head = chain[len(chain)-1]
		if d := head.Device(c.dev.ID); d != nil {
			status = StatusMember
			if !d.Active() {
				status = StatusRevoked
			}
		} else if pinned || !awaitsCheckpoint {
			// A root-signed fork resolution selected a branch that does not
			// admit this device (§8.4), or a device without a checkpoint duty
			// (it created the club, recovered with the root key or joined
			// before the checkpoint; also one an older app already set back
			// to "joining") is missing from a competing ACL version: it is
			// not a member. It never falls back to "joining", which would
			// let a join step remove its local club state and unsent
			// changes. A later version that lists it active makes it a
			// member again.
			status = StatusRevoked
		}
	}
	// The device is in the ACL (or was revoked or left out by a fork
	// resolution): the safety code exchange is over, whether or not the
	// checkpoint is pinned yet (ADR 0006, section 4, new device step 5).
	admitted := status != StatusJoining
	if awaitsCheckpoint && status == StatusMember {
		status = StatusJoining
	}
	res.Head = head
	// A confirmed recovery may still be refused after this refresh, and then
	// it must not have touched the folder. The refresh after the new version
	// is published, or the next sync, does the upkeep left out here.
	upkeep := use == nil || !use.confirmed
	// Only a device with a pending join (the duty, nothing pinned) can have
	// its request rejected; leaving removes its local club state.
	if awaitsCheckpoint && status == StatusJoining && c.status == StatusJoining {
		rejected, err := c.rejected(ctx, head)
		if err != nil {
			return nil, err
		}
		if rejected {
			if err := c.leave(ctx); err != nil {
				return nil, err
			}
			return nil, ErrJoinRejected
		}
		// Challenge and reveal of the safety code (ADR 0006, section 4),
		// until the device is admitted.
		if !admitted && upkeep {
			if err := c.joinProgress(ctx); err != nil {
				return nil, err
			}
		}
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := c.saveBranches(ctx, tx, chain, resolved.Remember); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_acl`); err != nil {
		return nil, err
	}
	for _, v := range chain {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_acl (version, hash, body, sig) VALUES (?, ?, ?, ?)`,
			v.ACL.Version, v.Hash(), v.Raw, v.Sig); err != nil {
			return nil, err
		}
	}
	var headVersion uint64
	var headHash any
	if head != nil {
		headVersion, headHash = head.ACL.Version, head.Hash()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sync_club SET acl_version = ?, acl_hash = ?, status = ? WHERE id = 1`,
		headVersion, headHash, status); err != nil {
		return nil, err
	}
	if err := c.markUnread(ctx, tx, head); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	c.chain, c.status, c.aclSeen, c.awaitsCheckpoint = chain, status, resolved.seen, awaitsCheckpoint
	c.fork, c.beside = resolved.Fork, competing(resolved.Rejected, resolved.Fork, chain)

	if admitted && upkeep {
		// Admitted (and maybe revoked since; the checkpoint may still be
		// pending): remove the reveal and a leftover request (ADR 0006,
		// section 4, new device step 5).
		if err := c.finishHandshake(ctx); err != nil {
			return nil, err
		}
	}
	// No scope key is fetched or unwrapped before the checkpoint is pinned,
	// whatever the status.
	if head != nil && status != StatusJoining && !awaitsCheckpoint {
		if err := c.syncKeys(ctx, head, lost, res); err != nil {
			return nil, err
		}
		if status == StatusMember && upkeep {
			res.CopyErr = errors.Join(res.CopyErr, c.shareKeys(ctx, head, competing(resolved.Rejected, resolved.Fork, chain)))
		}
		if head.IsAdmin(c.dev.ID) && upkeep {
			if err := c.syncInviteMarkers(ctx); err != nil {
				return nil, err
			}
		}
	}
	return res, nil
}

// checkRemoteGenesis refuses a club.json in the sync root that differs from
// the pinned one (§7). A missing file is tolerated: the pinned copy is used,
// and found is false.
func (c *Club) checkRemoteGenesis(ctx context.Context) (found bool, err error) {
	raw, err := ReadGenesisFile(ctx, c.tr, layout.Genesis)
	if errors.Is(err, transport.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, unreadable(err)
	}
	sig, err := ReadGenesisFile(ctx, c.tr, layout.GenesisSig)
	if err != nil && !errors.Is(err, transport.ErrNotExist) {
		return false, unreadable(err)
	}
	g, err := acl.ParseGenesis(raw, sig)
	if err != nil {
		// Unsigned, forged or still being synced: never trusted, and the
		// pinned copy stays in force. Reported so the UI can warn.
		return false, err
	}
	return true, g.Matches(c.genesis.ClubID, c.genesis.RootSignPub)
}

// unpaired are the names of ACL files that cannot be candidates because one
// of the two files is not there: probably it is still being synced.
type unpaired struct {
	unsigned []string // without a signature
	sigOnly  []string // of which there is only the signature
}

// readACL lists acl/, pairs every ACL file with its signature and resolves the files
// together with local. Each file is read when it is checked, and an invalid one is dropped
// at once: anybody who may write to the folder can put any number of them there.
func (c *Club) readACL(ctx context.Context, local []acl.Candidate, accepted *[32]byte) (*folderState, error) {
	files, err := c.tr.List(ctx, layout.ACLDir)
	if err != nil {
		return nil, unreadable(err)
	}
	s := &folderState{seen: map[[32]byte]uint64{}}
	// Unknown names are ignored (§6).
	lists, sigs := map[string]uint64{}, map[string]bool{}
	for _, f := range files {
		if e, ok := layout.Parse(f.Path); ok && e.Kind == layout.KindACL {
			lists[f.Path] = e.Version
		} else if ok && e.Kind == layout.KindACLSig {
			sigs[f.Path] = true
		}
	}
	for p := range sigs {
		if list := strings.TrimSuffix(p, layout.SigSuffix); lists[list] == 0 {
			s.alone.sigOnly = append(s.alone.sigOnly, list)
		}
	}
	var folder acl.Folder
	for p := range lists {
		if sigs[layout.SigPath(p)] {
			folder.Paths = append(folder.Paths, p)
		} else {
			s.alone.unsigned = append(s.alone.unsigned, p)
		}
	}
	folder.Read = func(path string) (*acl.Candidate, error) {
		cand, err := c.readACLFile(ctx, path, &s.alone)
		if cand != nil {
			s.read = true
			if !cand.TooLarge {
				s.seen[sha256.Sum256(cand.Raw)] = lists[path]
			}
		}
		return cand, err
	}
	s.Resolution, err = acl.ResolveFolder(c.genesis, folder, local, accepted)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// readACLFile reads an ACL file with its signature. If one of the two is gone, it returns
// nil and notes the name in alone.
func (c *Club) readACLFile(ctx context.Context, path string, alone *unpaired) (*acl.Candidate, error) {
	raw, err := c.tr.GetLimited(ctx, path, acl.MaxFile)
	switch {
	case errors.Is(err, transport.ErrNotExist):
		alone.sigOnly = append(alone.sigOnly, path)
		return nil, nil
	case errors.Is(err, transport.ErrTooLarge):
		// It must not end the sync.
		return &acl.Candidate{Path: path, TooLarge: true}, nil
	case err != nil:
		return nil, unreadable(err)
	}
	sig, err := c.tr.GetLimited(ctx, layout.SigPath(path), acl.MaxSigFile)
	switch {
	case errors.Is(err, transport.ErrNotExist):
		alone.unsigned = append(alone.unsigned, path)
		return nil, nil
	case errors.Is(err, transport.ErrTooLarge):
		sig = nil // no signature verifies
	case err != nil:
		return nil, unreadable(err)
	}
	return &acl.Candidate{Path: path, Raw: raw, Sig: sig}, nil
}

// syncKeys makes sure this device holds, for every scope it may read, the
// keys of all epochs up to the current one, each verified against the key
// check in the ACL. Keys of scopes it can no longer read are kept: they
// decrypt history the device has already seen. lost are the known versions on
// branches the root key decided against.
func (c *Club) syncKeys(ctx context.Context, head *acl.Version, lost []*acl.Version, res *RefreshResult) error {
	if err := c.settleDrafts(ctx, head, lost); err != nil {
		return err
	}
	if err := c.settleSpares(ctx, head, lost); err != nil {
		return err
	}
	for _, s := range db.Scopes {
		readable := head.Perm(c.dev.ID, s).CanRead()
		for e := uint64(1); e <= head.Epochs[s]; e++ {
			check := head.KeyChecks[s][e-1]
			wrapped, err := c.cachedKey(ctx, s, e)
			if err != nil {
				return err
			}
			if wrapped != nil {
				if c.verifyWrapped(wrapped, s, e, check) == nil {
					continue
				}
				// The cached key is of another branch. It stays until a matching
				// one is here; every use checks it against the ACL.
			}
			if !readable {
				continue
			}
			wrapped, err = c.fetchKey(ctx, s, e, c.dev.ID, check, func(w []byte) error { return c.verifyWrapped(w, s, e, check) })
			switch {
			case errors.Is(err, transport.ErrNotExist):
				if !SkippedEpoch(c.chain, s, e) {
					res.MissingKeys = append(res.MissingKeys, KeyRef{s, e})
				}
				continue
			case errors.Is(err, errWrongKey):
				if !SkippedEpoch(c.chain, s, e) {
					res.BadKeys = append(res.BadKeys, KeyRef{s, e})
				}
				continue
			case err != nil:
				return err
			}
			err = c.storeKey(ctx, s, e, wrapped, false)
			if errors.Is(err, errNotParked) {
				// Only this epoch waits: someone may have taken the name of the
				// copy on purpose, and that must not stop everything else.
				res.CopyErr = errors.Join(res.CopyErr, err)
				if !SkippedEpoch(c.chain, s, e) {
					res.BadKeys = append(res.BadKeys, KeyRef{s, e})
				}
				continue
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Club) cachedKey(ctx context.Context, s db.Scope, e uint64) ([]byte, error) {
	var w []byte
	err := c.db.QueryRowContext(ctx, `SELECT wrapped FROM sync_keys WHERE scope = ? AND epoch = ?`, s, e).Scan(&w)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

func (c *Club) verifyWrapped(wrapped []byte, s db.Scope, e uint64, check string) error {
	k, err := keys.Unwrap(wrapped, c.dev.Age)
	if err != nil {
		return err
	}
	defer clear(k)
	return keys.Verify(s, e, k, check)
}

// ScopeKey returns K(scope, epoch), verified against the accepted ACL.
func (c *Club) ScopeKey(ctx context.Context, s db.Scope, epoch uint64) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.scopeKey(ctx, c.head(), s, epoch, nil)
}

// scopeKey returns K(scope, epoch) of ACL version head from this device's
// keys or, if root is given, from the root's key file.
func (c *Club) scopeKey(ctx context.Context, head *acl.Version, s db.Scope, epoch uint64, root age.Identity) ([]byte, error) {
	if head == nil || epoch < 1 || epoch > head.Epochs[s] {
		return nil, fmt.Errorf("%w: %s epoch %d", ErrMissingKey, s, epoch)
	}
	check := head.KeyChecks[s][epoch-1]
	wrapped, err := c.cachedKey(ctx, s, epoch)
	if err != nil {
		return nil, err
	}
	if wrapped != nil {
		if k, err := keys.Unwrap(wrapped, c.dev.Age); err == nil && keys.Verify(s, epoch, k, check) == nil {
			return k, nil
		}
	}
	if root != nil {
		var k []byte
		_, err := c.fetchKey(ctx, s, epoch, layout.RootRecipient, check, func(w []byte) (err error) {
			if k, err = keys.Unwrap(w, root); err == nil {
				err = keys.Verify(s, epoch, k, check)
			}
			return err
		})
		if err == nil {
			return k, nil
		}
		if !errors.Is(err, transport.ErrNotExist) && !errors.Is(err, errWrongKey) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%w: %s epoch %d", ErrMissingKey, s, epoch)
}
