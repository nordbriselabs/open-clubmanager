package club

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file brings a scope key to its readers when two branches of the access
// list started the same epoch (§9, ADR 0009, section 5). That happens when
// the files of one admin device reach the other late. Both then wrote key
// files with the same names, the folder keeps one of each, and a key file is
// never replaced. Whoever holds the key writes it once more, under a name
// that also holds the key check and so belongs to this key alone.

// copyPath returns the name of the copy of K(s,e) with the given key check
// for recipient.
func copyPath(s db.Scope, e uint64, recipient, check string) (string, error) {
	sum, err := wire.ParseHash(check)
	if err != nil {
		return "", err
	}
	return layout.KeyCopyPath(s, e, recipient, sum), nil
}

// competing returns the known versions beside the chain line: those on
// branches the root key decided against, and the branches of an open fork.
func competing(rejected []acl.Rejection, fork *acl.Fork, line []*acl.Version) []*acl.Version {
	var out []*acl.Version
	for _, r := range rejected {
		if r.Lost != nil {
			out = append(out, r.Lost)
		}
	}
	if fork != nil {
		for _, t := range fork.Tips {
			for _, v := range t.Branch {
				if !slices.ContainsFunc(line, func(l *acl.Version) bool { return l.Sum == v.Sum }) {
					out = append(out, v)
				}
			}
		}
	}
	return out
}

// fetchKey reads recipient's file of K(s,e) from the folder: the key file or,
// if that is missing or fails verify, the copy for this key check. The error
// is transport.ErrNotExist if there is neither, and errWrongKey if none of
// those there passes.
func (c *Club) fetchKey(ctx context.Context, s db.Scope, e uint64, recipient, check string, verify func(wrapped []byte) error) ([]byte, error) {
	second, err := copyPath(s, e, recipient, check)
	if err != nil {
		return nil, err
	}
	var bad error
	for _, p := range []string{layout.KeyPath(s, e, recipient), second} {
		w, err := c.tr.Get(ctx, p)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if verify(w) == nil {
			return w, nil
		}
		bad = errWrongKey
	}
	if bad != nil {
		return nil, bad
	}
	return nil, transport.ErrNotExist
}

// errWrongKey is the error of fetchKey for files with another key.
var errWrongKey = errors.New("club: key file does not hold the key the access list names")

// shareKeys writes copies of the keys that others, competing versions this
// device knows, name differently than head does for the same epoch. They go
// to root and to every device head lets read the scope, which are entitled to
// the keys of all epochs anyway (§9). Every member that holds the key does
// this, since the admin device that created it may be gone; a copy already
// there is left alone.
func (c *Club) shareKeys(ctx context.Context, head *acl.Version, others []*acl.Version) error {
	for _, s := range db.Scopes {
		for e := uint64(1); e <= head.Epochs[s]; e++ {
			check := head.KeyChecks[s][e-1]
			if skippedEpoch(c.chain, s, e) || !slices.ContainsFunc(others, func(v *acl.Version) bool {
				return e <= v.Epochs[s] && v.KeyChecks[s][e-1] != check
			}) {
				continue
			}
			if err := c.shareKey(ctx, head, s, e, check); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Club) shareKey(ctx context.Context, head *acl.Version, s db.Scope, e uint64, check string) error {
	todo := map[string]string{} // path -> age recipient
	add := func(id, recipient string) error {
		p, err := copyPath(s, e, id, check)
		if err == nil && !c.shared[p] {
			todo[p] = recipient
		}
		return err
	}
	if err := add(layout.RootRecipient, c.genesis.RootAgeRecipient); err != nil {
		return err
	}
	for _, id := range head.Readers(s) {
		if err := add(id, head.Device(id).AgeRecipient); err != nil {
			return err
		}
	}
	if len(todo) == 0 {
		return nil
	}
	k, err := c.scopeKey(ctx, head, s, e, nil)
	if errors.Is(err, ErrMissingKey) {
		return nil // another device has it
	}
	if err != nil {
		return err
	}
	defer clear(k)
	files, err := c.epochFiles(ctx, s)
	if err != nil {
		return err
	}
	if c.shared == nil {
		c.shared = map[string]bool{}
	}
	for p, recipient := range todo {
		if !slices.Contains(files[e], p) {
			w, err := keys.Wrap(k, recipient)
			if err != nil {
				return err
			}
			if err := c.tr.Create(ctx, p, w); err != nil && !errors.Is(err, transport.ErrExists) {
				return err
			}
		}
		c.shared[p] = true
	}
	return nil
}

// parkKey keeps a wrapped key of another branch that sync_keys and
// sync_key_drafts have no room for: as this device's copy in the folder,
// where fetchKey finds it if the root key selects that branch again. A key
// this device cannot unwrap is of no use and not kept.
func (c *Club) parkKey(ctx context.Context, s db.Scope, e uint64, wrapped []byte) error {
	k, err := keys.Unwrap(wrapped, c.dev.Age)
	if err != nil {
		return nil
	}
	defer clear(k)
	p, err := copyPath(s, e, c.dev.ID, keys.Check(s, e, k))
	if err != nil {
		return err
	}
	err = c.tr.Create(ctx, p, wrapped)
	if !errors.Is(err, transport.ErrExists) {
		return err
	}
	have, err := c.tr.Get(ctx, p)
	if err != nil {
		return err
	}
	if c.verifyWrapped(have, s, e, keys.Check(s, e, k)) != nil {
		return fmt.Errorf("%w: %s", ErrKeyConflict, p)
	}
	return nil
}
