package club

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file starts a new epoch of a scope (§9, ADR 0009). key_checks commits
// to a key for good, so a version must never commit to a current key whose
// files are not exactly the ones this device wrote: the key would be lost to
// everybody else, and nobody could admit a reader any more.
//
// Nor may it make a key the current one that is older than the write rights of
// a device (ADR 0011): what the device prepared with it before would count.

// maxSkippedEpochs bounds how many occupied epochs one rotation skips. More
// files than that do not come from lost branches; the rotation then fails.
const maxSkippedEpochs = 64

// gainsRights reports whether a device that is active in head gains rights on
// scope s in next: rw on s, or rw on admin while it has rw on s, which purges
// and snapshots of s need as well. Then s gets a new epoch, so that nothing the
// device prepared before counts (§9, ADR 0011 section 1). It compares rights,
// not roles. A new device is left out: its first segments may arrive before the
// version that admits it (ADR 0010 section 1).
func gainsRights(head *acl.Version, next *acl.ACL, s db.Scope) bool {
	return slices.ContainsFunc(head.Devices, func(d acl.Device) bool {
		id := d.DeviceID
		return d.Active() && next.Perm(id, s).CanWrite() &&
			(!head.Perm(id, s).CanWrite() || next.IsAdmin(id) && !head.IsAdmin(id))
	})
}

// rotate gives scope s of next, which follows head, a new current epoch with
// a key only readers get: the first epoch after head's without any file in
// the folder. Files under an earlier one belong to a branch the root key
// decided against, to an aborted attempt or to somebody else; they stay as
// they are, and key_checks gets an entry for each such epoch, which no ACL
// version ever has as its current one. The only occupied epoch used again is
// one holding nothing but this device's own files of an aborted attempt for
// readers that all remain. Nobody can tell who knows its key by now, so it is
// not used if a device gains rights on s in next (gained, see gainsRights), nor
// if one may have since: only while the epoch the attempt was made under, its
// base, is the current one of head (ADR 0011 section 2).
//
// lost are the known versions outside the chain. The keys and the exact
// texts of the current epoch's files are stored before rotate returns the
// files to write.
func (c *Club) rotate(ctx context.Context, head *acl.Version, next *acl.ACL, s db.Scope, readers []string, gained bool, lost []*acl.Version) (jobs []keyJob, err error) {
	defer func() {
		if err != nil {
			wipeJobs(jobs)
			jobs = nil
		}
	}()
	occupied, err := c.epochFiles(ctx, s)
	if err != nil {
		return nil, err
	}
	recipients := map[string]string{layout.RootRecipient: c.genesis.RootAgeRecipient}
	for _, id := range readers {
		recipients[id] = next.Device(id).AgeRecipient
	}
	ids := append(slices.Clone(readers), layout.RootRecipient)
	checks := slices.Clone(head.KeyChecks[s])
	base := checks[head.Epochs[s]-1]

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	readable := head.Perm(c.dev.ID, s).CanRead()
	e, own := head.Epochs[s]+1, false
	for ; ; e++ {
		local, err := localKeys(ctx, tx, s, e)
		if err != nil {
			return jobs, err
		}
		texts, madeUnder, err := keyFiles(ctx, tx, s, e)
		if err != nil {
			return jobs, err
		}
		// A draft without texts is of an attempt checkKeys stopped, of a lost
		// branch or from before a restore: the epoch is used even if the
		// folder lists no file, since a directory in the place of a key file
		// is not listed.
		if len(occupied[e]) == 0 && (local.draft == nil || len(texts) > 0) {
			break
		}
		if !gained && madeUnder != "" && madeUnder == base {
			if own, err = c.ownAttempt(ctx, s, e, occupied[e], recipients, local.draft, texts, lost); err != nil {
				return jobs, err
			}
			if own {
				break
			}
		}
		if e-head.Epochs[s] > maxSkippedEpochs {
			return jobs, fmt.Errorf("%w: more than %d epochs of %s are occupied", ErrKeyConflict, maxSkippedEpochs, s)
		}
		k, err := c.skippedKey(ctx, tx, s, e, local, lost, readable)
		if err != nil {
			return jobs, err
		}
		checks = append(checks, keys.Check(s, e, k))
		for _, id := range ids {
			jobs = append(jobs, keyJob{scope: s, epoch: e, recipient: id, ageRcpt: recipients[id], key: slices.Clone(k)})
		}
		clear(k)
	}

	var k []byte
	if own {
		k, err = unwrapDraft(ctx, tx, c, s, e)
	} else {
		k, err = c.newDraft(ctx, tx, s, e, readable)
	}
	if err != nil {
		return jobs, err
	}
	defer clear(k)
	texts, _, err := keyFiles(ctx, tx, s, e)
	if err != nil {
		return jobs, err
	}
	for _, id := range ids {
		if texts[id] == nil {
			if texts[id], err = keys.Wrap(k, recipients[id]); err != nil {
				return jobs, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO sync_key_files (scope, epoch, recipient, wrapped, base) VALUES (?, ?, ?, ?, ?)`,
				s, e, id, texts[id], base); err != nil {
				return jobs, err
			}
		}
		jobs = append(jobs, keyJob{scope: s, epoch: e, recipient: id, wrapped: texts[id]})
	}
	if err := tx.Commit(); err != nil {
		return jobs, err
	}
	next.Epochs[s], next.KeyChecks[s] = e, append(checks, keys.Check(s, e, k))
	return jobs, nil
}

func wipeJobs(jobs []keyJob) {
	for _, j := range jobs {
		clear(j.key)
	}
}

// epochFiles lists the files under keys/<s>/ by epoch, whatever their names:
// also a conflict copy shows that somebody used the epoch.
func (c *Club) epochFiles(ctx context.Context, s db.Scope) (map[uint64][]string, error) {
	prefix := "keys/" + string(s) + "/"
	files, err := c.tr.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	out := map[uint64][]string{}
	for _, f := range files {
		dir, _, _ := strings.Cut(strings.TrimPrefix(f.Path, prefix), "/")
		if e, err := strconv.ParseUint(dir, 10, 64); err == nil {
			out[e] = append(out[e], f.Path)
		}
	}
	return out, nil
}

// localKey holds this device's copies of one scope key, unwrapped.
type localKey struct{ draft, cached []byte }

// localKeys reads the wrapped copies of K(s,e) this device holds.
func localKeys(ctx context.Context, tx *sql.Tx, s db.Scope, e uint64) (localKey, error) {
	var l localKey
	for q, dst := range map[string]*[]byte{
		`SELECT wrapped FROM sync_key_drafts WHERE scope = ? AND epoch = ?`: &l.draft,
		`SELECT wrapped FROM sync_keys WHERE scope = ? AND epoch = ?`:       &l.cached,
	} {
		if err := tx.QueryRowContext(ctx, q, s, e).Scan(dst); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return l, err
		}
	}
	return l, nil
}

// committed reports whether one of versions commits to key as K(s,e).
func committed(versions []*acl.Version, s db.Scope, e uint64, key []byte) bool {
	return slices.ContainsFunc(versions, func(v *acl.Version) bool {
		return e <= v.Epochs[s] && keys.Verify(s, e, key, v.KeyChecks[s][e-1]) == nil
	})
}

// ownAttempt reports whether the files of epoch e are nothing but this
// device's own of an attempt that never became an ACL version, for
// recipients that all still get the key. texts are the stored ones.
func (c *Club) ownAttempt(ctx context.Context, s db.Scope, e uint64, files []string, recipients map[string]string, draft []byte, texts map[string][]byte, lost []*acl.Version) (bool, error) {
	if draft == nil || len(texts) == 0 {
		return false, nil
	}
	k, err := keys.Unwrap(draft, c.dev.Age)
	if err != nil {
		return false, nil
	}
	defer clear(k)
	if committed(lost, s, e, k) {
		return false, nil
	}
	want := map[string][]byte{}
	for id, w := range texts {
		if recipients[id] == "" {
			return false, nil
		}
		want[layout.KeyPath(s, e, id)] = w
	}
	for _, p := range files {
		if want[p] == nil {
			return false, nil
		}
		same, err := c.sameFile(ctx, p, want[p])
		if err != nil || !same {
			return false, err
		}
	}
	return true, nil
}

// sameFile reports whether the file at path holds exactly data.
func (c *Club) sameFile(ctx context.Context, path string, data []byte) (bool, error) {
	have, err := c.tr.GetLimited(ctx, path, int64(len(data)))
	if errors.Is(err, transport.ErrNotExist) || errors.Is(err, transport.ErrTooLarge) {
		return false, nil
	}
	return err == nil && bytes.Equal(have, data), err
}

// skippedKey returns the key that key_checks names for the skipped epoch e:
// the one a lost branch commits to, if this device has it, so that the files
// already there keep matching; else the one of an own aborted attempt; else
// a new one, stored as a draft. Nothing is ever encrypted with it.
func (c *Club) skippedKey(ctx context.Context, tx *sql.Tx, s db.Scope, e uint64, local localKey, lost []*acl.Version, readable bool) ([]byte, error) {
	var other []byte
	for _, w := range [][]byte{local.draft, local.cached} {
		if w == nil {
			continue
		}
		k, err := keys.Unwrap(w, c.dev.Age)
		switch {
		case err != nil:
		case committed(lost, s, e, k):
			clear(other)
			return k, nil
		case other == nil:
			other = k
		default:
			clear(k)
		}
	}
	if other != nil {
		return other, nil
	}
	return c.newDraft(ctx, tx, s, e, readable)
}

// newDraft stores a new key for epoch e as a draft. A key that was there is
// moved to sync_keys unless that holds one too; every use of sync_keys
// checks the key against the ACL. A device that may not read s (readable
// false) keeps no such key: it was either never committed to, or its readers
// and root got it (checkKeys).
func (c *Club) newDraft(ctx context.Context, tx *sql.Tx, s db.Scope, e uint64, readable bool) ([]byte, error) {
	k, err := keys.New()
	if err != nil {
		return nil, err
	}
	w, err := keys.Wrap(k, c.dev.AgeRecipient())
	if err != nil {
		return nil, err
	}
	if readable {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_keys (scope, epoch, wrapped) SELECT scope, epoch, wrapped FROM sync_key_drafts WHERE scope = ? AND epoch = ? ON CONFLICT DO NOTHING`, s, e); err != nil {
			return nil, err
		}
	}
	for _, q := range []string{
		`DELETE FROM sync_key_drafts WHERE scope = ? AND epoch = ?`,
		`DELETE FROM sync_key_files WHERE scope = ? AND epoch = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, s, e); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sync_key_drafts (scope, epoch, wrapped) VALUES (?, ?, ?)`, s, e, w); err != nil {
		return nil, err
	}
	return k, nil
}

func unwrapDraft(ctx context.Context, tx *sql.Tx, c *Club, s db.Scope, e uint64) ([]byte, error) {
	l, err := localKeys(ctx, tx, s, e)
	if err != nil {
		return nil, err
	}
	return keys.Unwrap(l.draft, c.dev.Age)
}

// keyFiles returns the stored texts of the key files of epoch e by recipient,
// and their base: the key_checks entry of the epoch that was the current one
// when the attempt was made. The base is "" unless every text has the same one;
// texts from before migration 49 have none.
func keyFiles(ctx context.Context, q queryer, s db.Scope, e uint64) (texts map[string][]byte, base string, err error) {
	texts = map[string][]byte{}
	bases := map[string]bool{}
	err = scanAll(ctx, q, `SELECT recipient, wrapped, COALESCE(base, '') FROM sync_key_files WHERE scope = ? AND epoch = ?`, func(r scanner) error {
		var id string
		var w []byte
		if err := r.Scan(&id, &w, &base); err != nil {
			return err
		}
		texts[id], bases[base] = w, true
		return nil
	}, s, e)
	if len(bases) != 1 {
		base = ""
	}
	return texts, base, err
}

// writeKeys writes the key files of jobs. A file of a new current epoch must
// hold exactly the stored text (checkKeys); any other file already there was
// written by an earlier attempt, belongs to a device that had the key
// before, or lies under a skipped epoch, and is left alone. Its reader
// checks it against key_checks.
func (c *Club) writeKeys(ctx context.Context, jobs []keyJob) error {
	for _, j := range jobs {
		var err error
		if j.wrapped != nil {
			err = c.tr.Create(ctx, layout.KeyPath(j.scope, j.epoch, j.recipient), j.wrapped)
		} else {
			err = writeKey(ctx, c.tr, j.scope, j.epoch, j.recipient, j.ageRcpt, j.key)
		}
		if err != nil && !errors.Is(err, transport.ErrExists) {
			return err
		}
	}
	return nil
}

// checkKeys reads the files of the new current epochs back and fails with
// ErrKeyConflict unless each is byte for byte the one this device wrote. It
// runs directly before the ACL version that commits to their keys is
// published. The stored texts of an epoch that fails are forgotten, so the
// next attempt skips it (rotate).
func (c *Club) checkKeys(ctx context.Context, jobs []keyJob) error {
	for _, j := range jobs {
		if j.wrapped == nil {
			continue
		}
		path := layout.KeyPath(j.scope, j.epoch, j.recipient)
		same, err := c.sameFile(ctx, path, j.wrapped)
		if err != nil {
			return err
		}
		if !same {
			_, err := c.db.ExecContext(ctx, `DELETE FROM sync_key_files WHERE scope = ? AND epoch = ?`, j.scope, j.epoch)
			return errors.Join(fmt.Errorf("%w: %s", ErrKeyConflict, path), err)
		}
	}
	return nil
}

// SkippedEpoch reports whether no version of the chain line has e as the
// current epoch of s: nothing is encrypted with its key, and a device can do
// without it. line is a whole accepted chain; another branch may use the
// epoch, so the answer holds only for that chain and must not be stored.
func SkippedEpoch(line []*acl.Version, s db.Scope, e uint64) bool {
	return !slices.ContainsFunc(line, func(v *acl.Version) bool { return v.Epochs[s] == e })
}

// storeKey puts the wrapped key of an accepted epoch into sync_keys and
// removes it from the drafts. A different key that was in sync_keys, of
// another branch, becomes the draft. If there is one already, it is a third
// key of the epoch and goes to the folder first (parkKey). If that fails,
// nothing changes and the error is errNotParked.
func (c *Club) storeKey(ctx context.Context, s db.Scope, e uint64, wrapped []byte, wasDraft bool) error {
	if !wasDraft {
		var old []byte
		err := c.db.QueryRowContext(ctx,
			`SELECT k.wrapped FROM sync_keys k JOIN sync_key_drafts d USING (scope, epoch) WHERE k.scope = ? AND k.epoch = ? AND k.wrapped != d.wrapped`,
			s, e).Scan(&old)
		if err == nil {
			if err := c.parkKey(ctx, s, e, old); err != nil {
				return fmt.Errorf("%w (%s epoch %d): %w", errNotParked, s, e, err)
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if wasDraft {
		for _, q := range []string{`DELETE FROM sync_key_drafts WHERE scope = ? AND epoch = ?`, `DELETE FROM sync_key_files WHERE scope = ? AND epoch = ?`} {
			if _, err := tx.ExecContext(ctx, q, s, e); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_key_drafts (scope, epoch, wrapped) SELECT scope, epoch, wrapped FROM sync_keys WHERE scope = ? AND epoch = ? ON CONFLICT DO NOTHING`, s, e); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_keys (scope, epoch, wrapped) VALUES (?, ?, ?) ON CONFLICT (scope, epoch) DO UPDATE SET wrapped = excluded.wrapped`, s, e, wrapped); err != nil {
		return err
	}
	return tx.Commit()
}

// settleDrafts moves the drafted keys that head, an accepted version, commits
// to into sync_keys, or deletes them if head does not let this device read
// the scope: a device keeps only the keys its role allows. The readers and
// root have such a key, since the version was published only after their
// files were read back (checkKeys); the key of a skipped epoch is needed by
// nobody. The same holds if one of lost, the versions the root key decided
// against, commits to the key and gave this device no right to read either.
// Any other draft stays: it may be the only copy of a key, and the root key
// may still select the branch it belongs to.
func (c *Club) settleDrafts(ctx context.Context, head *acl.Version, lost []*acl.Version) error {
	type draft struct {
		s db.Scope
		e uint64
		w []byte
	}
	var all []draft
	if err := scanAll(ctx, c.db, `SELECT scope, epoch, wrapped FROM sync_key_drafts ORDER BY scope, epoch`, func(r scanner) error {
		var d draft
		err := r.Scan(&d.s, &d.e, &d.w)
		all = append(all, d)
		return err
	}); err != nil {
		return err
	}
	for _, d := range all {
		if d.e > head.Epochs[d.s] || c.verifyWrapped(d.w, d.s, d.e, head.KeyChecks[d.s][d.e-1]) != nil {
			if c.notForUs(d.s, d.e, d.w, head, lost) {
				if err := c.dropDraft(ctx, d.s, d.e); err != nil {
					return err
				}
			}
			continue
		}
		cached, err := c.cachedKey(ctx, d.s, d.e)
		if err != nil {
			return err
		}
		if !head.Perm(c.dev.ID, d.s).CanRead() || cached != nil && c.verifyWrapped(cached, d.s, d.e, head.KeyChecks[d.s][d.e-1]) == nil {
			// Not for this device, or the same key is in sync_keys already.
			if err := c.dropDraft(ctx, d.s, d.e); err != nil {
				return err
			}
			continue
		}
		if err := c.storeKey(ctx, d.s, d.e, d.w, true); err != nil {
			return err
		}
	}
	return nil
}

// notForUs reports whether the drafted key of epoch e belongs to a version of
// lost, while neither head nor any version of lost that commits to it lets
// this device read s.
func (c *Club) notForUs(s db.Scope, e uint64, wrapped []byte, head *acl.Version, lost []*acl.Version) bool {
	if head.Perm(c.dev.ID, s).CanRead() {
		return false
	}
	k, err := keys.Unwrap(wrapped, c.dev.Age)
	if err != nil {
		return false
	}
	defer clear(k)
	named := false
	for _, v := range lost {
		if committed([]*acl.Version{v}, s, e, k) {
			if v.Perm(c.dev.ID, s).CanRead() {
				return false
			}
			named = true
		}
	}
	return named
}

// dropDraft deletes the drafted key of epoch e and the texts of its files.
func (c *Club) dropDraft(ctx context.Context, s db.Scope, e uint64) error {
	for _, q := range []string{`DELETE FROM sync_key_drafts WHERE scope = ? AND epoch = ?`, `DELETE FROM sync_key_files WHERE scope = ? AND epoch = ?`} {
		if _, err := c.db.ExecContext(ctx, q, s, e); err != nil {
			return err
		}
	}
	return nil
}
