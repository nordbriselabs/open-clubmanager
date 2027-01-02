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

// This file uses the check of completeness.go for a start and for a rebuild by the pinned
// checkpoint (ADR 0015, sections 2 and 3). Two snapshots are compared by their completed
// states, and a base that lacks changes is loaded together with them.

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
