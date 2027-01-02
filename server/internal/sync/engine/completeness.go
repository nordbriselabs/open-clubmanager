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
// was found is kept in completerecord.go. Every start and every rebuild choose their base by it
// (completedstart.go, opensearch.go). Every rebuild from a base that is open then also compares
// the field clocks (rebuildloss.go), the one of settle.go only those of other devices. Nothing
// else uses it yet (#999, #686). The state of the
// device itself is checked in the same way (fillbelow.go).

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
	// at is the index in the chain of the ACL version a stored result was found under.
	at int
	// blocked is a missing file without which nobody can tell whether the stream of a
	// removed device that changed counts (leadsToCutoff): the snapshot is not used then. It
	// points to the one of openCheck.waits, which fileArrived keeps up to date.
	blocked *snapWait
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
	waitNone waitKind = iota // for nothing that is known
	waitFile                 // the file ref
	waitKey                  // the key of epoch n
	waitACL                  // the ACL version n

	// Nothing that can arrive while the app runs ends these.

	waitApp       // an update: this app version cannot read or apply the segment
	waitSignature // the device of the stream did not sign the file
	waitCutoff    // the position does not lead to the cutoff of the removed device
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
	head := chain[len(chain)-1]
	known, err := e.recallVerdict(ctx, chain, b.hash)
	if err != nil {
		return nil, err
	}
	if known != nil && known.final() && known.at == len(chain)-1 {
		delete(e.opens, b.hash)
		return known, nil
	}
	if o, ok := e.openResult(chain, b); ok {
		over, err := e.waitOver(ctx, head, s, o.waits)
		if err != nil {
			return nil, err
		}
		if !over {
			return o.found, nil
		}
	}
	if known != nil && known.final() {
		stands, wait, err := e.stillCounts(ctx, chain, s, b.hdr, known)
		if err != nil {
			return nil, err
		}
		if stands && wait == nil {
			// Not read again on the next call.
			delete(e.opens, b.hash)
			return known, e.storeVerdict(ctx, head, s, b, known)
		}
		if stands && known.verdict == snapLacking {
			waits := []snapWait{*wait}
			known.blocked = &waits[0]
			e.keepOpen(b.hash, openCheck{head: head.Hash(), found: known, waits: waits})
			return known, nil
		}
	}
	found, run, err := e.replayOwnSegments(ctx, chain, s, b)
	if err != nil {
		return nil, err
	}
	if known != nil && !found.final() {
		// What an earlier check found stays true, also if its file is gone now, unless the
		// stream does not count any more. Without the file the snapshot is not used
		// (completedState).
		for _, r := range known.changed {
			if run.read[r] || run.off[r.device] {
				continue
			}
			found.verdict, found.gap = snapLacking, true
			found.changed = append(found.changed, r)
			if at, ok := run.untied[r.device]; ok {
				if i := slices.IndexFunc(found.waits, func(w snapWait) bool { return w.ref == at }); i >= 0 {
					found.blocked = &found.waits[i]
				}
			}
		}
	}
	if !slices.ContainsFunc(found.waits, func(w snapWait) bool { return w.unread }) {
		if err := e.storeVerdict(ctx, head, s, b, found); err != nil {
			return nil, err
		}
	}
	delete(e.opens, b.hash)
	if !found.final() {
		e.keepOpen(b.hash, openCheck{head: head.Hash(), found: found, waits: found.waits})
	}
	return found, nil
}

// openCheck is a result of checkComplete that may change once one of waits is over, with
// the ACL head it was found under. It is kept in memory only.
type openCheck struct {
	head  string
	found *completeness
	waits []snapWait
}

func (e *Engine) keepOpen(hash string, o openCheck) {
	if e.opens == nil {
		e.opens = map[string]openCheck{}
	}
	e.opens[hash] = o
}

// openResult returns what is kept in memory about b, if it still holds under chain: later
// ACL versions change nothing but for a stream of b whose device they remove.
func (e *Engine) openResult(chain []*acl.Version, b *base) (openCheck, bool) {
	o, ok := e.opens[b.hash]
	if !ok {
		return o, false
	}
	at := slices.IndexFunc(chain, func(v *acl.Version) bool { return v.Hash() == o.head })
	removed := false
	for d, fr := range b.hdr.Streams {
		removed = removed || (fr.Seq > 0 && at >= 0 && removedSince(chain, at, d))
	}
	if at < 0 || removed {
		delete(e.opens, b.hash)
		return o, false
	}
	o.head = chain[len(chain)-1].Hash()
	e.opens[b.hash] = o
	return o, true
}

// removedSince reports whether device was removed by a version of chain after the one at
// index at. Its cutoffs never change after that.
func removedSince(chain []*acl.Version, at int, device string) bool {
	now, then := chain[len(chain)-1].Device(device), chain[at].Device(device)
	return now != nil && !now.Active() && (then == nil || then.Active())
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

// countingSegment reads the segment r, which was found to count before. It returns nil if
// it is gone or does not count, or if its file is there and cannot be read or judged now
// (unread).
func (e *Engine) countingSegment(ctx context.Context, chain []*acl.Version, s db.Scope, r segmentRef) (c *checked, unread bool, err error) {
	raw, unread, err := e.coveredSegment(ctx, r)
	if err != nil || raw == nil {
		return nil, unread, err
	}
	prev, _ := prevOf(raw)
	if c, err = e.verify(ctx, chain, r.device, s, r.seq, prev, raw); err != nil {
		return nil, false, err
	}
	if c.verdict != accept {
		return nil, c.verdict == wait, nil
	}
	return c, false, nil
}

// completedState returns the state of the snapshot b after checkComplete found c: for a
// snapshot that lacks changes its own with these, and the segments they come from. If one
// of them is gone, cannot be read or does not count now, it returns that one and no state,
// and the snapshot must not be used. So it is without a file that leads from a removed
// device's stream to its cutoff. unread tells a file that is there from one that is gone.
func (e *Engine) completedState(ctx context.Context, chain []*acl.Version, s db.Scope, b *base, c *completeness) (*replica.Snapshot, []*checked, *snapWait, error) {
	if c.verdict != snapLacking {
		return b.state, nil, nil, nil
	}
	if c.blocked != nil {
		return nil, nil, c.blocked, nil
	}
	var added []*checked
	for _, r := range c.changed {
		seg, unread, err := e.countingSegment(ctx, chain, s, r)
		if err != nil {
			return nil, nil, nil, err
		}
		if seg == nil {
			return nil, nil, &snapWait{kind: waitFile, ref: r, unread: unread}, nil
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
	counts []countedSegment
	waits  []snapWait
	// refused: an invalid segment was met. The stream ends before it (§13.2), so
	// nothing above it counts.
	refused bool
	// stop is the last segment that need not be read, and applied and voids are those
	// above it that are only passed on the way down, as this device applied them or
	// recorded them as void (unappliedStreams).
	stop    uint64
	applied map[uint64]bool
	voids   []voidRun
	// invalid are segments remembered as invalid (rememberedInvalid). Nothing above one
	// counts while it cannot be read or judged.
	invalid []uint64
}

// pass moves w over the next segments if they need not be read, as their record tells
// what comes before them.
func (w *streamWalk) pass() bool {
	for _, r := range w.voids {
		if r.last == w.next.seq && r.hash == w.next.hash {
			w.next.seq, w.next.hash = r.first-1, r.prev
			return true
		}
	}
	return false
}

// countedSegment is a segment that counts. checked is nil if its changes are not kept in
// memory (maxKeptBytes).
type countedSegment struct {
	ref     segmentRef
	size    int
	clock   string // its first HLC
	checked *checked
}

// maxKeptBytes bounds the changes one check keeps in memory until it knows that nothing
// below them is invalid, by their uncompressed size: a file may be compressed to a small
// fraction of it. Parsed they take a few times as much. Beyond it a segment is read a
// second time when it is applied, so the size of a scope costs time and never the result.
const maxKeptBytes = 32 << 20

// snapReplay is what one check of a snapshot learns about the folder.
type snapReplay struct {
	// read are the segments whose files were found.
	read map[segmentRef]bool
	// off are the removed devices whose streams do not count, and untied the file that is
	// missing to tell, by device (leadsToCutoff).
	off    map[string]bool
	untied map[string]segmentRef
	// clocks are the first HLCs of the segments that changed something.
	clocks map[segmentRef]string
	// voids are the void segments read, by device.
	voids map[string][]voidSegment
	// invalid are the seqs of the invalid segments read, by device.
	invalid map[string][]uint64
	// kept is the uncompressed size of the changes in memory, and limit its bound.
	kept, limit int
}

// drop forgets what w read so far.
func (r *snapReplay) drop(w *streamWalk) {
	for _, c := range w.counts {
		if c.checked != nil {
			r.kept -= c.size
		}
	}
	w.counts = nil
}

// refuse drops what was read so far, as an invalid segment lies below it.
func (r *snapReplay) refuse(w *streamWalk) {
	r.drop(w)
	w.waits, w.refused = nil, true
}

// walk reads the segments of w down to the one after stop.
func (e *Engine) walk(ctx context.Context, chain []*acl.Version, s db.Scope, w *streamWalk, stop uint64, run *snapReplay) error {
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
				// Nothing of it counts. But the position may be made up, and then the
				// snapshot may lack what the real stream holds: it is never complete.
				w.refused, run.off[w.frontier.device] = true, true
				w.waits = append(w.waits, snapWait{kind: waitCutoff, ref: w.frontier})
				return nil
			}
			run.untied[w.frontier.device] = wait.ref
			w.waits = append(w.waits, *wait)
			return nil
		}
	}
	for w.next.seq > stop {
		if w.pass() {
			continue
		}
		r := w.next
		raw, unread, err := e.coveredSegment(ctx, r)
		if err != nil {
			return err
		}
		if raw == nil {
			// No hash leads further down.
			if slices.ContainsFunc(w.invalid, func(seq uint64) bool { return seq <= r.seq }) {
				run.refuse(w)
			}
			w.waits = append(w.waits, snapWait{kind: waitFile, ref: r, unread: unread})
			w.next = segmentRef{}
			return nil
		}
		run.read[r] = true
		if w.applied[r.seq] {
			prev, _ := prevOf(raw)
			w.next = segmentRef{r.device, s, r.seq - 1, prev}
			continue
		}
		// Only the author of the snapshot vouches for this file, and not the device of the
		// stream. So it does not show where that stream ends, and the snapshot stays open.
		// Otherwise its author could have it stored as complete whatever it leaves out.
		foreign := func() {
			run.refuse(w)
			w.waits = append(w.waits, snapWait{kind: waitSignature, ref: r})
			w.next = segmentRef{}
		}
		f, err := segment.Parse(raw)
		var h *segment.Header
		if err == nil {
			h, err = f.SegmentHeader()
		}
		if err != nil {
			foreign()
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
			seg := countedSegment{ref: r, size: c.plainSize, clock: h.HLCMin}
			if run.kept+seg.size <= run.limit {
				seg.checked = c
				run.kept += seg.size
			}
			w.counts = append(w.counts, seg)
		case void:
			run.voids[r.device] = append(run.voids[r.device], c.voidSegment())
		case wait:
			if slices.Contains(w.invalid, r.seq) {
				run.refuse(w)
			}
			w.waits = append(w.waits, e.waitFor(head, h, r))
		default:
			if !c.signed {
				foreign()
				return nil
			}
			run.refuse(w)
			run.invalid[r.device] = append(run.invalid[r.device], r.seq)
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
	case h.Schema > segment.SchemaVersion:
		return snapWait{kind: waitApp, ref: r}
	case e.keys[keyRef{r.scope, h.Epoch}] == nil:
		return snapWait{kind: waitKey, ref: r, n: h.Epoch}
	}
	// All else that verify lets wait is a change this app version does not support.
	return snapWait{kind: waitApp, ref: r}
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

// stillCounts reports whether every stream the earlier result known rests on still counts:
// a device removed since may have another segment at its cutoff. For a complete snapshot
// these are all it names, as the one that leads to the cutoff may hold what it lacks; for
// one that lacks changes, those with the changes. wait says what is missing to know.
// Streams of devices removed before were judged then.
func (e *Engine) stillCounts(ctx context.Context, chain []*acl.Version, s db.Scope, h *segment.SnapshotHeader, known *completeness) (stands bool, wait *snapWait, err error) {
	devices := map[string]bool{}
	for _, r := range known.changed {
		devices[r.device] = true
	}
	if known.verdict == snapComplete {
		for d, fr := range h.Streams {
			devices[d] = fr.Seq > 0
		}
	}
	for _, d := range slices.Sorted(maps.Keys(devices)) {
		if !devices[d] || !removedSince(chain, known.at, d) {
			continue
		}
		leads, w, err := e.leadsToCutoff(ctx, chain[len(chain)-1], s, frontierRef(s, d, h))
		if err != nil {
			return false, nil, err
		}
		if w != nil {
			wait = w
		} else if !leads {
			return false, nil, nil
		}
	}
	return true, wait, nil
}

func (e *Engine) newReplay() *snapReplay {
	run := &snapReplay{read: map[segmentRef]bool{}, off: map[string]bool{}, untied: map[string]segmentRef{}, clocks: map[segmentRef]string{},
		voids: map[string][]voidSegment{}, invalid: map[string][]uint64{}, limit: maxKeptBytes}
	if e.keepBytes > 0 {
		run.limit = e.keepBytes
	}
	return run
}

// replayOwnSegments makes the check of checkComplete.
func (e *Engine) replayOwnSegments(ctx context.Context, chain []*acl.Version, s db.Scope, b *base) (*completeness, *snapReplay, error) {
	walks := map[string]*streamWalk{}
	for d := range b.hdr.Streams {
		r := frontierRef(s, d, b.hdr)
		walks[d] = &streamWalk{frontier: r, next: r}
	}
	// A rebuild must not bring back what fillBelow leaves out.
	if err := e.rememberedInvalid(ctx, chain, s, walks); err != nil {
		return nil, nil, err
	}
	run := e.newReplay()
	s0, err := e.completeBelow(ctx, chain, s, b)
	if err != nil {
		return nil, nil, err
	}
	if s0 != nil {
		same, err := e.follows(ctx, chain, s, b, s0, walks, run)
		if err != nil {
			return nil, nil, err
		}
		if same {
			return &completeness{verdict: snapComplete}, run, nil
		}
	}
	found, err := e.replayWalks(ctx, chain, s, b.state, walks, run)
	return found, run, err
}

// replayWalks follows the streams walks down and applies what counts to state, in memory.
func (e *Engine) replayWalks(ctx context.Context, chain []*acl.Version, s db.Scope, state *replica.Snapshot, walks map[string]*streamWalk, run *snapReplay) (found *completeness, err error) {
	t, err := replica.NewCompletion(ctx, s, state)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := t.Close(); cerr != nil && err == nil {
			found, err = nil, cerr
		}
	}()
	found = &completeness{}
	for _, d := range slices.Sorted(maps.Keys(walks)) {
		w := walks[d]
		if err := e.walk(ctx, chain, s, w, w.stop, run); err != nil {
			return nil, err
		}
		// Newest first, so that few segments are needed again: an older value that a newer
		// one replaces writes nothing.
		for _, c := range w.counts {
			changed, missing, err := e.addCounted(ctx, chain, s, t, c)
			if err != nil {
				return nil, err
			}
			if missing != nil {
				delete(run.read, c.ref)
				w.waits = append(w.waits, *missing)
			}
			if changed {
				found.changed = append(found.changed, c.ref)
				run.clocks[c.ref] = c.clock
			}
		}
		found.waits = append(found.waits, w.waits...)
		run.drop(w)
	}
	_, lacking, err := t.State()
	if err != nil {
		return nil, err
	}
	switch {
	case lacking:
		found.verdict, found.gap = snapLacking, len(found.waits) > 0
	case len(found.waits) == 0:
		found.verdict, found.changed = snapComplete, nil
	default:
		found.changed = nil
	}
	return found, nil
}

// addCounted applies the changes of c to t and reports whether they changed something. If
// they have to be read again and the file went meanwhile, missing says so.
func (e *Engine) addCounted(ctx context.Context, chain []*acl.Version, s db.Scope, t *replica.Completion, c countedSegment) (changed bool, missing *snapWait, err error) {
	seg := c.checked
	if seg == nil {
		var unread bool
		if seg, unread, err = e.countingSegment(ctx, chain, s, c.ref); err != nil {
			return false, nil, err
		}
		if seg == nil {
			return false, &snapWait{kind: waitFile, ref: c.ref, unread: unread}, nil
		}
	}
	if changed, err = t.Add(changesOf(seg)); err != nil {
		return false, nil, fmt.Errorf("engine: segment %d of %s: %w", c.ref.seq, c.ref.device, err)
	}
	return changed, nil, nil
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
		verdict, err := e.recallVerdict(ctx, chain, hash)
		if err != nil || verdict == nil || verdict.verdict != snapComplete {
			return nil, err
		}
		if stands, wait, err := e.stillCounts(ctx, chain, s, s0.hdr, verdict); err != nil || !stands || wait != nil {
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
// where it stops, so no file is read again but for those beyond maxKeptBytes.
func (e *Engine) follows(ctx context.Context, chain []*acl.Version, s db.Scope, b, s0 *base, walks map[string]*streamWalk, run *snapReplay) (same bool, err error) {
	devices := slices.Sorted(maps.Keys(walks))
	for _, d := range devices {
		w, from := walks[d], s0.hdr.Streams[d]
		if err := e.walk(ctx, chain, s, w, from.Seq, run); err != nil {
			return false, err
		}
		if len(w.waits) > 0 || w.refused || (from.Seq > 0 && w.next.hash != frontierHash(from)) {
			return false, nil
		}
	}
	t, err := replica.NewCompletion(ctx, s, s0.state)
	if err != nil {
		return false, err
	}
	defer func() {
		if cerr := t.Close(); cerr != nil && err == nil {
			same, err = false, cerr
		}
	}()
	for _, d := range devices {
		for _, c := range walks[d].counts {
			if _, missing, err := e.addCounted(ctx, chain, s, t, c); err != nil || missing != nil {
				return false, err
			}
		}
	}
	return t.Yields(b.state)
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
	path, stamp := layout.SegmentPath(w.ref.device, w.ref.scope, w.ref.seq), ""
	// One of this device may come back as a file that waits for upload.
	var queued bool
	if err := e.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_uploads WHERE path = ?)`, path).Scan(&queued); err != nil {
		return false, err
	}
	if !queued {
		files, err := e.list(ctx, path)
		if err != nil {
			if unreadable(ctx, err) {
				w.unread = true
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
			w.unread = false
			return false, nil
		}
	}
	raw, unread, err := e.coveredSegment(ctx, w.ref)
	if err != nil {
		return false, err
	}
	w.unread = unread
	if !unread {
		w.stamp = stamp
	}
	return raw != nil, nil
}
