package engine

import (
	"context"
	"errors"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file recognises the first snapshot of the club in a scope (§15.4), the anchor of
// ADR 0014, section 5: a valid one that names ACL version 1 and covers no segment. No
// fork lies before it, so it holds nothing of a lost branch. One that names a later
// version may, also if it covers no segment.
//
// An honest club has one per scope, or several with the same content. Nothing chooses a
// base by this yet.
//
// Every device looks for them on each sync, so whoever may write to the folder must not
// be able to make that expensive. No file is read beyond the size of a snapshot, and only
// one that the right device signed is read and built again each time.

// FirstSnapshotConflict names a scope with first snapshots of the club that differ in
// content, so that it cannot be told which one is true. Only a device that was an admin
// when the club was created and still is can cause that: a security warning.
type FirstSnapshotConflict struct {
	Scope db.Scope
	// Authors are the devices that signed them, sorted.
	Authors []string
}

// firstVerdict is what a file alone says about being a first snapshot of the club.
type firstVerdict int

const (
	// firstNo: its header shows that it is none, or it is too large for a snapshot.
	firstNo firstVerdict = iota
	// firstMaybe: its header is that of a first snapshot, and its author signed it. All
	// other checks are left.
	firstMaybe
	// firstDamaged: it cannot be read as a file of its author. A cloud client may still be
	// writing it, maybe with the final size and time already.
	firstDamaged
)

// firstSeen remembers the verdict on a file that looked like info.
type firstSeen struct {
	info    transport.FileInfo
	verdict firstVerdict
	// read is Engine.firstReads when it was read.
	read uint64
}

// judgeFirst says whether raw, the file named by en, may be a first snapshot of the club.
// created is ACL version 1.
func (e *Engine) judgeFirst(created *acl.Version, en layout.Entry, raw []byte) firstVerdict {
	f, err := segment.Parse(raw)
	if err != nil {
		return firstDamaged
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		if _, err := f.UnverifiedSnapshotHeader(); err == nil {
			return firstNo
		}
		return firstDamaged
	}
	author := created.Device(h.DeviceID)
	if h.ACLVersion != 1 || author == nil || !namedBy(h, en) || h.ClubID != e.Club.Genesis().ClubID {
		return firstNo
	}
	for _, fr := range h.Streams {
		if fr.Seq > 0 {
			return firstNo
		}
	}
	pub, err := wire.ParsePublicKey(author.SignPub)
	if err != nil || f.Verify(pub) != nil {
		return firstDamaged
	}
	return firstMaybe
}

// namedBy reports whether the file name en says the same as the header h.
func namedBy(h *segment.SnapshotHeader, en layout.Entry) bool {
	return h.Scope == en.Scope && h.Epoch == en.Epoch && h.HLC == en.HLC && h.DeviceID == en.DeviceID
}

// firstFiles returns the files of scope s that may be first snapshots of the club
// (judgeFirst), oldest first. They still have to be checked (firstSnapshots). unread:
// another file that may be one cannot be read now.
//
// A file is read once, as long as it looks the same. A damaged one may change without
// that, so in each sync the one of them that was read longest ago is read again: one,
// however many there are.
func (e *Engine) firstFiles(ctx context.Context, chain []*acl.Version, s db.Scope) (out []snapshotFile, unread bool, err error) {
	cands, err := e.snapshotFiles(ctx, s)
	if err != nil {
		return nil, unreadable(ctx, err), err
	}
	created := chain[0]
	cands = slices.DeleteFunc(cands, func(c snapshotFile) bool {
		return c.en.Epoch != created.Epochs[s] || !writesSnapshots(created.ACL, c.en.DeviceID, s)
	})
	if e.firsts == nil {
		e.firsts = map[string]firstSeen{}
	}
	again := "" // the damaged file to read again
	listed := map[string]bool{}
	for _, c := range cands {
		listed[c.path] = true
		seen, ok := e.firsts[c.path]
		if !ok {
			continue
		}
		if seen.info.Size != c.info.Size || !seen.info.ModTime.Equal(c.info.ModTime) {
			delete(e.firsts, c.path)
		} else if seen.verdict == firstDamaged && (again == "" || seen.read < e.firsts[again].read) {
			again = c.path
		}
	}
	for p := range e.firsts {
		if sc, ok := parseSnapshotScope(p); ok && sc == s && !listed[p] {
			delete(e.firsts, p)
		}
	}
	for _, c := range cands {
		seen, ok := e.firsts[c.path]
		if !ok || c.path == again {
			raw, err := e.getLimited(ctx, c.path)
			if c.path == again { // another one's turn next, also if this cannot be read
				seen.read = e.firstReads
				e.firsts[c.path] = seen
			}
			seen = firstSeen{info: c.info, read: e.firstReads}
			e.firstReads++
			switch {
			case err == nil:
				seen.verdict = e.judgeFirst(created, c.en, raw)
			case errors.Is(err, transport.ErrNotExist):
				continue
			case errors.Is(err, transport.ErrTooLarge):
				seen.verdict = firstNo
			case unreadable(ctx, err):
				unread = true
				continue
			default:
				return nil, false, err
			}
			e.firsts[c.path] = seen
		}
		if seen.verdict == firstMaybe {
			out = append(out, c)
		}
	}
	return out, unread, nil
}

// firstSnapshots returns those of files, a result of firstFiles, that pass every check of
// §15.1 and so are first snapshots of the club. unread is as for firstFiles.
func (e *Engine) firstSnapshots(ctx context.Context, chain []*acl.Version, files []snapshotFile) (out []*base, unread bool, err error) {
	for _, c := range files {
		raw, err := e.getLimited(ctx, c.path)
		if errors.Is(err, transport.ErrNotExist) || errors.Is(err, transport.ErrTooLarge) {
			continue
		}
		var b *base
		if err == nil && e.judgeFirst(chain[0], c.en, raw) == firstMaybe { // it may be another one by now
			b, err = e.verifySnapshot(ctx, chain, c.en, raw)
		}
		if err != nil {
			if !unreadable(ctx, err) {
				return nil, false, err
			}
			unread = true
			continue
		}
		if b != nil {
			b.path = c.path
			out = append(out, b)
		}
	}
	return out, unread, nil
}

// firstConflict returns the authors of the first snapshots of the club in scope s if
// these differ in content, compared like a replay, and nil otherwise. unread is as for
// firstFiles: then there may be a conflict all the same.
func (e *Engine) firstConflict(ctx context.Context, chain []*acl.Version, s db.Scope) (authors []string, unread bool, err error) {
	files, unread, err := e.firstFiles(ctx, chain, s)
	if err != nil || len(files) < 2 {
		return nil, unread, err
	}
	firsts, unchecked, err := e.firstSnapshots(ctx, chain, files)
	if err != nil {
		return nil, false, err
	}
	differ := false
	var with *base // the first that can be built as a state
	for _, b := range firsts {
		other := b
		if with != nil {
			other = with
		}
		diff, err := replica.CompareReplay(ctx, s, b.state, other.state, nil)
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, err
			}
			// CompareReplay does not touch the database of this device, so this is about
			// the snapshot: its author can write one that no device can build. Left out,
			// it neither stops the sync nor hides the others nor keeps an old warning.
			continue
		}
		with = other
		differ = differ || diff != nil
		authors = append(authors, b.hdr.DeviceID)
	}
	if !differ {
		return nil, unread || unchecked, nil
	}
	slices.Sort(authors)
	return slices.Compact(authors), false, nil
}

// firstConflicts returns the scopes this device may read whose first snapshots
// contradict each other. Each sync looks anew, whether the scope is marked or not, as the
// second one may turn up at any time. It marks nothing (ADR 0014, section 5, "Two
// anchors"). While a file cannot be read, a conflict found before stays.
func (e *Engine) firstConflicts(ctx context.Context, chain []*acl.Version) ([]FirstSnapshotConflict, error) {
	var out []FirstSnapshotConflict
	for _, s := range readable(chain[len(chain)-1], e.self()) {
		authors, unread, err := e.firstConflict(ctx, chain, s)
		if err != nil && !unread {
			return nil, err
		}
		if authors == nil && unread {
			if i := slices.IndexFunc(e.conflicts, func(c FirstSnapshotConflict) bool { return c.Scope == s }); i >= 0 {
				authors = e.conflicts[i].Authors
			}
		}
		if authors != nil {
			out = append(out, FirstSnapshotConflict{s, authors})
		}
	}
	e.conflicts = out
	return out, nil
}
