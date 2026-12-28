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
// the folder, or anything else in place of its directory. What lies under an
// earlier one belongs to a branch the root key decided against, to an aborted
// attempt or to somebody else; it stays as it is, and key_checks gets an entry
// for each such epoch, which no version of this chain ever has as its current
// one. An epoch also counts as occupied without any file if a lost version
// commits to the key this device drafted for it (lostDraft). If a lost version
// commits to the key of a skipped epoch, only root and devices that could read
// s there get it (mayHaveSkipped). If no known version does, but this device had
// the key before, only root and those it wrote it for already do (givenKey),
// and without a record of them only root and this device.
//
// The only occupied epoch used again is one holding nothing but this device's
// own files of an aborted attempt for readers that all remain. Nobody can tell
// who knows its key by now, so it is not used if a device gains rights on s in
// next (gained, see gainsRights), nor if one may have since: only while the
// epoch the attempt was made under, its base, is the current one of head (ADR
// 0011 section 2). Nor is it used if the attempt may have kept the key from a
// device on purpose (keptBack).
//
// versions are the known versions, lost those of them outside the chain. The
// keys and the exact texts of the current epoch's files are stored before
// rotate returns the files to write.
func (c *Club) rotate(ctx context.Context, head *acl.Version, next *acl.ACL, s db.Scope, readers []string, gained bool, versions, lost []*acl.Version) (jobs []keyJob, err error) {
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
	base := attemptBase{check: checks[head.Epochs[s]-1], version: head.ACL.Version, hash: head.Hash()}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	readable := head.Perm(c.dev.ID, s).CanRead()
	e, own := head.Epochs[s]+1, false
	var free removable // entries whose removal can free an epoch
	for ; ; e++ {
		local, err := localKeys(ctx, tx, s, e)
		if err != nil {
			return jobs, err
		}
		texts, madeOn, err := keyFiles(ctx, tx, s, e)
		if err != nil {
			return jobs, err
		}
		// A draft without texts is of an attempt checkKeys stopped, of a lost
		// branch or from before a restore: the epoch is used even if the
		// folder lists no file, since a directory in the place of a key file
		// is not listed. So it is if a lost version commits to the draft, also
		// after its files were deleted: newDraft may have no room for that key.
		// The same goes for a key a restore kept as a spare one.
		spareLost := slices.ContainsFunc(local.spares, func(w []byte) bool { return c.lostDraft(lost, s, e, w) })
		if len(occupied[e]) == 0 && !spareLost && (local.draft == nil || len(texts) > 0 && !c.lostDraft(lost, s, e, local.draft)) {
			break
		}
		if !gained && madeOn.check == base.check && !keptBack(versions, madeOn, head, s, texts, recipients) {
			if own, err = c.ownAttempt(ctx, s, e, occupied[e], recipients, local.draft, texts, lost); err != nil {
				return jobs, err
			}
			if own {
				break
			}
		}
		if local.draft == nil || len(texts) > 0 {
			free.add(lost, s, occupied[e])
		}
		if e-head.Epochs[s] > maxSkippedEpochs {
			return jobs, inFolder(free.tooManyEpochs(s))
		}
		k, unknown, err := c.skippedKey(ctx, tx, s, e, local, lost, readable)
		if err != nil {
			return jobs, err
		}
		check := keys.Check(s, e, k)
		checks = append(checks, check)
		var given []string
		if unknown {
			if given, err = givenKey(ctx, tx, s, check); err != nil {
				clear(k)
				return jobs, err
			}
			// Without a record that this device has the key, e.g. of an attempt
			// by an older app version, nothing would tell later that it kept the
			// key back here (withheld). recordRecipients stores it with the job.
			if !slices.Contains(given, c.dev.ID) {
				given = append(given, c.dev.ID)
				if !slices.Contains(ids, c.dev.ID) {
					jobs = append(jobs, keyJob{scope: s, epoch: e, recipient: c.dev.ID, skipped: true, noFile: true})
				}
			}
		}
		for _, id := range ids {
			if id != layout.RootRecipient && (!mayHaveSkipped(lost, s, e, check, id) || unknown && !slices.Contains(given, id)) {
				continue
			}
			jobs = append(jobs, keyJob{scope: s, epoch: e, recipient: id, ageRcpt: recipients[id], key: slices.Clone(k), skipped: true})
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
	// Files used again are now of an attempt that follows head, also if none
	// is added. Whom the first attempt left out, head lets read (keptBack).
	if _, err := tx.ExecContext(ctx, `UPDATE sync_key_files SET base_acl_version = ?, base_acl_hash = ? WHERE scope = ? AND epoch = ?`,
		base.version, base.hash, s, e); err != nil {
		return jobs, err
	}
	for _, id := range ids {
		if texts[id] == nil {
			if texts[id], err = keys.Wrap(k, recipients[id]); err != nil {
				return jobs, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO sync_key_files (scope, epoch, recipient, wrapped, base, base_acl_version, base_acl_hash) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				s, e, id, texts[id], base.check, base.version, base.hash); err != nil {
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
// also a conflict copy shows that somebody used the epoch. An epoch whose own
// name is taken by something other than a directory (blockedEpochs) has that
// name in its list, which is never the path of a key file.
func (c *Club) epochFiles(ctx context.Context, s db.Scope) (map[uint64][]string, error) {
	blocked, err := c.blockedEpochs(ctx, s)
	if err != nil {
		return nil, err
	}
	prefix := scopeDir(s) + "/"
	files, err := c.tr.List(ctx, prefix)
	if err != nil {
		return nil, inFolder(err)
	}
	out := map[uint64][]string{}
	for e, name := range blocked {
		out[e] = append(out[e], prefix+name)
	}
	for _, f := range files {
		dir, _, _ := strings.Cut(strings.TrimPrefix(f.Path, prefix), "/")
		if e, err := strconv.ParseUint(dir, 10, 64); err == nil {
			out[e] = append(out[e], f.Path)
		}
	}
	return out, nil
}

func scopeDir(s db.Scope) string { return strings.TrimSuffix(layout.KeysDir, "/") + "/" + string(s) }

// blockedEpochs returns the epochs of s for which no key file can be written
// or relied on, because the folder has something other than a directory, e.g. a
// file or a link, in place of keys/<s>/<epoch>, with the name of that entry.
func (c *Club) blockedEpochs(ctx context.Context, s db.Scope) (map[uint64]string, error) {
	names, err := c.tr.NonDirs(ctx, scopeDir(s))
	if err != nil {
		return nil, inFolder(err)
	}
	out := map[uint64]string{}
	for _, name := range names {
		if e, err := strconv.ParseUint(name, 10, 64); err == nil {
			out[e] = name
		}
	}
	return out, nil
}

// blockedError is the error for a new current epoch that something got in the
// way of after it was chosen. The next attempt finds it occupied.
func blockedError(s db.Scope, name string) error {
	return inFolder(fmt.Errorf("%w: %w", ErrKeyConflict, &transport.EntryError{Kind: transport.ErrBlocked, Path: scopeDir(s) + "/" + name}))
}

// localKey holds the keys of one epoch this device has, wrapped.
type localKey struct {
	draft, cached []byte
	spares        [][]byte
}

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
	err := scanAll(ctx, tx, `SELECT wrapped FROM sync_spare_keys WHERE scope = ? AND epoch = ? ORDER BY wrapped`, func(r scanner) error {
		var w []byte
		err := r.Scan(&w)
		l.spares = append(l.spares, w)
		return err
	}, s, e)
	return l, err
}

// committed reports whether one of versions commits to key as K(s,e).
func committed(versions []*acl.Version, s db.Scope, e uint64, key []byte) bool {
	return slices.ContainsFunc(versions, func(v *acl.Version) bool {
		return e <= v.Epochs[s] && keys.Verify(s, e, key, v.KeyChecks[s][e-1]) == nil
	})
}

// lostDraft reports whether one of lost commits to the wrapped draft as K(s,e).
// The root key may still select its branch, and others may have used the key.
func (c *Club) lostDraft(lost []*acl.Version, s db.Scope, e uint64, draft []byte) bool {
	k, err := keys.Unwrap(draft, c.dev.Age)
	if err != nil {
		return false
	}
	defer clear(k)
	return committed(lost, s, e, k)
}

// ownAttempt reports whether the files of epoch e are nothing but this
// device's own of an attempt of which it knows no ACL version, for recipients
// that all still get the key. texts are the stored ones. That version may have
// been published right before a crash and be gone from the folder, so rotate
// also checks whom the attempt left out (keptBack).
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
	return err == nil && bytes.Equal(have, data), inFolder(err)
}

// skippedKey returns the key that key_checks names for the skipped epoch e:
// the one a lost branch commits to, if this device has it, so that the files
// already there keep matching; else the one of an own aborted attempt; else
// a new one, stored as a draft. Nothing that counts on this chain is ever
// encrypted with it, but others may have written on the lost branch with the
// key of that branch (mayHaveSkipped).
//
// unknown is set if this device had the key before and no known version commits
// to it. The attempt it seems to be of may have been published right before a
// crash, and its version be gone from the folder: then others wrote with it too.
func (c *Club) skippedKey(ctx context.Context, tx *sql.Tx, s db.Scope, e uint64, local localKey, lost []*acl.Version, readable bool) (key []byte, unknown bool, err error) {
	var other []byte
	for _, w := range append([][]byte{local.draft, local.cached}, local.spares...) {
		if w == nil {
			continue
		}
		k, err := keys.Unwrap(w, c.dev.Age)
		switch {
		case err != nil:
		case committed(lost, s, e, k):
			clear(other)
			return k, false, nil
		case other == nil:
			other = k
		default:
			clear(k)
		}
	}
	if other != nil {
		return other, true, nil
	}
	key, err = c.newDraft(ctx, tx, s, e, readable)
	return key, false, err
}

// mayHaveSkipped reports whether device id may be given the key with the given
// check, which key_checks names for the skipped epoch e of s. Nobody needs that
// key on this chain. If versions of lost commit to it, it opens what was written
// on their branch, e.g. after they removed the device. So each of them has to
// let the device read s: one alone may be signed by the very admin another one
// removed, as key_checks is public (ADR 0009, section 5).
func mayHaveSkipped(lost []*acl.Version, s db.Scope, e uint64, check, id string) bool {
	return !slices.ContainsFunc(lost, func(v *acl.Version) bool {
		return e <= v.Epochs[s] && v.KeyChecks[s][e-1] == check && !v.Perm(id, s).CanRead()
	})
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
// and what the attempt was made on. The latter is empty unless every text has
// the same.
func keyFiles(ctx context.Context, q queryer, s db.Scope, e uint64) (texts map[string][]byte, on attemptBase, err error) {
	texts = map[string][]byte{}
	bases := map[attemptBase]bool{}
	err = scanAll(ctx, q, `SELECT recipient, wrapped, COALESCE(base, ''), COALESCE(base_acl_version, 0), COALESCE(base_acl_hash, '')
		FROM sync_key_files WHERE scope = ? AND epoch = ?`, func(r scanner) error {
		var id string
		var w []byte
		if err := r.Scan(&id, &w, &on.check, &on.version, &on.hash); err != nil {
			return err
		}
		texts[id], bases[on] = w, true
		return nil
	}, s, e)
	if len(bases) != 1 {
		on = attemptBase{}
	}
	return texts, on, err
}

// attemptBase is what an attempt to start an epoch of a scope was made on.
type attemptBase struct {
	// check is the key_checks entry of the epoch that was the current one;
	// texts from before migration 49 have none.
	check string
	// version and hash are those of the ACL version the attempt followed last;
	// texts from before migration 59 have none.
	version uint64
	hash    string
}

// keptBack reports whether the attempt with the stored texts, made on the
// version on of versions, may have kept its key from a device on purpose: its
// ACL version, unknown here, may have removed the device (ADR 0009, section 5).
// That holds for a device without a text that could read s in that version, if
// it gets the key now. If it is no reader in head either, the key is refused as
// well: head takes the place of that version (rotate), and nothing would tell
// later that the device was left out. Without a known version nobody can tell.
func keptBack(versions []*acl.Version, on attemptBase, head *acl.Version, s db.Scope, texts map[string][]byte, recipients map[string]string) bool {
	i := slices.IndexFunc(versions, func(v *acl.Version) bool { return v.ACL.Version == on.version && v.Hash() == on.hash })
	return i < 0 || slices.ContainsFunc(versions[i].Readers(s), func(id string) bool {
		return texts[id] == nil && (recipients[id] != "" || !head.Perm(id, s).CanRead())
	})
}

// writeKeys writes the key files of jobs. A file of a new current epoch must
// hold exactly the stored text (checkKeys); any other file already there was
// written by an earlier attempt, belongs to a device that had the key
// before, or lies under a skipped epoch, and is left alone. Its reader
// checks it against key_checks.
//
// Nobody needs the key of a skipped epoch on this chain, so its files are left
// out if they cannot be written, whatever the reason: nothing in the folder may
// stop a change there. Every other file has to be written.
func (c *Club) writeKeys(ctx context.Context, jobs []keyJob) error {
	blocked := map[db.Scope]map[uint64]string{}
	for _, j := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if j.noFile {
			continue
		}
		if j.wrapped == nil && !j.skipped {
			if err := writeKey(ctx, c.tr, j.scope, j.epoch, j.recipient, j.ageRcpt, j.key); err != nil && !errors.Is(err, transport.ErrExists) {
				return err
			}
			continue
		}
		// Create would follow a link to another directory of the folder.
		if blocked[j.scope] == nil {
			var err error
			if blocked[j.scope], err = c.blockedEpochs(ctx, j.scope); err != nil {
				if j.skipped {
					continue
				}
				return err
			}
		}
		name, isBlocked := blocked[j.scope][j.epoch]
		if j.skipped {
			if !isBlocked {
				_ = writeKey(ctx, c.tr, j.scope, j.epoch, j.recipient, j.ageRcpt, j.key)
			}
			continue
		}
		if isBlocked {
			return blockedError(j.scope, name)
		}
		err := c.tr.Create(ctx, layout.KeyPath(j.scope, j.epoch, j.recipient), j.wrapped)
		if errors.Is(err, transport.ErrBlocked) {
			return inFolder(fmt.Errorf("%w: %w", ErrKeyConflict, err))
		}
		if err != nil && !errors.Is(err, transport.ErrExists) {
			return inFolder(err)
		}
	}
	return nil
}

// checkKeys reads the files of the new current epochs back and fails with
// ErrKeyConflict unless each is byte for byte the one this device wrote. It
// runs directly before the ACL version that commits to their keys is
// published. The stored texts of an epoch that fails are forgotten, so the
// next attempt skips it (rotate). An epoch whose directory was replaced by a
// link fails as well, even if the files can be read through it: whoever placed
// it can lead it elsewhere at any time.
func (c *Club) checkKeys(ctx context.Context, jobs []keyJob) error {
	checked := map[db.Scope]bool{}
	for _, j := range jobs {
		if j.wrapped == nil {
			continue
		}
		if !checked[j.scope] {
			blocked, err := c.blockedEpochs(ctx, j.scope)
			if err != nil {
				return err
			}
			if name, ok := blocked[j.epoch]; ok {
				return blockedError(j.scope, name)
			}
			checked[j.scope] = true
		}
		path := layout.KeyPath(j.scope, j.epoch, j.recipient)
		same, err := c.sameFile(ctx, path, j.wrapped)
		if err != nil {
			return err
		}
		if !same {
			conflict := fmt.Errorf("%w: %s", ErrKeyConflict, path)
			if _, err := c.db.ExecContext(ctx, `DELETE FROM sync_key_files WHERE scope = ? AND epoch = ?`, j.scope, j.epoch); err != nil {
				return errors.Join(conflict, err)
			}
			return inFolder(conflict)
		}
	}
	return nil
}

// SkippedEpoch reports whether no version of the chain line has e as the
// current epoch of s: nothing that counts there is encrypted with its key, and
// a device can do without it. line is a whole accepted chain; another branch may
// use the epoch, so the answer holds only for that chain and must not be stored.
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
// files were read back (checkKeys). The same holds if one of lost, the versions
// the root key decided against, commits to the key and gave this device no right
// to read either. Any other draft stays: it may be the only copy of a key, and
// the root key may still select the branch it belongs to. So does the key of an
// epoch the chain only skips if a version of lost commits to it and let this
// device read: its own changes there may need it (LostKey, ADR 0010).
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
		if c.mustDrop(d.s, d.e, d.w, head, lost) {
			if err := c.dropDraft(ctx, d.s, d.e); err != nil {
				return err
			}
			continue
		}
		if !c.accepted(d.s, d.e, d.w, head) {
			continue
		}
		cached, err := c.cachedKey(ctx, d.s, d.e)
		if err != nil {
			return err
		}
		switch {
		case cached != nil && c.accepted(d.s, d.e, cached, head):
			// The same key is in sync_keys already.
			err = c.dropDraft(ctx, d.s, d.e)
		case head.Perm(c.dev.ID, d.s).CanRead():
			err = c.storeKey(ctx, d.s, d.e, d.w, true)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// accepted reports whether head commits to the wrapped key as K(s,e).
func (c *Club) accepted(s db.Scope, e uint64, wrapped []byte, head *acl.Version) bool {
	return e <= head.Epochs[s] && c.verifyWrapped(wrapped, s, e, head.KeyChecks[s][e-1]) == nil
}

// mustDrop reports whether this device may not keep the drafted key of epoch e,
// as settleDrafts says.
func (c *Club) mustDrop(s db.Scope, e uint64, wrapped []byte, head *acl.Version, lost []*acl.Version) bool {
	if !c.accepted(s, e, wrapped, head) {
		return c.notForUs(s, e, wrapped, head, lost)
	}
	if head.Perm(c.dev.ID, s).CanRead() {
		return false
	}
	check := head.KeyChecks[s][e-1]
	return !SkippedEpoch(c.chain, s, e) || !slices.ContainsFunc(lost, func(v *acl.Version) bool {
		return e <= v.Epochs[s] && v.KeyChecks[s][e-1] == check && v.Perm(c.dev.ID, s).CanRead()
	})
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
