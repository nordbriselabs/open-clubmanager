package engine

import (
	"context"
	"errors"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file recognises the first snapshot of the club in a scope (§15.4), the anchor of
// ADR 0014, section 5: a valid one that names ACL version 1 and covers no segment. No
// fork lies before it, so it holds nothing of a lost branch. One that names a later
// version may, also if it covers no segment.
//
// An honest club has one per scope, or several with the same content. Nothing chooses a
// base by this yet.

// FirstSnapshotConflict names a scope with first snapshots of the club that differ in
// content, so that it cannot be told which one is true. Only a device that was an admin
// when the club was created and still is can cause that: a security warning.
type FirstSnapshotConflict struct {
	Scope db.Scope
	// Authors are the devices that signed them, sorted.
	Authors []string
}

// firstSeen remembers whether a file that looked like info names itself a first snapshot.
type firstSeen struct {
	info  transport.FileInfo
	first bool
}

// namesFirst reports whether raw has the header of a first snapshot of the club. It
// checks nothing else.
func namesFirst(raw []byte) bool {
	f, err := segment.Parse(raw)
	if err != nil {
		return false
	}
	h, err := f.SnapshotHeader()
	if err != nil || h.ACLVersion != 1 {
		return false
	}
	for _, fr := range h.Streams {
		if fr.Seq > 0 {
			return false
		}
	}
	return true
}

// firstFiles returns the files of scope s that are first snapshots of the club by their
// header, oldest first. They still have to be checked (firstSnapshots). unread: another
// file that may be one cannot be read now.
//
// The other snapshots an admin device wrote before the first new epoch have to be read to
// tell them apart. That happens once, as long as the file looks the same.
func (e *Engine) firstFiles(ctx context.Context, chain []*acl.Version, s db.Scope) (out []snapshotFile, unread bool, err error) {
	cands, err := e.snapshotFiles(ctx, s)
	if err != nil {
		return nil, unreadable(ctx, err), err
	}
	created := chain[0]
	for _, c := range cands {
		// The name of a valid snapshot says the same as its header (examineSnapshot).
		if c.en.Epoch != created.Epochs[s] || !writesSnapshots(created.ACL, c.en.DeviceID, s) {
			continue
		}
		seen, ok := e.firsts[c.path]
		if !ok || seen.info.Size != c.info.Size || !seen.info.ModTime.Equal(c.info.ModTime) {
			raw, err := e.get(ctx, c.path)
			if errors.Is(err, transport.ErrNotExist) {
				continue
			}
			if err != nil {
				if !unreadable(ctx, err) {
					return nil, false, err
				}
				unread = true
				continue
			}
			seen = firstSeen{c.info, namesFirst(raw)}
			if e.firsts == nil {
				e.firsts = map[string]firstSeen{}
			}
			e.firsts[c.path] = seen
		}
		if seen.first {
			out = append(out, c)
		}
	}
	return out, unread, nil
}

// firstSnapshots returns those of files, a result of firstFiles, that pass every check of
// §15.1 and so are first snapshots of the club. unread is as for firstFiles.
func (e *Engine) firstSnapshots(ctx context.Context, chain []*acl.Version, files []snapshotFile) (out []*base, unread bool, err error) {
	for _, c := range files {
		raw, err := e.get(ctx, c.path)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		var b *base
		if err == nil && namesFirst(raw) { // the file may be another one by now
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
			// Its author can write one that no device can build. It must neither stop the
			// sync nor hide the others.
			unchecked = true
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
