package engine

import (
	"cmp"
	"context"
	"database/sql"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// This file uses the check of completeness.go for a scope the pinned checkpoint names (ADR
// 0015, sections 2 and 3). Two snapshots are compared by their completed states, and a base
// that lacks changes is loaded together with them.

// completion is what e.complete found about a base.
type completion struct {
	found *completeness
	// state is the completed state, or the one of the snapshot if nothing was added. It is
	// nil if gone is set.
	state *replica.Snapshot
	// added are the segments with the changes the snapshot lacks.
	added []*checked
	// gone is a segment that is needed for them and cannot be used now. The snapshot is
	// used nowhere then. If its file is there and only cannot be read now (unread), nobody
	// may go on as if the snapshot were not there.
	gone *snapWait
}

// complete checks b against its own segments, once for each time b was read, and returns
// the state it is used with. It may store what the check found (checkComplete).
func (e *Engine) complete(ctx context.Context, chain []*acl.Version, s db.Scope, b *base) (*completion, error) {
	if b.completion != nil {
		return b.completion, nil
	}
	found, err := e.checkComplete(ctx, chain, s, b)
	if err != nil {
		return nil, err
	}
	out := &completion{found: found}
	if out.state, out.added, out.gone, err = e.completedState(ctx, chain, s, b, found); err != nil {
		return nil, err
	}
	b.completion = out
	return out, nil
}

// addMissing applies to scope s, in the transaction tx that loaded the base b, the changes b
// lacks. Like those fillBelow finds later, they keep their clocks, get entries in the
// history, and their erasures are listed with the author of their segment. Own segments are
// left to readBack. It returns errGapLost if the ACL changed since b was checked: the
// changes may not count any more.
func (e *Engine) addMissing(ctx context.Context, tx *sql.Tx, s db.Scope, b *base) error {
	if b.completion == nil {
		return nil
	}
	segs := slices.DeleteFunc(slices.Clone(b.completion.added), func(c *checked) bool { return c.hdr.DeviceID == e.self() })
	if len(segs) == 0 {
		return nil
	}
	if ok, err := onHead(ctx, tx, b.head); err != nil {
		return err
	} else if !ok {
		return errGapLost{s}
	}
	// By their clocks, so that a row is there before a change or an erasure of it.
	slices.SortFunc(segs, func(a, b *checked) int {
		return cmp.Or(cmp.Compare(a.hdr.HLCMin, b.hdr.HLCMin), cmp.Compare(a.hdr.DeviceID, b.hdr.DeviceID), cmp.Compare(a.hdr.Seq, b.hdr.Seq))
	})
	return e.fillIn(ctx, tx, s, segs, []db.Scope{s})
}

// BaseNotice says that a scope started from a snapshot that lacks changes, or may lack some.
// It is no security warning: an honest device with an old app version writes such a one.
type BaseNotice struct {
	Scope db.Scope
	// Path and Author are those of the snapshot.
	Path   string
	Author string
	// Completed: it lacked changes, which were added from the segments it covers.
	Completed bool
	// Open lists the covered segments that could not be checked, so that it cannot be ruled
	// out that changes are missing. It is empty if everything was checked.
	Open []OpenSegment
}

// OpenSegment is a segment below a snapshot that could not be checked.
type OpenSegment struct {
	// Device is the device of the stream.
	Device string
	Seq    uint64
	// Reason is one of the Open* values.
	Reason string
}

// Reasons of an OpenSegment.
const (
	// OpenMissing: the file is missing, or cannot be read.
	OpenMissing = "missing"
	// OpenKey: this device does not have the key yet.
	OpenKey = "key"
	// OpenACL: it names a version of the access list this device does not have yet.
	OpenACL = "acl_version"
	// OpenUnclear: it cannot be judged for another reason. The app is too old, the device
	// of the stream did not sign the file, or the position of a removed device does not
	// lead to its cutoff.
	OpenUnclear = "unclear"
)

// baseNotice returns what to report about the base b of scope s, or nil.
func baseNotice(s db.Scope, b *base) *BaseNotice {
	if b.completion == nil || b.completion.found.verdict == snapComplete {
		return nil
	}
	n := &BaseNotice{Scope: s, Path: b.path, Author: b.hdr.DeviceID, Completed: len(b.completion.added) > 0}
	for _, w := range b.completion.found.waits {
		reason := OpenUnclear
		switch w.kind {
		case waitFile:
			reason = OpenMissing
		case waitKey:
			reason = OpenKey
		case waitACL:
			reason = OpenACL
		}
		n.Open = append(n.Open, OpenSegment{Device: w.ref.device, Seq: w.ref.seq, Reason: reason})
	}
	return n
}

// Contradiction names the two snapshots that differ although every change of the segments
// was added to both. Nobody can tell which one is wrong.
type Contradiction struct {
	// Path and Author are those of the snapshot that was refused.
	Path   string
	Author string
	// BasePath and BaseAuthor are those of the older one it was compared with.
	BasePath   string
	BaseAuthor string
}
