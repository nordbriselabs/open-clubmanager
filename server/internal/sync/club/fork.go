package club

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

// Fork returns the undecided ACL fork this device knows, or nil.
func (c *Club) Fork() *acl.Fork {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fork
}

// branchCandidates selects the remembered versions for cachedCandidates.
const branchCandidates = `SELECT version, body, sig FROM sync_acl_branches`

// saveBranches stores in tx, before sync_acl is replaced by chain, the
// versions to remember for undecided forks and the accepted versions that
// are not in chain: this device leaves them for a branch the root key
// selected, and they are kept to check that later (§8.3).
func (c *Club) saveBranches(ctx context.Context, tx *sql.Tx, chain, remember []*acl.Version) error {
	hashes := make([]any, 0, len(chain))
	for _, v := range chain {
		hashes = append(hashes, v.Hash())
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_acl_branches (hash, version, body, sig, left_at)
		 SELECT hash, version, body, sig, ? FROM sync_acl WHERE hash NOT IN (SELECT value FROM json_each(?))
		 ON CONFLICT (hash) DO UPDATE SET left_at = excluded.left_at`,
		db.FormatTime(c.Now().UTC()), jsonList(hashes)); err != nil {
		return err
	}
	for _, v := range remember {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_acl_branches (hash, version, body, sig) VALUES (?, ?, ?, ?) ON CONFLICT (hash) DO NOTHING`,
			v.Hash(), v.ACL.Version, v.Raw, v.Sig); err != nil {
			return err
		}
	}
	return nil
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
// another version arrived meanwhile, is reported by Fork.
func (c *Club) mutateRoot(ctx context.Context, root *identity.KeyPair, branch string, fn func(next *acl.ACL) error) (*acl.Version, error) {
	first, err := c.mutate(ctx, root, branch, fn)
	if err != nil {
		return nil, err
	}
	for v := first; c.fork != nil; {
		tip := c.fork.Tip(v.Hash())
		if tip == nil || tip.Rival < v.ACL.Version {
			// Not a matter of height: a new competitor needs its own decision.
			break
		}
		if v, err = c.mutate(ctx, root, v.Hash(), func(*acl.ACL) error { return nil }); err != nil {
			return first, err
		}
	}
	return first, nil
}

// baseVersion returns the version the next ACL version follows: the head,
// or during a fork, which only the root key may continue, the end of the
// branch with the hash branch. Without a hash it is the branch this device
// already follows; a device that follows none, or whose branch forked again,
// has to name one.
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
	if tip := c.fork.Tip(branch); tip != nil {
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
