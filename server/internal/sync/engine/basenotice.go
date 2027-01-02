package engine

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// This file says what a sync reports about snapshots that lack changes or may lack some
// (ADR 0015, sections 2 and 3). A notice follows from what is stored and not from the sync
// that started the scope, so it stays as long as it is true.

// BaseNotice says that the state of a scope came from a snapshot that lacks changes, or may
// lack some. It is no security warning: an honest device with an old app version writes such
// a one.
type BaseNotice struct {
	Scope db.Scope
	// Path and Author are those of the snapshot.
	Path   string
	Author string
	// Completed: it lacks changes, and this device added them from the segments it covers,
	// as far as they are there (MayLack). That stays true as long as the scope rests on it.
	Completed bool
	// MayLack: a segment below the positions could not be checked, so that it cannot be ruled
	// out that changes are missing. It ends by itself once everything could be checked.
	MayLack bool
	// Open lists these segments, with MayLack. It is empty if they are not known, as after a
	// start of the app while a rebuild is pending.
	Open []OpenSegment
	// OpenMore is the number of further ones Open leaves out (maxOpenSegments).
	OpenMore int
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
	// OpenApp: this app version cannot read or apply it.
	OpenApp = "app_version"
	// OpenSignature: the snapshot names a file that the device of the stream did not sign.
	OpenSignature = "signature"
	// OpenCutoff: the position the snapshot names in the stream of a removed device does not
	// lead to its cutoff.
	OpenCutoff = "cutoff"
	// OpenUnclear: it cannot be judged for another reason.
	OpenUnclear = "unclear"
)

// maxOpenSegments bounds the lists of open segments. Any device that may write can add as
// many as it likes that have to wait, for example by naming a newer schema version.
const maxOpenSegments = 100

// openSegments returns the segments of waits, each once, and how many it left out. Those
// whose files are missing come first, as somebody can bring them back. Of each stream only
// the topmost missing one is known: no hash leads further down. Then come the reasons that
// may point to a manipulation, also at most one per stream and snapshot. Of the others there
// can be any number, and they must not push these out.
func openSegments(waits ...snapWait) (out []OpenSegment, more int) {
	seen := map[OpenSegment]bool{}
	var suspect, others []OpenSegment
	for _, w := range waits {
		reason := OpenUnclear
		switch w.kind {
		case waitFile:
			reason = OpenMissing
		case waitKey:
			reason = OpenKey
		case waitACL:
			reason = OpenACL
		case waitApp:
			reason = OpenApp
		case waitSignature:
			reason = OpenSignature
		case waitCutoff:
			reason = OpenCutoff
		}
		o := OpenSegment{Device: w.ref.device, Seq: w.ref.seq, Reason: reason}
		if seen[o] {
			continue
		}
		seen[o] = true
		switch w.kind {
		case waitFile:
			out = append(out, o)
		case waitSignature, waitCutoff:
			suspect = append(suspect, o)
		default:
			others = append(others, o)
		}
	}
	out = slices.Concat(out, suspect, others)
	if more = len(out) - maxOpenSegments; more > 0 {
		return slices.Clone(out[:maxOpenSegments]), more
	}
	return out, 0
}

// Contradiction names the two snapshots that differ although every change of the segments
// was added to both. Nobody can tell which one is wrong.
type Contradiction struct {
	// Path and Author are those of the snapshot that was refused.
	Path   string
	Author string
	// BasePath and BaseAuthor are those of the one it was compared with. That one is older, or
	// covers the refused one (compareOpen).
	BasePath   string
	BaseAuthor string
	// Open lists the segments below either of them that could not be checked. Without them
	// two honest snapshots may differ. That makes the contradiction no less a warning: whoever
	// can delete files could hide a real one otherwise.
	Open []OpenSegment
	// OpenMore is the number of further ones Open leaves out (maxOpenSegments).
	OpenMore int
}

// baseNotices returns what to report about the bases of the readable scopes, after
// fillScopes looked for what they lack. It reads the folder only after a removal
// (baseComplete).
func (e *Engine) baseNotices(ctx context.Context, chain []*acl.Version) ([]BaseNotice, error) {
	var out []BaseNotice
	for _, s := range readable(chain[len(chain)-1], e.self()) {
		n := BaseNotice{Scope: s}
		var hash string
		err := e.DB.QueryRowContext(ctx, `SELECT snapshot, hash FROM sync_scopes WHERE scope = ?`, s).Scan(&n.Path, &hash)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		known, err := e.recallVerdict(ctx, chain, hash)
		if err != nil {
			return nil, err
		}
		if known != nil && known.verdict == snapLacking {
			if n.Completed, err = e.appliedAny(ctx, known.changed); err != nil {
				return nil, err
			}
		}
		st, err := e.filledState(ctx, chain, s)
		if err != nil {
			return nil, err
		}
		if !st.done || st.gap {
			complete, err := e.baseComplete(ctx, chain, s, n.Path, hash, known, nil)
			if err != nil {
				return nil, err
			}
			if n.MayLack = !complete; n.MayLack {
				n.Open, n.OpenMore = openSegments(e.fillWaits[s]...)
			}
		}
		if n.Completed || n.MayLack {
			if en, ok := layout.Parse(n.Path); ok {
				n.Author = en.DeviceID
			}
			out = append(out, n)
		}
	}
	return out, nil
}

// appliedAny reports whether this device applied the changes of one of segs itself.
func (e *Engine) appliedAny(ctx context.Context, segs []segmentRef) (bool, error) {
	for _, r := range segs {
		var applied bool
		if err := e.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_history WHERE device_id = ? AND scope = ? AND seq = ?)`,
			r.device, r.scope, r.seq).Scan(&applied); err != nil || applied {
			return applied, err
		}
	}
	return false, nil
}
