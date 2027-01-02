package club

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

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
// never replaced. Whoever holds the key writes it once more for the readers
// the root key vouches for, under a name that also holds the key check and so
// belongs to this key alone.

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
		w, err := c.tr.GetLimited(ctx, p, keys.MaxFile)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if errors.Is(err, transport.ErrTooLarge) {
			bad = errWrongKey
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

// ErrKeyUnreadable is returned by LostKey when a key file of the folder cannot be read now.
var ErrKeyUnreadable = errors.New("club: key file cannot be read now")

// errNotParked means a key was not stored because parkKey failed.
var errNotParked = errors.New("club: no room for another key of the epoch, and the one to give up cannot be kept in the folder")

// shareKeys writes copies of the keys that others, competing versions this
// device knows, name differently than head does for the same epoch. Every
// member that holds the key does this, since the admin device that created it
// may be gone; a copy already there is left alone. A failure keeps no other
// copy from being written.
//
// The root key may always have a copy. A device gets one only if the root key
// vouches for it: a root-signed version of the chain has the epoch and lets
// the device read, and so does head. A version signed by an admin device is
// not enough. Its author need not have the key (key_checks is public) and can
// set off copies with a competing version of its own, so a revoked admin
// could make this device believe in readers nobody gave the key to.
func (c *Club) shareKeys(ctx context.Context, head *acl.Version, others []*acl.Version) error {
	// The newest root-signed version is the one to ask: epochs only grow.
	var root *acl.Version
	for _, v := range c.chain {
		if v.Author == acl.AuthorRoot {
			root = v
		}
	}
	var errs []error
	for _, s := range db.Scopes {
		// Listed once per scope, and only if there is a copy to check.
		list := sync.OnceValues(func() (map[uint64][]string, error) { return c.epochFiles(ctx, s) })
		for e := uint64(1); e <= head.Epochs[s]; e++ {
			check := head.KeyChecks[s][e-1]
			if SkippedEpoch(c.chain, s, e) || !slices.ContainsFunc(others, func(v *acl.Version) bool {
				return e <= v.Epochs[s] && v.KeyChecks[s][e-1] != check
			}) {
				continue
			}
			recipients := map[string]string{layout.RootRecipient: c.genesis.RootAgeRecipient}
			if root != nil && e <= root.Epochs[s] {
				for _, id := range head.Readers(s) {
					if root.Perm(id, s).CanRead() {
						recipients[id] = head.Device(id).AgeRecipient
					}
				}
			}
			errs = append(errs, c.shareKey(ctx, head, s, e, recipients, list))
		}
	}
	return errors.Join(errs...)
}

// shareKey writes the missing copies of K(s,e) of head for recipients (age
// recipients by id), if this device has the key. list returns the files of s
// by epoch.
func (c *Club) shareKey(ctx context.Context, head *acl.Version, s db.Scope, e uint64, recipients map[string]string, list func() (map[uint64][]string, error)) error {
	k, err := c.scopeKey(ctx, head, s, e, nil)
	if errors.Is(err, ErrMissingKey) {
		return nil // another device has it
	}
	if err != nil {
		return err
	}
	defer clear(k)
	files, err := list()
	if err != nil {
		return err
	}
	var errs []error
	for id, recipient := range recipients {
		p, err := copyPath(s, e, id, head.KeyChecks[s][e-1])
		if err != nil {
			return err
		}
		if slices.Contains(files[e], p) {
			continue
		}
		w, err := keys.Wrap(k, recipient)
		if err == nil {
			err = c.tr.Create(ctx, p, w)
		}
		if errors.Is(err, transport.ErrExists) {
			// Written by another device just now, or no file at all, e.g. a
			// directory with that name.
			_, err = c.tr.GetLimited(ctx, p, keys.MaxFile)
			if errors.Is(err, transport.ErrTooLarge) {
				err = nil // there, like any other file without the key
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("club: key copy %s: %w", p, err))
		}
	}
	return errors.Join(errs...)
}

// LostKey returns the key of epoch e of scope s that check commits to, from
// this device's keys and drafts or its own files in the folder, or
// ErrMissingKey. check is an entry of key_checks on a branch of the access list
// the root key decided against. The key is only for reading this device's own
// segments from there (ADR 0010, section 2), never for those of others and never
// for writing: a device that was revoked since may have it.
//
// ErrKeyUnreadable means that the key may be in the folder but cannot be read now.
// Any other error, such as one of the database, says nothing about the key. It
// needs no lock: what it uses never changes after Open.
func (c *Club) LostKey(ctx context.Context, s db.Scope, e uint64, check string) ([]byte, error) {
	var have [][]byte
	if err := scanAll(ctx, c.db, `SELECT wrapped FROM sync_keys WHERE scope = ?1 AND epoch = ?2
		UNION ALL SELECT wrapped FROM sync_key_drafts WHERE scope = ?1 AND epoch = ?2
		UNION ALL SELECT wrapped FROM sync_spare_keys WHERE scope = ?1 AND epoch = ?2`, func(r scanner) error {
		var w []byte
		if err := r.Scan(&w); err != nil {
			return err
		}
		have = append(have, w)
		return nil
	}, s, e); err != nil {
		return nil, err
	}
	for _, w := range have {
		if c.verifyWrapped(w, s, e, check) == nil {
			return keys.Unwrap(w, c.dev.Age)
		}
	}
	w, err := c.fetchKey(ctx, s, e, c.dev.ID, check, func(w []byte) error { return c.verifyWrapped(w, s, e, check) })
	if errors.Is(err, transport.ErrNotExist) || errors.Is(err, errWrongKey) {
		return nil, fmt.Errorf("%w: %s epoch %d of another branch", ErrMissingKey, s, e)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrKeyUnreadable, err)
	}
	return keys.Unwrap(w, c.dev.Age)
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
	if len(wrapped) > keys.MaxFile {
		// An earlier app version read it from the folder without the limit.
		// fetchKey would not read a copy of it.
		if wrapped, err = keys.Wrap(k, c.dev.AgeRecipient()); err != nil {
			return err
		}
	}
	p, err := copyPath(s, e, c.dev.ID, keys.Check(s, e, k))
	if err != nil {
		return err
	}
	err = c.tr.Create(ctx, p, wrapped)
	if !errors.Is(err, transport.ErrExists) {
		return err
	}
	have, err := c.tr.GetLimited(ctx, p, keys.MaxFile)
	if err != nil && !errors.Is(err, transport.ErrTooLarge) {
		return err
	}
	if c.verifyWrapped(have, s, e, keys.Check(s, e, k)) != nil {
		return fmt.Errorf("%w: %s", ErrKeyConflict, p)
	}
	return nil
}
