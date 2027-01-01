package club

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file holds what a device does about a fork of the access list (§8.3):
// it remembers the competing versions, writes nothing without the root key,
// and resolves the fork with the recovery kit.

var (
	// ErrACLFork means competing ACL versions are known and the root key has
	// not decided between them (§8.3). No ACL version is written, no device
	// approved, no checkpoint built (ADR 0005, section 2, "Admin
	// preconditions") and no data exchanged until the recovery kit decides.
	ErrACLFork = errors.New("club: competing versions of the access list; only the recovery kit can decide between them")
	// ErrUnknownBranch is returned when the branch to continue is not, or no
	// longer, the end of a branch of the current fork.
	ErrUnknownBranch = errors.New("club: the chosen version is not the end of a competing branch; check the branches again")
)

// ForkError is ErrACLFork with the fork.
type ForkError struct{ Fork *acl.Fork }

func (e *ForkError) Error() string { return ErrACLFork.Error() }
func (e *ForkError) Unwrap() error { return ErrACLFork }

// OutvotedError reports versions the root key signed on a competing branch
// that arrived while this device wrote its own root-signed version and lost
// to it. Their changes, maybe a revocation, have to be repeated.
type OutvotedError struct{ Versions []*acl.Version }

func (e *OutvotedError) Error() string {
	return fmt.Sprintf("club: %d versions signed with the recovery kit elsewhere lost to this change", len(e.Versions))
}

// Fork returns the undecided ACL fork this device knows, or nil.
func (c *Club) Fork() *acl.Fork {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fork
}

// Accepted returns the accepted chain, the status and the undecided fork as
// they are at one moment: read one by one, a refresh in between could pair a
// chain with the state of another.
func (c *Club) Accepted() (chain []*acl.Version, status string, fork *acl.Fork) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.chain), c.status, c.fork
}

// CheckRecovery checks, without changing anything, what RecoverNew needs
// from the person: a recovery kit of the club in tr and, during an ACL fork,
// the branch to continue. With Confirmed it also checks that the state is
// still the one the person saw.
func CheckRecovery(ctx context.Context, tr transport.Transport, kitText, branch string, opts ...RecoverOption) error {
	c, s, kit, err := openFolder(ctx, tr, kitText)
	if err != nil {
		return err
	}
	defer kit.Wipe()
	return c.checkRecovery(s, kit, branch, opts)
}

// checkRecovery checks what CheckRecovery promises for the state s. It sets
// the chain and the fork of c, which nobody else may use.
func (c *Club) checkRecovery(s *folderState, kit *identity.RecoveryKit, branch string, opts []RecoverOption) error {
	if err := newRecovery(opts).check(s); err != nil {
		return err
	}
	c.chain, c.fork = s.Chain, s.Fork
	head, err := c.baseVersion(kit.Root, branch)
	if err == nil && head == nil {
		err = ErrNotMember
	}
	return err
}

// branchCandidates selects the remembered versions for cachedCandidates.
const branchCandidates = `SELECT version, body, sig FROM sync_acl_branches`

// releaseQuarantines lets the next sync check quarantined streams once more
// (§13.2), except for a fork that the stream's own device proved with its
// signature (ADR 0005, section 7): that does not depend on the ACL, and its
// files may be gone by now.
const releaseQuarantines = `UPDATE sync_streams SET status = 'waiting' WHERE status = 'quarantined'
	AND NOT EXISTS (SELECT 1 FROM sync_checkpoint_floors f WHERE f.device_id = sync_streams.device_id AND f.scope = sync_streams.scope
		AND (f.fork_seen_at IS NOT NULL OR f.base_fork_seq IS NOT NULL))`

// forgetAccepted drops the record of the snapshots this device wrote and how
// it accepted the ones its scopes started from (§15.1): both hold only for
// the branch of the ACL and the database they were made on. That nobody but
// the approving device vouched for a base stays known. A state built on a
// proven or an own snapshot then rests on all that one covers again.
var forgetAccepted = []string{
	`DELETE FROM sync_own_snapshots WHERE 1`,
	`UPDATE sync_scopes SET assumed = CASE WHEN accepted IN ('proven', 'own') THEN NULL ELSE assumed END, accepted = NULL WHERE accepted != 'unproven'`,
}

// saveBranches stores in tx, before sync_acl is replaced by chain, the
// valid versions outside it, of undecided forks and lost ones (remember,
// Resolution.Remember), and the accepted versions that
// are not in chain: this device leaves them for a branch the root key
// selected, and they are kept to check that later (§8.3). The data applied
// under them has to be checked again before anything else is applied; the
// engine does that on its next sync (recheck). Versions seen for the first time
// make the snapshots due that the scopes started from and that may stem from
// their branch (base_due).
func (c *Club) saveBranches(ctx context.Context, tx *sql.Tx, chain, remember []*acl.Version) error {
	hashes := make([]any, 0, len(chain))
	for _, v := range chain {
		hashes = append(hashes, v.Hash())
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_acl_branches (hash, version, body, sig, left_at, recheck)
		 SELECT hash, version, body, sig, ?, 'due' FROM sync_acl WHERE hash NOT IN (SELECT value FROM json_each(?))
		 ON CONFLICT (hash) DO UPDATE SET left_at = excluded.left_at, recheck = excluded.recheck`,
		db.FormatTime(c.Now().UTC()), jsonList(hashes)); err != nil {
		return err
	}
	// Own segments written under them may not count any more either.
	if _, err := tx.ExecContext(ctx,
		`UPDATE sync_streams SET own_checked = 0 WHERE own_checked = 1
		   AND EXISTS (SELECT 1 FROM sync_acl WHERE hash NOT IN (SELECT value FROM json_each(?)))`, jsonList(hashes)); err != nil {
		return err
	}
	// Nor does what was accepted under them vouch for a snapshot (§15.1).
	for _, q := range forgetAccepted {
		if _, err := tx.ExecContext(ctx, q+` AND EXISTS (SELECT 1 FROM sync_acl WHERE hash NOT IN (SELECT value FROM json_each(?)))`, jsonList(hashes)); err != nil {
			return err
		}
	}
	// Neither may what stopped a stream: it is checked once more (§13.2). The
	// failures stay counted, so that what is still invalid stops it at once.
	if _, err := tx.ExecContext(ctx, releaseQuarantines+` AND EXISTS (SELECT 1 FROM sync_acl WHERE hash NOT IN (SELECT value FROM json_each(?)))`, jsonList(hashes)); err != nil {
		return err
	}
	// Nothing was applied here under the others (recheck stays NULL). But a snapshot
	// may stem from their branch, and the engine needs to know which rights each of
	// them gave (mayOmit, mayHoldVoid, mayHoldForged).
	selected := map[string]bool{}
	for _, v := range chain {
		selected[v.Hash()] = true
	}
	forks := map[string]uint64{} // with which version the branch left the chain
	var lowest uint64            // of those of new versions
	for _, v := range remember { // ascending, each with all it follows
		fork := v.ACL.Version
		if v.Prev != nil && !selected[*v.Prev] {
			fork = forks[*v.Prev]
		}
		forks[v.Hash()] = fork
		res, err := tx.ExecContext(ctx,
			`INSERT INTO sync_acl_branches (hash, version, body, sig) VALUES (?, ?, ?, ?) ON CONFLICT (hash) DO NOTHING`,
			v.Hash(), v.ACL.Version, v.Raw, v.Sig)
		if err != nil {
			return err
		}
		if added, err := res.RowsAffected(); err != nil {
			return err
		} else if added > 0 && (lowest == 0 || fork < lowest) {
			lowest = fork
		}
	}
	if lowest == 0 {
		return nil
	}
	// The snapshots the scopes started from were judged without the new ones. A state
	// that rests on one from before the fork does not depend on them: everything since
	// was derived from segments, which the chain alone decides about.
	_, err := tx.ExecContext(ctx, `UPDATE sync_scopes SET base_due = 1 WHERE base_due = 0 AND (rests_acl IS NULL OR rests_acl >= ?)`, lowest)
	return err
}

// BranchLeftAt returns when this device last left accepted ACL versions for
// a branch the root key selected, or nil if it never did.
func BranchLeftAt(ctx context.Context, conn *sql.DB) (*time.Time, error) {
	var at sql.NullString
	if err := conn.QueryRowContext(ctx, `SELECT MAX(left_at) FROM sync_acl_branches`).Scan(&at); err != nil || !at.Valid {
		return nil, err
	}
	t, err := parseTime(at.String)
	return &t, err
}

// mutateRoot is mutate with the root key. During a fork the new version
// continues branch (see baseVersion). If the root key also extended a
// competing branch as far or further, it goes on signing versions without
// changes until the chosen branch has the highest root-signed version: only
// that decides (acl.Resolve). A fork that is still open afterwards, because
// another version arrived meanwhile, is reported by Fork. further runs before
// each version after the first one is written and may refuse it; the first
// one is then returned with its error. With a confirmed state in use it stops
// signing, without an error, as soon as a version is known that was not part
// of it.
func (c *Club) mutateRoot(ctx context.Context, root *identity.KeyPair, branch string, use *recovery, fn, further func(next *acl.ACL) error) (*acl.Version, error) {
	first, err := c.mutate(ctx, root, branch, use, fn)
	if err != nil {
		return nil, err
	}
	if use != nil {
		use.published(first)
	}
	for v := first; c.fork != nil; {
		tip := c.fork.Tip(v.Hash())
		if tip == nil || tip.Rival < v.ACL.Version {
			// Not a matter of height: a new competitor needs its own decision.
			break
		}
		if v, err = c.mutate(ctx, root, v.Hash(), use, further); errors.Is(err, ErrStateChanged) {
			// The new version needs its own decision; the fork stays open.
			break
		} else if err != nil {
			return first, err
		}
		if use != nil {
			use.published(v)
		}
	}
	return first, nil
}

// baseVersion returns the version the next ACL version follows: the head,
// or during a fork, which only the root key may continue, the end of the
// branch with the hash branch. Without a hash it is this device's own head,
// if that is the end of a branch. Otherwise the person has to name one: the
// device follows no branch, or its branch holds later versions it stopped
// before, which nobody has agreed to on this device.
func (c *Club) baseVersion(root *identity.KeyPair, branch string) (*acl.Version, error) {
	if c.fork == nil {
		if head := c.head(); head == nil || branch == "" || branch == head.Hash() {
			return head, nil
		}
		return nil, ErrUnknownBranch
	}
	if root == nil {
		return nil, &ForkError{c.fork}
	}
	if tip := c.fork.Tip(branch); tip != nil && (branch != "" || tip.Sum == c.head().Sum) {
		return tip.Version, nil
	}
	if branch != "" {
		return nil, ErrUnknownBranch
	}
	return nil, &ForkError{c.fork}
}

// republishBranch writes the versions of the branch ending in tip again where
// they are gone from the folder: other devices cannot follow a resolution
// without them.
func (c *Club) republishBranch(ctx context.Context, tip *acl.Version) error {
	if c.fork == nil {
		return nil
	}
	for _, v := range c.fork.Tip(tip.Hash()).Branch {
		for _, f := range []struct {
			path string
			data []byte
		}{{layout.SigPath(v.Path()), v.Sig}, {v.Path(), v.Raw}} {
			if err := c.tr.Create(ctx, f.path, f.data); err != nil && !errors.Is(err, transport.ErrExists) {
				return fmt.Errorf("club: write ACL: %w", err)
			}
		}
	}
	return nil
}
