package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file finds out whether a snapshot holds the changes it claims to hold (ADR 0015,
// section 1). An app version from before the read-back of own segments could write one
// that does not. The device follows every stream of the snapshot from its frontier down
// to segment 1, by the hash each segment names for the one before it, and applies what
// counts to the state of the snapshot once more, in memory. To a complete one that
// changes nothing.
//
// "Complete" is no proof of the content: a snapshot may still hold made-up values. What
// was found is kept in completerecord.go. Nothing uses it yet (#996 to #999, #686).

// snapVerdict says what the check of a snapshot against its own segments found.
type snapVerdict int

const (
	// snapOpen: nothing is missing so far, but a covered segment could not be read or
	// judged.
	snapOpen snapVerdict = iota
	// snapComplete: every covered segment was read and judged, and none adds anything.
	snapComplete
	// snapLacking: it lacks changes of segments it covers.
	snapLacking
)

// completeness is the result of checkComplete.
type completeness struct {
	verdict snapVerdict
	// changed are, for snapLacking, the segments with changes the snapshot lacks.
	changed []segmentRef
	// gap, for snapLacking: a covered segment could not be read or judged either, so
	// it may lack more than changed holds.
	gap bool
	// waits say, for snapOpen and a gap, what has to arrive before it makes sense to check
	// again. They are not known after a restart.
	waits []snapWait
}

// final reports whether a later check can find nothing else.
func (c *completeness) final() bool {
	return c.verdict == snapComplete || (c.verdict == snapLacking && !c.gap)
}

// missing returns the covered segments whose files are missing or cannot be read.
func (c *completeness) missing() []segmentRef {
	var out []segmentRef
	for _, w := range c.waits {
		if w.kind == waitFile {
			out = append(out, w.ref)
		}
	}
	return out
}

// waitKind is what a covered segment that cannot be judged waits for.
type waitKind int

const (
	// waitNone: for nothing that can arrive while the app runs, such as an update.
	waitNone waitKind = iota
	waitFile          // the file ref
	waitKey           // the key of epoch n
	waitACL           // the ACL version n
)

// snapWait is one reason why the check of a snapshot is not final.
type snapWait struct {
	kind waitKind
	ref  segmentRef
	n    uint64
	// unread: the file is there and cannot be read now. That says nothing about the
	// snapshot, so the result is not stored.
	unread bool
	// stamp is the size and time of another file at the place of ref that was read
	// already. It is not read again until they change: anybody with access to the folder
	// can put one there.
	stamp string
}

// checkComplete checks the verified snapshot b of scope s against its own segments. It
// reads the folder only if no earlier result holds: one found for the same file under a
// version of chain (recallVerdict), or one that is not final and still waits for
// the same files, keys or ACL versions. An error is none of the snapshot, and nothing is
// stored then. It runs within a sync run (scope keys of the run).
func (e *Engine) checkComplete(ctx context.Context, chain []*acl.Version, s db.Scope, b *base) (*completeness, error) {
	if claimsNothing(b.hdr) {
		return &completeness{verdict: snapComplete}, nil
	}
	known, err := e.recallVerdict(ctx, chain, b.hash)
	if err != nil {
		return nil, err
	}
	if known != nil {
		void, err := e.withdrawn(ctx, chain[len(chain)-1], s, b.hdr, known)
		if err != nil {
			return nil, err
		}
		if void {
			known = nil
			delete(e.opens, b.hash)
		} else if known.final() {
			return known, nil
		}
	}
	if o, ok := e.opens[b.hash]; ok && slices.ContainsFunc(chain, func(v *acl.Version) bool { return v.Hash() == o.head }) {
		over, err := e.waitOver(ctx, chain[len(chain)-1], s, o.found.waits)
		if err != nil {
			return nil, err
		}
		if !over {
			return o.found, nil
		}
	}
	found, read, err := e.replayOwnSegments(ctx, chain, s, b)
	if err != nil {
		return nil, err
	}
	if known != nil && !found.final() {
		// What an earlier check found stays true, also if its file is gone now. Without it
		// the snapshot is not used (completedState).
		for _, r := range known.changed {
			if !read[r] {
				found.verdict, found.gap = snapLacking, true
				found.changed = append(found.changed, r)
			}
		}
	}
	if !slices.ContainsFunc(found.waits, func(w snapWait) bool { return w.unread }) {
		if err := e.storeVerdict(ctx, chain[len(chain)-1], s, b, found); err != nil {
			return nil, err
		}
	}
	delete(e.opens, b.hash)
	if !found.final() {
		if e.opens == nil {
			e.opens = map[string]openCheck{}
		}
		e.opens[b.hash] = openCheck{head: chain[len(chain)-1].Hash(), found: found}
	}
	return found, nil
}

// openCheck is a result of checkComplete that is not final, with the ACL head it was
// found under. It is kept in memory only.
type openCheck struct {
	head  string
	found *completeness
}

// claimsNothing reports whether the snapshot header h names no position, like the first
// snapshot of the club.
func claimsNothing(h *segment.SnapshotHeader) bool {
	for _, fr := range h.Streams {
		if fr.Seq > 0 {
			return false
		}
	}
	return true
}

// completedState returns the state of the snapshot b after checkComplete found c: for a
// snapshot that lacks changes its own with these, and the segments they come from. If one
// of them is gone, cannot be read or does not count now, it returns that one and no state,
// and the snapshot must not be used. So it is without a file that leads from a removed
// device's stream to its cutoff.
func (e *Engine) completedState(ctx context.Context, chain []*acl.Version, s db.Scope, b *base, c *completeness) (*replica.Snapshot, []*checked, *segmentRef, error) {
	if c.verdict != snapLacking {
		return b.state, nil, nil, nil
	}
	var added []*checked
	led := map[string]bool{}
	for _, r := range c.changed {
		if !led[r.device] {
			// The device may have been removed since.
			leads, wait, err := e.leadsToCutoff(ctx, chain[len(chain)-1], s, frontierRef(s, r.device, b.hdr))
			if err != nil {
				return nil, nil, nil, err
			}
			if wait != nil {
				return nil, nil, &wait.ref, nil
			}
			if !leads {
				return nil, nil, &r, nil
			}
			led[r.device] = true
		}
		raw, _, err := e.coveredSegment(ctx, r)
		if err != nil {
			return nil, nil, nil, err
		}
		if raw == nil {
			return nil, nil, &r, nil
		}
		prev, _ := prevOf(raw)
		seg, err := e.verify(ctx, chain, r.device, s, r.seq, prev, raw)
		if err != nil {
			return nil, nil, nil, err
		}
		if seg.verdict != accept {
			return nil, nil, &r, nil
		}
		added = append(added, seg)
	}
	state, err := func() (st *replica.Snapshot, err error) {
		t, err := replica.NewCompletion(ctx, s, b.state)
		if err != nil {
			return nil, err
		}
		defer func() { err = errors.Join(err, t.Close()) }()
		for _, seg := range added {
			if _, err := t.Add(changesOf(seg)); err != nil {
				return nil, err
			}
		}
		st, _, err = t.State()
		return st, err
	}()
	if err != nil {
		return nil, nil, nil, err
	}
	return state, added, nil, nil
}

// frontierRef returns the segment the snapshot header h names as the last one of device.
func frontierRef(s db.Scope, device string, h *segment.SnapshotHeader) segmentRef {
	fr := h.Streams[device]
	return segmentRef{device, s, fr.Seq, frontierHash(fr)}
}

// changesOf returns the changes of a segment that counts, with their clocks.
func changesOf(c *checked) []replica.Change {
	out := make([]replica.Change, 0, len(c.ops))
	for _, o := range c.ops {
		out = append(out, replica.FromOp(o, c.clockEpoch, c.hdr.DeviceID))
	}
	return out
}

// coveredSegment returns the bytes of the segment r, or nil if the folder does not hold
// them: the file is missing, too large, synced in part or another one. unread: a file is
// there and cannot be read now.
func (e *Engine) coveredSegment(ctx context.Context, r segmentRef) (raw []byte, unread bool, err error) {
	raw, err = e.readOwnSegment(ctx, r) // of any device: only own ones wait for upload
	if err != nil && unreadable(ctx, err) {
		return nil, true, nil
	}
	return raw, false, err
}

// streamWalk follows one stream of a snapshot down from its frontier.
type streamWalk struct {
	frontier segmentRef
	// next is the segment to read next; next.seq is 0 at the end.
	next segmentRef
	// started: the stream was found to lead to the cutoff of its device (leadsToCutoff).
	started bool
	// counts are the segments read that count, newest first.
	counts []*checked
	waits  []snapWait
	// refused: an invalid segment was met. The stream ends before it (§13.2), so
	// nothing above it counts.
	refused bool
}

// refuse drops what was read so far, as an invalid segment lies below it.
func (w *streamWalk) refuse() { w.counts, w.waits, w.refused = nil, nil, true }

// walk reads the segments of w down to the one after stop. It adds those read to read.
func (e *Engine) walk(ctx context.Context, chain []*acl.Version, s db.Scope, w *streamWalk, stop uint64, read map[segmentRef]bool) error {
	head := chain[len(chain)-1]
	if !w.started && w.next.seq > stop {
		w.started = true
		leads, wait, err := e.leadsToCutoff(ctx, head, s, w.frontier)
		if err != nil {
			return err
		}
		if !leads {
			w.next = segmentRef{}
			if wait == nil {
				w.refused = true
				return nil
			}
			w.waits = append(w.waits, *wait)
			return nil
		}
	}
	for w.next.seq > stop {
		r := w.next
		raw, unread, err := e.coveredSegment(ctx, r)
		if err != nil {
			return err
		}
		if raw == nil {
			// No hash leads further down.
			w.waits = append(w.waits, snapWait{kind: waitFile, ref: r, unread: unread})
			w.next = segmentRef{}
			return nil
		}
		read[r] = true
		f, err := segment.Parse(raw)
		var h *segment.Header
		if err == nil {
			h, err = f.SegmentHeader()
		}
		if err != nil {
			// The author of the snapshot signed for a file that is no segment.
			w.refuse()
			w.waits = append(w.waits, snapWait{kind: waitNone, ref: r})
			w.next = segmentRef{}
			return nil
		}
		prev := ""
		if h.Prev != nil {
			prev = *h.Prev
		}
		c, err := e.verify(ctx, chain, r.device, s, r.seq, prev, raw)
		if err != nil {
			return err
		}
		switch c.verdict {
		case accept:
			w.counts = append(w.counts, c)
		case void:
		case wait:
			w.waits = append(w.waits, e.waitFor(head, h, r))
		default:
			w.refuse()
		}
		w.next = segmentRef{r.device, s, r.seq - 1, prev}
	}
	return nil
}

// waitFor says what the segment r with the header h waits for, which verify could not
// judge, in the order of §13.2.
func (e *Engine) waitFor(head *acl.Version, h *segment.Header, r segmentRef) snapWait {
	switch {
	case h.ACLVersion > head.ACL.Version:
		return snapWait{kind: waitACL, ref: r, n: h.ACLVersion}
	case h.Schema <= segment.SchemaVersion && e.keys[keyRef{r.scope, h.Epoch}] == nil:
		return snapWait{kind: waitKey, ref: r, n: h.Epoch}
	}
	return snapWait{kind: waitNone, ref: r}
}

// leadsToCutoff reports whether the stream of r, a position a snapshot names, may count:
// that of a device removed in head does only if it leads on to the exact segment at the
// cutoff (§13.2 rule 6). Otherwise its key holder could bring in another branch of the
// stream. wait says what is missing to know, and is nil if the answer is final.
func (e *Engine) leadsToCutoff(ctx context.Context, head *acl.Version, s db.Scope, r segmentRef) (leads bool, wait *snapWait, err error) {
	d := head.Device(r.device)
	if d == nil || d.Active() {
		return true, nil, nil
	}
	c, ok := d.Cutoff[s]
	if !ok || c.Hash == nil || c.Seq < r.seq {
		return false, nil, nil
	}
	at := segmentRef{r.device, s, c.Seq, *c.Hash}
	for at.seq > r.seq {
		raw, unread, err := e.coveredSegment(ctx, at)
		if err != nil {
			return false, nil, err
		}
		if raw == nil {
			return false, &snapWait{kind: waitFile, ref: at, unread: unread}, nil
		}
		prev, ok := prevOf(raw)
		if !ok {
			return false, nil, nil
		}
		at.seq, at.hash = at.seq-1, prev
	}
	return at == r, nil, nil
}

// withdrawn reports whether the earlier result known rests on a stream that does not
// count any more, as its device was removed since with another segment at its cutoff. If a
// file needed to tell is missing, it stays.
func (e *Engine) withdrawn(ctx context.Context, head *acl.Version, s db.Scope, h *segment.SnapshotHeader, known *completeness) (bool, error) {
	seen := map[string]bool{}
	for _, r := range known.changed {
		if seen[r.device] {
			continue
		}
		seen[r.device] = true
		leads, wait, err := e.leadsToCutoff(ctx, head, s, frontierRef(s, r.device, h))
		if err != nil {
			return false, err
		}
		if !leads && wait == nil {
			return true, nil
		}
	}
	return false, nil
}

// replayOwnSegments makes the check of checkComplete. read are the segments whose files
// it found.
func (e *Engine) replayOwnSegments(ctx context.Context, chain []*acl.Version, s db.Scope, b *base) (found *completeness, read map[segmentRef]bool, err error) {
	walks := map[string]*streamWalk{}
	for d := range b.hdr.Streams {
		r := frontierRef(s, d, b.hdr)
		walks[d] = &streamWalk{frontier: r, next: r}
	}
	read = map[segmentRef]bool{}
	s0, err := e.completeBelow(ctx, chain, s, b)
	if err != nil {
		return nil, nil, err
	}
	if s0 != nil {
		same, err := e.follows(ctx, chain, s, b, s0, walks, read)
		if err != nil {
			return nil, nil, err
		}
		if same {
			return &completeness{verdict: snapComplete}, read, nil
		}
	}
	t, err := replica.NewCompletion(ctx, s, b.state)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if cerr := t.Close(); cerr != nil && err == nil {
			found, read, err = nil, nil, cerr
		}
	}()
	found = &completeness{}
	for _, d := range slices.Sorted(maps.Keys(walks)) {
		w := walks[d]
		if err := e.walk(ctx, chain, s, w, 0, read); err != nil {
			return nil, nil, err
		}
		// Newest first, so that few segments are needed again: an older value that a newer
		// one replaces writes nothing.
		for _, c := range w.counts {
			changed, err := t.Add(changesOf(c))
			if err != nil {
				return nil, nil, fmt.Errorf("engine: segment %d of %s: %w", c.hdr.Seq, d, err)
			}
			if changed {
				found.changed = append(found.changed, segmentRef{d, s, c.hdr.Seq, c.hash})
			}
		}
		found.waits = append(found.waits, w.waits...)
		delete(walks, d) // with its changes
	}
	_, lacking, err := t.State()
	if err != nil {
		return nil, nil, err
	}
	switch {
	case lacking:
		found.verdict, found.gap = snapLacking, len(found.waits) > 0
	case len(found.waits) == 0:
		found.verdict, found.changed = snapComplete, nil
	default:
		found.changed = nil
	}
	return found, read, nil
}

// completeBelow returns a snapshot of scope s that is stored as complete under chain and
// that b covers, the newest one by its HLC, or nil. Only its completeness matters here, so
// neither its author nor its content is judged, and its file is not used for anything else.
// Only one file is read: this is a shorter way, and b is checked without it as well.
func (e *Engine) completeBelow(ctx context.Context, chain []*acl.Version, s db.Scope, b *base) (*base, error) {
	known, err := e.completeSnapshots(ctx, chain, s)
	if err != nil || len(known) == 0 {
		return nil, err
	}
	files, err := e.snapshotFiles(ctx, s)
	if err != nil {
		if unreadable(ctx, err) {
			return nil, nil
		}
		return nil, err
	}
	for _, f := range slices.Backward(files) {
		hash, ok := known[f.path]
		if !ok || hash == b.hash || f.en.HLC >= b.hdr.HLC {
			continue
		}
		raw, err := e.getLimited(ctx, f.path)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, nil // of the folder
		}
		if wire.Hash(raw) != hash {
			return nil, nil
		}
		s0, err := e.openSnapshot(ctx, s, raw)
		if err != nil || s0 == nil || !covers(b.hdr.Streams, s0.hdr.Streams) {
			return nil, err
		}
		return s0, nil
	}
	return nil, nil
}

// openSnapshot reads the snapshot raw of scope s without any check of its author, or
// returns nil if that is not possible.
func (e *Engine) openSnapshot(ctx context.Context, s db.Scope, raw []byte) (*base, error) {
	f, err := segment.Parse(raw)
	if err != nil {
		return nil, nil
	}
	h, err := f.SnapshotHeader()
	if err != nil || h.Scope != s || h.Schema > segment.SchemaVersion {
		return nil, nil
	}
	key, err := e.key(ctx, s, h.Epoch)
	if err != nil || key == nil {
		return nil, err
	}
	plain, err := f.Open(key, h.Nonce)
	if err != nil {
		return nil, nil
	}
	state, err := replica.DecodeSnapshot(ctx, e.DB, h.Schema, s, plain)
	if errors.Is(err, replica.ErrInvalidOp) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &base{hash: f.Hash(), hdr: h, state: state}, nil
}

// follows reports whether the complete snapshot s0 and the segments between the positions
// of s0 and b yield exactly the state of b. Then b is complete as well. The walks go on
// where it stops, so no file is read twice.
func (e *Engine) follows(ctx context.Context, chain []*acl.Version, s db.Scope, b, s0 *base, walks map[string]*streamWalk, read map[segmentRef]bool) (bool, error) {
	var changes []replica.Change
	for _, d := range slices.Sorted(maps.Keys(walks)) {
		w, from := walks[d], s0.hdr.Streams[d]
		if err := e.walk(ctx, chain, s, w, from.Seq, read); err != nil {
			return false, err
		}
		if len(w.waits) > 0 || w.refused || (from.Seq > 0 && w.next.hash != frontierHash(from)) {
			return false, nil
		}
		for _, c := range w.counts {
			changes = append(changes, changesOf(c)...)
		}
	}
	diff, err := replica.CompareReplay(ctx, s, b.state, s0.state, changes)
	return diff == nil && err == nil, err
}

// waitOver reports whether one of waits is over. A file is read only if its size or time
// changed since, and with a limit: whoever may write to the folder must not be able to
// slow every sync down with a large one.
func (e *Engine) waitOver(ctx context.Context, head *acl.Version, s db.Scope, waits []snapWait) (bool, error) {
	for i := range waits {
		w := &waits[i]
		switch w.kind {
		case waitKey:
			if k, err := e.key(ctx, s, w.n); err != nil || k != nil {
				return err == nil, err
			}
		case waitACL:
			if head.ACL.Version >= w.n {
				return true, nil
			}
		case waitFile:
			over, err := e.fileArrived(ctx, w)
			if err != nil || over {
				return over, err
			}
		}
	}
	return false, nil
}

// fileArrived reports whether the file w waits for can be read now.
func (e *Engine) fileArrived(ctx context.Context, w *snapWait) (bool, error) {
	stamp := ""
	if w.ref.device != e.self() {
		path := layout.SegmentPath(w.ref.device, w.ref.scope, w.ref.seq)
		files, err := e.list(ctx, path)
		if err != nil {
			if unreadable(ctx, err) {
				return false, nil
			}
			return false, err
		}
		for _, f := range files {
			if f.Path == path {
				stamp = fmt.Sprintf("%d %s", f.Size, f.ModTime)
			}
		}
		if stamp == "" || stamp == w.stamp {
			return false, nil
		}
	}
	raw, unread, err := e.coveredSegment(ctx, w.ref)
	if err != nil {
		return false, err
	}
	if !unread {
		w.stamp = stamp
	}
	return raw != nil, nil
}
