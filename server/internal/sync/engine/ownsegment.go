package engine

import (
	"context"
	"errors"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This device's own segments may be encrypted with a key only a branch of the
// ACL has that the root key decided against. This file reads them, also with
// such a key (ADR 0010, section 2 "Reading"). Nothing else uses these keys: they
// are not in Engine.keys, from which segments of others are opened and new ones
// written, and what counts is still decided without them (verify).

// ownContent is what an own segment holds, as far as it can be read now.
type ownContent struct {
	// ops are in the form of this app's schema, or nil if opened is false.
	ops    []op.Op
	opened bool
	// final: no key will ever open it, so there is no use in waiting.
	final bool
	// noKey: what is missing is only the key of epoch. keyUnread: a file with a key
	// of a lost branch for it is there but cannot be read now.
	noKey, keyUnread bool
	// segmentNames are set also if opened is false.
	segmentNames
	// clockEpoch is the one the ops were written with (lostClockEpoch).
	clockEpoch uint64
}

// segmentNames are the version of the ACL and the epoch the header of a segment names.
type segmentNames struct{ aclVersion, epoch uint64 }

// openOwn reads the own segment raw of scope s: with the key of the selected
// chain, or else with one a lost branch commits to. It is not final while this
// device lacks the key of an epoch the chain uses, or cannot read a key file. A
// key of a lost branch that is just not there is not waited for: it may never
// have been in the folder. Should it come back, the segment is readable again.
func (e *Engine) openOwn(ctx context.Context, chain []*acl.Version, s db.Scope, raw []byte) (ownContent, error) {
	var out ownContent
	f, err := segment.Parse(raw)
	if err != nil {
		return out, nil
	}
	h, err := f.SegmentHeader()
	if err != nil {
		return out, nil
	}
	out.segmentNames = segmentNames{h.ACLVersion, h.Epoch}
	if h.Schema > segment.SchemaVersion {
		return out, nil
	}
	key, err := e.key(ctx, s, h.Epoch)
	if err != nil {
		return out, err
	}
	var plain []byte
	if key != nil {
		plain, err = f.Open(key, h.Nonce)
		if err != nil && !errors.Is(err, segment.ErrDecrypt) {
			return out, nil
		}
	}
	lost, err := e.lostACLs(ctx, chain)
	if err != nil {
		return out, err
	}
	unread := false
	if plain == nil {
		var others [][]byte
		if others, unread, err = e.lostKeys(ctx, lost, s, h.Epoch); err != nil {
			return out, err
		}
		for _, k := range others {
			if plain, err = f.Open(k, h.Nonce); err == nil {
				key = k
				break
			}
			plain = nil
			if !errors.Is(err, segment.ErrDecrypt) {
				return out, nil
			}
		}
	}
	if plain == nil {
		out.noKey, out.keyUnread = !unread, unread
		out.final = !unread && (key != nil || club.SkippedEpoch(chain, s, h.Epoch))
		return out, nil
	}
	ops, err := segment.DecodeOps(plain)
	if err != nil {
		return out, nil
	}
	if ops, err = upcastOps(h.Schema, ops); err != nil {
		return out, nil
	}
	fallback := uint64(1)
	if v := versionAt(chain, h.ACLVersion); v != nil {
		fallback = v.ClockEpochs[s]
	}
	out.ops, out.opened, out.final = ops, true, true
	out.clockEpoch = lostClockEpoch(lost, e.self(), s, h.ACLVersion, h.Epoch, key, fallback)
	return out, nil
}

// lostClockEpoch returns the clock epoch with which self wrote a segment of
// scope s that names the version named and epoch, and that key opens: that of the
// version of a lost branch with this number, in which self has rw and which
// commits to the key. Of several the lowest is taken, so that an old change beats
// no newer one just because of that. Without any it is fallback, the clock epoch
// of the selected version with this number.
func lostClockEpoch(lost []*acl.ACL, self string, s db.Scope, named, epoch uint64, key []byte, fallback uint64) uint64 {
	out := uint64(0)
	for _, a := range lost {
		if a.Version != named || a.Epochs[s] != epoch || !a.Perm(self, s).CanWrite() ||
			keys.Verify(s, epoch, key, keyCheck(a, s, epoch)) != nil {
			continue
		}
		if c := a.ClockEpochs[s]; out == 0 || c < out {
			out = c
		}
	}
	if out == 0 {
		return fallback
	}
	return out
}

// keyCheck returns what a commits to as the key of the epoch, or "".
func keyCheck(a *acl.ACL, s db.Scope, epoch uint64) string {
	if k := a.KeyChecks[s]; epoch >= 1 && epoch <= uint64(len(k)) {
		return k[epoch-1]
	}
	return ""
}

// lostACLs returns the versions of the ACL known outside chain. They were valid
// when they were stored; one that cannot be read is left out.
func (e *Engine) lostACLs(ctx context.Context, chain []*acl.Version) ([]*acl.ACL, error) {
	versions, err := e.lostVersions(ctx, chain)
	var out []*acl.ACL
	for _, v := range versions {
		out = append(out, v.ACL)
	}
	return out, err
}

// lostVersion is a version of lostACLs with the hash the next one names as prev.
type lostVersion struct {
	*acl.ACL
	hash string
}

// lostVersions returns what lostACLs does, with the hashes, by ascending number.
func (e *Engine) lostVersions(ctx context.Context, chain []*acl.Version) ([]lostVersion, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT hash, body FROM sync_acl_branches ORDER BY version, hash`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []lostVersion
	for rows.Next() {
		var hash string
		var body []byte
		if err := rows.Scan(&hash, &body); err != nil {
			return nil, err
		}
		var a acl.ACL
		if !slices.ContainsFunc(chain, func(v *acl.Version) bool { return v.Hash() == hash }) && wire.DecodeStrict(body, &a) == nil {
			out = append(out, lostVersion{&a, hash})
		}
	}
	return out, rows.Err()
}

// lostKeyRef names a key of another branch by what that commits to.
type lostKeyRef struct {
	keyRef
	check string
}

// lostKeys returns the keys of the epoch that versions of lost commit to and this
// device has. unread tells that one may be in the folder but cannot be read now. An error
// of the database is returned.
func (e *Engine) lostKeys(ctx context.Context, lost []*acl.ACL, s db.Scope, epoch uint64) (out [][]byte, unread bool, err error) {
	var checks []string
	for _, a := range lost {
		if c := keyCheck(a, s, epoch); c != "" && !slices.Contains(checks, c) {
			checks = append(checks, c)
		}
	}
	for _, c := range checks {
		ref := lostKeyRef{keyRef{s, epoch}, c}
		k, ok := e.lost[ref]
		if !ok {
			k, err = e.Club.LostKey(ctx, s, epoch, c)
			switch {
			case ctx.Err() != nil:
				return nil, false, ctx.Err()
			case errors.Is(err, club.ErrKeyUnreadable):
				unread = true
				continue
			case err != nil && !errors.Is(err, club.ErrMissingKey):
				return nil, false, err // of the database
			}
			if e.lost != nil {
				e.lost[ref] = k
			}
		}
		if k != nil {
			out = append(out, k)
		}
	}
	return out, unread, nil
}
