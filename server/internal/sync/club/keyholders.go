package club

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// This file starts a new epoch of a scope if a device that may not read it may
// have its current key (§9, ADR 0012), e.g. because key files were written for
// it and the version that would have let it read was never published.
//
// Anyone who can write to the folder can name a device there. So whatever is in
// the way of an epoch that is needed only for this never stops a change: after a
// second try the change goes on without it, and KeyHolders names the devices.

const (
	// maxFoundIDs bounds how many ids that no version lists are stored per key
	// from the names in the folder: anybody can invent them.
	maxFoundIDs = 16
	// maxEpochTries is how often one change tries to start such an epoch.
	maxEpochTries = 2
)

// folderError marks an error of the folder, or of what lies in it, as opposed
// to one of the local database.
type folderError struct{ err error }

func (e *folderError) Error() string { return e.err.Error() }
func (e *folderError) Unwrap() error { return e.err }

func inFolder(err error) error {
	if err == nil {
		return nil
	}
	return &folderError{err}
}

func isFolderError(err error) bool {
	var f *folderError
	return errors.As(err, &f)
}

// currentCheck returns the key_checks entry of the current key of s, which
// names the key also where another branch uses the same epoch number.
func currentCheck(v *acl.ACL, s db.Scope) string { return v.KeyChecks[s][v.Epochs[s]-1] }

// readersOf returns the devices that got the current key of s in head with one
// of versions, which let them read s and commit to the same key.
func readersOf(versions []*acl.Version, head *acl.ACL, s db.Scope) []string {
	e, check := head.Epochs[s], currentCheck(head, s)
	var out []string
	for _, v := range versions {
		if e <= v.Epochs[s] && v.KeyChecks[s][e-1] == check {
			out = append(out, v.Readers(s)...)
		}
	}
	return out
}

// namedInFolder returns the devices whose name a file of the current key of s
// has: a key file, or a copy for exactly this key. Only the name counts, since
// nobody else can open the file.
func (c *Club) namedInFolder(ctx context.Context, head *acl.ACL, s db.Scope) ([]string, error) {
	e, check := head.Epochs[s], currentCheck(head, s)
	// A file or a link in place of the epoch's directory lists as no files at
	// all, but the key files may only have been moved away.
	nonDirs, err := c.tr.NonDirs(ctx, scopeDir(s))
	if err != nil {
		return nil, inFolder(err)
	}
	name := strconv.FormatUint(e, 10)
	if slices.Contains(nonDirs, name) {
		return nil, blockedError(s, name)
	}
	files, err := c.tr.List(ctx, scopeDir(s)+"/"+name+"/")
	if err != nil {
		return nil, inFolder(err)
	}
	var out []string
	for _, f := range files {
		p, ok := layout.Parse(f.Path)
		if !ok || p.Recipient == layout.RootRecipient {
			continue
		}
		if p.Kind == layout.KindKeyCopy {
			own, err := copyPath(s, e, p.Recipient, check)
			if err != nil {
				return nil, err
			}
			ok = own == f.Path
		}
		if ok {
			out = append(out, p.Recipient)
		}
	}
	return out, nil
}

// recordedRecipients returns the devices this one stored for the key.
func recordedRecipients(ctx context.Context, q queryer, s db.Scope, check string) ([]string, error) {
	var out []string
	err := scanAll(ctx, q, `SELECT recipient FROM sync_key_recipients WHERE scope = ? AND key_check = ?`, func(r scanner) error {
		var id string
		err := r.Scan(&id)
		out = append(out, id)
		return err
	}, s, check)
	return out, err
}

// givenKey returns the devices this one wrote files of the key for. Those only
// found named in the folder are left out: anybody can put a name there.
func givenKey(ctx context.Context, q queryer, s db.Scope, check string) ([]string, error) {
	var out []string
	err := scanAll(ctx, q, `SELECT recipient FROM sync_key_recipients WHERE scope = ? AND key_check = ? AND found = 0`, func(r scanner) error {
		var id string
		err := r.Scan(&id)
		out = append(out, id)
		return err
	}, s, check)
	return out, err
}

// withheld reports whether id, a new reader, must not get the key that line
// names for the skipped epoch e, because this device drafted it and kept it back
// from a reader when it skipped the epoch: the key may be that of a version it
// does not know (skippedKey). If one of others commits to the key, that version
// decides instead (mayHaveSkipped).
func (c *Club) withheld(ctx context.Context, line, others []*acl.Version, s db.Scope, e uint64, check, id string) (bool, error) {
	if anyNames(others, s, e, check) {
		return false, nil
	}
	given, err := givenKey(ctx, c.db, s, check)
	// A device that is not among them itself only passed the key on: one that
	// keeps a key back is its own recipient, or stored itself then (rotate). One
	// that got the key later did not store that (onlyReceived).
	if err != nil || slices.Contains(given, id) || !slices.Contains(given, c.dev.ID) {
		return false, err
	}
	by := skippedBy(line, s, e)
	return by != nil && slices.ContainsFunc(by.Readers(s), func(r string) bool { return !slices.Contains(given, r) }), nil
}

// skippedBy returns the version of line that skipped epoch e of s, the first one
// that names its key, or nil if there is none.
func skippedBy(line []*acl.Version, s db.Scope, e uint64) *acl.Version {
	i := slices.IndexFunc(line, func(v *acl.Version) bool { return e <= v.Epochs[s] })
	if i < 0 {
		return nil
	}
	return line[i]
}

// onlyReceived reports whether this device neither drafted the key that the chain
// names for the skipped epoch e nor kept it back, though it gets the key now, e.g.
// with the recovery kit. Then it must not store itself for the key: withheld would
// take it for the device that did. It stores itself as always
//   - if it has a record of the key: it may have drafted it for a version it does
//     not know while another device skipped the epoch,
//   - if it skipped the epoch itself, also if its record is gone,
//   - if one of others commits to the key, whose current one it may be there (ADR
//     0012).
func (c *Club) onlyReceived(ctx context.Context, line, others []*acl.Version, s db.Scope, e uint64, check string) (bool, error) {
	if by := skippedBy(line, s, e); by != nil && by.Author == c.dev.ID || anyNames(others, s, e, check) {
		return false, nil
	}
	given, err := givenKey(ctx, c.db, s, check)
	return err == nil && len(given) == 0, err
}

// anyNames reports whether one of versions commits to the key with the given
// check for epoch e of s.
func anyNames(versions []*acl.Version, s db.Scope, e uint64, check string) bool {
	return slices.ContainsFunc(versions, func(v *acl.Version) bool { return e <= v.Epochs[s] && v.KeyChecks[s][e-1] == check })
}

// extraEpoch is a new epoch of a scope that only the devices holders need: they
// may have the current key and may not read the scope in the new version.
type extraEpoch struct {
	scope   db.Scope
	holders []string
	// unchecked is set if the folder could not be looked into, so that there
	// may be more holders.
	unchecked bool
	jobs      []keyJob // nil if the change goes on without the epoch
	tries     int
}

// keyHolders returns the devices that may have the key of s that is current in
// head, but may not read s in next. If the folder cannot be listed, also not the
// second time, folderErr is set and only those known without it are returned.
func (c *Club) keyHolders(ctx context.Context, head *acl.Version, next *acl.ACL, s db.Scope, versions []*acl.Version) (ids []string, folderErr, err error) {
	ids, err = recordedRecipients(ctx, c.db, s, currentCheck(head.ACL, s))
	if err != nil {
		return nil, nil, err
	}
	ids = append(ids, readersOf(versions, head.ACL, s)...)
	var named []string
	for range maxEpochTries {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if named, folderErr = c.namedInFolder(ctx, head.ACL, s); folderErr == nil {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if folderErr != nil && !isFolderError(folderErr) {
		return nil, nil, folderErr
	}
	ids = append(ids, named...)
	slices.Sort(ids)
	ids = slices.DeleteFunc(slices.Compact(ids), func(id string) bool { return next.Perm(id, s).CanRead() })
	return ids, folderErr, nil
}

// revokedIn returns the devices that are active in head and not in next.
func revokedIn(head *acl.Version, next *acl.ACL) []string {
	var out []string
	for _, d := range head.Devices {
		if n := next.Device(d.DeviceID); d.Active() && (n == nil || !n.Active()) {
			out = append(out, d.DeviceID)
		}
	}
	return out
}

// startExtra gives the scope of x a new epoch in next. If the folder does not
// allow it, also not with the last try, next is as without x.
func (c *Club) startExtra(ctx context.Context, head *acl.Version, next *acl.ACL, x *extraEpoch, versions, lost []*acl.Version) error {
	for x.tries < maxEpochTries {
		if err := ctx.Err(); err != nil {
			return err
		}
		x.tries++
		jobs, err := c.rotate(ctx, head, next, x.scope, next.Readers(x.scope), false, versions, lost)
		if err == nil {
			wipeJobs(x.jobs)
			x.jobs = jobs
			return nil
		}
		if !isFolderError(err) {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	wipeJobs(x.jobs)
	x.jobs = nil
	next.Epochs[x.scope] = head.Epochs[x.scope]
	next.KeyChecks[x.scope] = slices.Clone(head.KeyChecks[x.scope])
	// Before the version is published, so that a crash loses neither the
	// devices nor the warning.
	return c.recordHolders(ctx, head, x, versions)
}

// eachExtra runs step for the files of every epoch in extras. Where the folder
// does not allow it, startExtra tries once more or gives up; again is then set,
// as next has to be signed anew.
func (c *Club) eachExtra(ctx context.Context, head *acl.Version, next *acl.ACL, extras []*extraEpoch, versions, lost []*acl.Version, step func(context.Context, []keyJob) error) (again bool, err error) {
	for _, x := range extras {
		if x.jobs == nil {
			continue
		}
		err := step(ctx, x.jobs)
		if err == nil {
			continue
		}
		if cerr := ctx.Err(); cerr != nil {
			return false, cerr
		}
		if !isFolderError(err) {
			return false, err
		}
		if err := c.startExtra(ctx, head, next, x, versions, lost); err != nil {
			return false, err
		}
		again = true
	}
	return again, nil
}

// recordRecipients stores for whom the files of jobs are, before the first one
// is written. next has the key_checks entries of their keys. The record is on
// disk when it returns: a power loss must not undo it while a key file stays.
func (c *Club) recordRecipients(ctx context.Context, next *acl.ACL, jobs []keyJob) error {
	if len(jobs) == 0 {
		return nil
	}
	return db.DurableTx(ctx, c.db, func(tx *sql.Tx) error {
		for _, j := range jobs {
			if j.recipient == layout.RootRecipient || j.noRecord {
				continue
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO sync_key_recipients (scope, key_check, recipient) VALUES (?, ?, ?)
				 ON CONFLICT (scope, key_check, recipient) DO UPDATE SET found = 0`,
				j.scope, next.KeyChecks[j.scope][j.epoch-1], j.recipient); err != nil {
				return fmt.Errorf("club: store the recipients of key files: %w", err)
			}
		}
		return nil
	})
}

// recordHolders stores the devices x is needed for, as the change goes on
// without it. Of ids that none of versions lists at most maxFoundIDs are
// stored per key: one is enough for the next version to try again. The rows are
// on disk when it returns, before the version is published.
func (c *Club) recordHolders(ctx context.Context, head *acl.Version, x *extraEpoch, versions []*acl.Version) error {
	return db.DurableTx(ctx, c.db, func(tx *sql.Tx) error {
		return recordFound(ctx, tx, currentCheck(head.ACL, x.scope), x, versions)
	})
}

// recordFound is recordHolders in tx, for the key with the given check.
func recordFound(ctx context.Context, tx *sql.Tx, check string, x *extraEpoch, versions []*acl.Version) error {
	listed := func(id string) bool {
		return slices.ContainsFunc(versions, func(v *acl.Version) bool { return v.Device(id) != nil })
	}
	unlisted := 0
	if err := scanAll(ctx, tx, `SELECT recipient FROM sync_key_recipients WHERE scope = ? AND key_check = ? AND found = 1`, func(r scanner) error {
		var id string
		err := r.Scan(&id)
		if !listed(id) {
			unlisted++
		}
		return err
	}, x.scope, check); err != nil {
		return err
	}
	for _, id := range x.holders {
		known := listed(id)
		if !known && unlisted >= maxFoundIDs {
			continue
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO sync_key_recipients (scope, key_check, recipient, found) VALUES (?, ?, ?, 1) ON CONFLICT DO NOTHING`,
			x.scope, check, id)
		if err != nil {
			return fmt.Errorf("club: store the devices that may have a key: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n > 0 && !known {
			unlisted++
		}
	}
	return nil
}

// KeyHolder is a device that may have the current key of a scope that its role
// does not let it read (§9, ADR 0012). It can read what is written there until
// the next version of the access list starts a new epoch.
type KeyHolder struct {
	Scope    db.Scope
	DeviceID string
	// Device is its entry in the accepted access list, or nil. In a
	// HeldKeysError it is the one of the version that was not made.
	Device *acl.Device
}

// HeldKeysError is the error of a change that may have written the current key
// of a scope for a new reader, but failed or lost (ADR 0012, section 4). Another
// admin device may not know of it. So whoever shows the error has to name
// Holders and say that the next change belongs on this device. The message is
// that of Err.
type HeldKeysError struct {
	Holders []KeyHolder
	Err     error
}

func (e *HeldKeysError) Error() string { return e.Err.Error() }
func (e *HeldKeysError) Unwrap() error { return e.Err }

// heldKeysError wraps err, the error of the change from head to next, if one of
// jobs is a current key for a device that may not read the scope. If next was
// published and lost, the version accepted now counts instead of head. With the
// recovery kit this also names the device it is used on, like KeyHolders does:
// whoever enters the kit may not be the one who uses the device later.
func (c *Club) heldKeysError(err error, head *acl.Version, next *acl.ACL, jobs []keyJob) error {
	if now := c.head(); now != nil && errors.Is(err, acl.ErrLostConcurrent) {
		head = now
	}
	var holders []KeyHolder
	for _, j := range jobs {
		s, id := j.scope, j.recipient
		if id == layout.RootRecipient || j.epoch != head.Epochs[s] ||
			next.KeyChecks[s][j.epoch-1] != currentCheck(head.ACL, s) || head.Perm(id, s).CanRead() {
			continue
		}
		holders = append(holders, KeyHolder{Scope: s, DeviceID: id, Device: next.Device(id)})
	}
	if len(holders) == 0 {
		return err
	}
	return &HeldKeysError{Holders: holders, Err: err}
}

// KeyHolders returns the devices this one knows, without the folder, to maybe
// have a current key they may not have, and the scopes for which the last
// change could not check the folder.
func (c *Club) KeyHolders(ctx context.Context) (holders []KeyHolder, unchecked []db.Scope, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	head := c.head()
	if head == nil {
		return nil, nil, nil
	}
	versions := slices.Concat(c.chain, c.beside)
	for _, s := range db.Scopes {
		ids, err := recordedRecipients(ctx, c.db, s, currentCheck(head.ACL, s))
		if err != nil {
			return nil, nil, err
		}
		ids = append(ids, readersOf(versions, head.ACL, s)...)
		slices.Sort(ids)
		for _, id := range slices.Compact(ids) {
			if !head.Perm(id, s).CanRead() {
				holders = append(holders, KeyHolder{Scope: s, DeviceID: id, Device: head.Device(id)})
			}
		}
	}
	return holders, slices.Clone(c.unchecked), nil
}
