package engine

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// When the root key decides an ACL fork for another branch than the one this
// device had accepted (§8.3), data applied under the branch it left may come
// from devices without the right to write it. This file checks what was
// applied again under the selected chain; revalidate then rebuilds the scopes
// concerned as after a revocation (§17.4).
//
// The check is due while sync_acl_branches holds a version with recheck
// 'due' (set in the transaction that leaves the branch, by migration 45 for
// a branch left before, and by a restore). It turns 'done' in the
// transaction that finds nothing to rebuild or that rebuilds everything
// found, so a crash or a failed rebuild repeats the check.

// StartScopeUnread is the reason of a scope kept pending because this device
// may not read it under the selected chain, so its data cannot be checked.
// It is rebuilt should the device be allowed to read it again.
const StartScopeUnread = "scope_not_readable"

// lostBranches describes the ACL versions this device knows outside its
// chain.
type lostBranches struct {
	// from is the lowest version number among them, 0 when there are none. A
	// segment or snapshot naming a lower version cannot stem from a lost
	// branch.
	from uint64
	// due are the hashes of the versions this device had accepted and left
	// whose data has not been checked.
	due []string
	// left is set when this device had accepted any of them.
	left bool
	// state is branchState from just before they were read.
	state string
}

// branchState describes all versions in sync_acl_branches and their recheck. Another
// action of the device may store one, or leave a branch, while a sync checks bases
// (club.saveBranches). What was found without that must not end a check
// (settleBases, loadBase).
func branchState(ctx context.Context, q rowQuerier) (string, error) {
	var out string
	err := q.QueryRowContext(ctx, `SELECT COALESCE(group_concat(hash || ' ' || COALESCE(recheck, '')), '') FROM (SELECT hash, recheck FROM sync_acl_branches ORDER BY hash)`).Scan(&out)
	return out, err
}

func (e *Engine) lostBranches(ctx context.Context, chain []*acl.Version) (lostBranches, error) {
	var out lostBranches
	// First: a version stored in between counts as not known.
	state, err := branchState(ctx, e.DB)
	if err != nil {
		return out, err
	}
	out.state = state
	in := map[string]bool{}
	for _, v := range chain {
		in[v.Hash()] = true
	}
	rows, err := e.DB.QueryContext(ctx, `SELECT version, hash, COALESCE(recheck, '') FROM sync_acl_branches ORDER BY version, hash`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var version uint64
		var hash, recheck string
		if err := rows.Scan(&version, &hash, &recheck); err != nil {
			return out, err
		}
		if in[hash] {
			continue
		}
		if out.from == 0 {
			out.from = version
		}
		out.left = out.left || recheck != ""
		if recheck == "due" {
			out.due = append(out.due, hash)
		}
	}
	return out, rows.Err()
}

// segmentRef names one segment by its position and complete-file hash.
type segmentRef struct {
	device string
	scope  db.Scope
	seq    uint64
	hash   string
}

// segmentCheck is the result of checking a segment under one ACL head.
type segmentCheck struct {
	// valid: the segment passes §13.2 on its own (all rules but the cutoffs).
	valid bool
	// void: it is not valid, but without authority only: the stream goes on
	// behind it (voids.go); cause says why.
	void  bool
	cause voidCause
	// badValue: it is invalid for a value its table refuses (rule 9).
	badValue bool
	// later: it names an ACL version beyond the head. It does not count now, but
	// whether it is valid is not known.
	later bool
	// prev is the hash its header names for the segment before it, or "".
	prev string
	// clockEpoch of the scope in the ACL version it names, and that version, when
	// valid.
	clockEpoch uint64
	named      namedVersion
}

// refused reports whether the segment is invalid for good under the head.
func (c *segmentCheck) refused() bool { return !c.valid && !c.void && !c.later }

// checkSegment verifies the segment r under chain. It returns false when
// that is not possible now: the file is missing, is another one, or its key
// has not arrived. The hash fixes the bytes, so any other result is final for
// the head and kept in e.checked.
func (e *Engine) checkSegment(ctx context.Context, chain []*acl.Version, r segmentRef) (segmentCheck, bool, error) {
	head := chain[len(chain)-1]
	if e.checked == nil || e.checkedHead != head.Sum {
		e.checked, e.checkedHead = map[segmentRef]segmentCheck{}, head.Sum
	}
	// Also when it comes from the cache: it may not be recorded yet.
	note := func(c segmentCheck) {
		switch {
		case c.void:
			e.noteFind(r.device, r.scope, r.seq, findVoid)
		case c.refused():
			e.noteFind(r.device, r.scope, r.seq, findInvalid)
		}
	}
	if c, ok := e.checked[r]; ok {
		note(c)
		return c, true, nil
	}
	raw, err := e.segmentFile(ctx, r)
	switch {
	case err != nil && ctx.Err() != nil:
		return segmentCheck{}, false, ctx.Err()
	case err != nil || wire.Hash(raw) != r.hash:
		e.readFailed = e.readFailed || (err != nil && !errors.Is(err, transport.ErrNotExist))
		return segmentCheck{}, false, nil
	}
	var res segmentCheck
	if f, err := segment.Parse(raw); err == nil {
		if h, err := f.SegmentHeader(); err == nil {
			if h.Prev != nil {
				res.prev = *h.Prev
			}
			// A version beyond the selected chain was accepted on a lost
			// branch only; verify would wait for it.
			res.later = h.ACLVersion > head.ACL.Version
			if !res.later && (r.seq == 1) == (h.Prev == nil) {
				c, err := e.verify(ctx, chain, r.device, r.scope, r.seq, res.prev, raw)
				if err != nil {
					return segmentCheck{}, false, err
				}
				if c.verdict == wait {
					return segmentCheck{}, false, nil
				}
				res.valid, res.badValue, res.clockEpoch = c.verdict == accept, c.badValue, c.clockEpoch
				res.void, res.cause = c.verdict == void, c.cause
				if res.valid {
					res.named = namedVersion{h.ACLVersion, slices.ContainsFunc(c.ops, func(o op.Op) bool { return o.Purge != nil })}
				}
			}
		}
	}
	e.checked[r] = res
	note(res)
	return res, true, nil
}

// segmentFile returns the file at the place of segment r. One of this device's
// own may still wait for its upload.
func (e *Engine) segmentFile(ctx context.Context, r segmentRef) ([]byte, error) {
	path := layout.SegmentPath(r.device, r.scope, r.seq)
	if r.device == e.self() {
		var raw []byte
		err := e.DB.QueryRowContext(ctx, `SELECT data FROM sync_uploads WHERE path = ?`, path).Scan(&raw)
		if err == nil || !errors.Is(err, sql.ErrNoRows) {
			return raw, err
		}
	}
	return e.Tr.GetLimited(ctx, path, segment.MaxFile)
}

// streamCheck is the result of checking a stream prefix.
type streamCheck struct {
	// known: every segment of the prefix could be checked.
	known bool
	// invalid is the lowest seq found invalid, or 0: the stream ends before it.
	// Void segments are not invalid.
	invalid uint64
	// badValue: the segment at invalid fails for a value only.
	badValue bool
	// refused are the invalid segments read, without those that only name an ACL
	// version beyond the head (segmentCheck.later).
	refused []uint64
	// passed are the segments read that count or are void, also above invalid.
	// One in neither list cannot be judged under the head.
	passed []uint64
	// counts is the last segment before invalid that counts, as far as known:
	// below the last one read it is not certain.
	counts target
	// voids are the void segments before invalid, in descending order.
	voids []voidSegment
	// allVoids are all void segments read, also those above invalid.
	allVoids []voidSegment
	// named are the ACL versions the valid segments read name, each with the
	// lowest seq that does.
	named map[namedVersion]uint64
	// stale holds, for the valid segments applied with another clock epoch than
	// the selected chain gives them (§12), the right one by seq.
	stale map[uint64]uint64
}

// checkStream checks the segments of device d's stream of scope s from the
// one at seq with hash back to the one after stop, following the hash chain.
// applied holds the clock epochs the segments were applied with, by seq, or
// is nil.
func (e *Engine) checkStream(ctx context.Context, chain []*acl.Version, s db.Scope, d string, seq uint64, hash string, stop uint64, applied map[uint64]uint64) (streamCheck, error) {
	out := streamCheck{counts: target{seq: seq, hash: hash}, named: map[namedVersion]uint64{}, stale: map[uint64]uint64{}}
	for ; seq > stop; seq-- {
		c, ok, err := e.checkSegment(ctx, chain, segmentRef{d, s, seq, hash})
		if err != nil || !ok {
			return out, err
		}
		before := target{seq: seq - 1, hash: c.prev}
		if c.valid || c.void {
			out.passed = append(out.passed, seq)
		}
		switch {
		case c.valid:
			out.named[c.named] = seq // the stream is read downwards
			if ce, ok := applied[seq]; ok && ce != c.clockEpoch {
				out.stale[seq] = c.clockEpoch
			}
		case c.void:
			v := voidSegment{seq: seq, prev: c.prev, hash: hash, cause: c.cause}
			out.voids, out.allVoids = append(out.voids, v), append(out.allVoids, v)
			if out.counts.seq == seq {
				out.counts = before
			}
		default:
			out.invalid, out.badValue, out.counts, out.voids = seq, c.badValue, before, nil
			if c.refused() {
				out.refused = append(out.refused, seq)
			}
		}
		hash = c.prev
	}
	out.known = true
	return out, nil
}

// branchSnapshot checks whether the state of snapshot b may rest on segments
// that do not count under chain (§8.3, ADR 0010 section 4).
//
// If b names an ACL version at or after a fork this device knows, it may have
// been derived on a branch the root key decided against, since its header
// names the version by number only. It is then invalid when a segment it
// covers is refused under chain or it holds a clock epoch its version does not
// have. When a covered segment cannot be checked, the snapshot counts only as
// far as this device verified the stream itself (verifiedPosition); otherwise
// the result is snapUnchecked.
//
// On every device, a snapshot with a frontier at a void segment is invalid,
// and one that covers a void segment needs a replay that yields its state
// (proveSnapshot), unless this device wrote it from a settled state
// (settledState). What is void is known from the records and from the files
// read (coveredVoids). The same holds for a snapshot that may lack the changes
// of a segment that counts, because it did not on a lost branch (mayOmit), and for
// one that may hold what a device made up that could write snapshots only on a lost
// branch (mayHoldForged).
//
// Other rules apply to a snapshot that shall be the base of such a replay
// (snapUse). For one that is used, b.accepted says why.
//
// Void and invalid segments it finds below this device's own base are recorded
// (rememberBaseFinds).
func (e *Engine) branchSnapshot(ctx context.Context, chain []*acl.Version, b *base, use snapUse) (snapIssue, error) {
	issue, err := e.judgeSnapshot(ctx, chain, b, use)
	if err != nil {
		return snapInvalid, err
	}
	if err := e.rememberBaseFinds(ctx, chain, b.hdr.Scope); err != nil {
		return snapInvalid, err
	}
	return issue, nil
}

// judgeSnapshot makes the checks of branchSnapshot.
func (e *Engine) judgeSnapshot(ctx context.Context, chain []*acl.Version, b *base, use snapUse) (snapIssue, error) {
	lost, err := e.lostBranches(ctx, chain)
	if err != nil {
		return snapInvalid, err
	}
	h := b.hdr
	b.branches = lost.state
	forked := lost.from != 0 && h.ACLVersion >= lost.from
	if forked && beyondClockEpoch(b.state, versionAt(chain, h.ACLVersion).ClockEpochs[h.Scope]) {
		return snapInvalid, nil
	}
	cv, err := e.coveredVoids(ctx, chain, h, forked || use.s0 || use.own != nil)
	if err != nil || cv.invalid {
		return snapInvalid, err
	}
	// Only as S0: a rebuild may still use the base (withOwnBase).
	if covers, err := e.coversInvalid(ctx, h, b.hash, cv); err != nil || (covers && use.own != nil) {
		return snapInvalid, err
	}
	var omits map[string]uint64
	if forked {
		if omits, err = e.mayOmit(ctx, chain, h, cv); err != nil {
			return snapInvalid, err
		}
	}
	forged, err := e.mayHoldForged(ctx, chain, lost.from, h)
	if err != nil {
		return snapInvalid, err
	}
	b.accepted, b.assumed, b.rests = baseAccepted, assumedOf(h.Streams), h.ACLVersion
	doubt, err := e.onlyDueBaseVouches(ctx, chain, lost, h, cv.unread)
	if err != nil {
		return snapInvalid, err
	}
	if doubt {
		// The device's state holds what its own base does. A rebuild from it that
		// something else asks for, like a revocation, changes nothing about that: the
		// base is used if no other one is left, and stays due.
		own, err := e.ownBase(ctx, h.Scope)
		if err != nil {
			return snapInvalid, err
		}
		if !use.rebuild || own.hash != b.hash {
			return snapUnchecked, nil
		}
		b.stillDue = true
	}
	switch {
	case use.s0:
		if forged != 0 || len(omits) > 0 || len(cv.lowest) > 0 || len(cv.unread) > 0 {
			return snapUnchecked, nil
		}
		return snapOK, nil
	case use.own != nil:
		if b.rests = use.own.rests; !restsBefore(b.rests, forged) {
			return snapUnchecked, nil
		}
		if len(omits) > 0 && ((use.own.accepted != baseProven && use.own.accepted != baseOwn) || !use.own.assumed.vouches(omits)) {
			return snapUnchecked, nil
		}
		if len(cv.lowest) > 0 && (use.own.accepted != baseProven || !use.own.assumed.vouches(cv.lowest)) {
			return snapUnchecked, nil
		}
		return snapOK, nil
	}
	var covered assumed
	var rests uint64
	mine := b.settled != nil
	if mine {
		covered, rests = b.settled.assumed, b.settled.rests
	} else if h.DeviceID == e.self() {
		if covered, rests, mine, err = e.wroteSettled(ctx, h.Scope, b.hash); err != nil {
			return snapInvalid, err
		}
	}
	if mine && covered.vouches(cv.lowest) && covered.vouches(omits) && restsBefore(rests, forged) {
		b.accepted, b.assumed, b.rests = baseOwn, covered, rests
		return snapOK, nil
	}
	for _, d := range cv.unread {
		if _, void := cv.lowest[d]; void {
			continue // its own position proves nothing for what is void
		}
		if ok, err := e.verifiedPosition(ctx, chain, lost, h.Scope, d, h.Streams[d]); err != nil {
			return snapInvalid, err
		} else if !ok {
			return snapUnchecked, nil
		}
	}
	if len(cv.lowest) == 0 && len(omits) == 0 && forged == 0 {
		return snapOK, nil
	}
	p, err := e.proveSnapshot(ctx, chain, b)
	if err != nil {
		return snapInvalid, err
	}
	if p.issue == snapUnchecked && use.rebuild && len(omits) == 0 {
		// This device passed the base itself (snapUse.rebuild): since it last left
		// a branch, or it never left one, or none it knows makes a difference.
		// A restore forgets accepted, so only the last two are certain then.
		if own, err := e.ownBase(ctx, h.Scope); err != nil {
			return snapInvalid, err
		} else if own != nil && own.hash == b.hash && own.accepted != baseUnproven && (own.accepted != "" || !forked || !lost.left) {
			b.accepted, b.assumed, b.rests, b.lastResort = cmp.Or(own.accepted, baseAccepted), own.assumed, own.rests, true
			return snapOK, nil
		}
	}
	b.accepted, b.assumed, b.rests = baseProven, p.assumed, p.rests
	return p.issue, nil
}

// onlyDueBaseVouches reports whether a stream of unread, which the snapshot with
// header h covers but which cannot be read in full, may hold a segment that does
// not count (mayHoldVoid), and nothing but the scope's base speaks against it,
// which is due to be checked itself (baserecheck.go). Positions in the streams that
// base covers build on it, also those far behind it; if it is not known what it
// covers, that goes for all. The own stream is no such stream: its position is
// never taken from a base.
//
// It also reports whether the snapshot covers a segment of such a stream, the own
// one included, that was found invalid below that base (sync_base_invalid). The
// record names the base, but the segment is as invalid below any other snapshot whose
// frontier leads to it by the same hash chain. While the stream cannot be read it is
// not known whether that is so. A snapshot from before the first known fork has no
// stream in unread (coveredVoids reads only what its frontiers name), so this says
// nothing about it.
func (e *Engine) onlyDueBaseVouches(ctx context.Context, chain []*acl.Version, lost lostBranches, h *segment.SnapshotHeader, unread []string) (bool, error) {
	if len(unread) == 0 {
		return false, nil
	}
	own, err := e.ownBase(ctx, h.Scope)
	if err != nil || own == nil || !own.due {
		return false, err
	}
	invalid, err := e.baseInvalid(ctx, h.Scope, own.hash)
	if err != nil {
		return false, err
	}
	for _, d := range unread {
		if slices.ContainsFunc(invalid[d], func(seq uint64) bool { return seq <= h.Streams[d].Seq }) {
			return true, nil
		}
	}
	doubted, err := e.mayHoldVoid(ctx, chain, lost.from, h, unread)
	if err != nil {
		return false, err
	}
	for _, d := range doubted {
		if d == e.self() {
			continue
		}
		if own.assumed == nil || own.assumed[d] > 0 {
			return true, nil
		}
		// An own snapshot may rest on an earlier base than the present one.
		if ok, err := e.verifiedPosition(ctx, chain, lost, h.Scope, d, h.Streams[d]); err != nil || !ok {
			return true, err
		}
	}
	return false, nil
}

// voidCover is what is known about the segments a snapshot covers.
type voidCover struct {
	// invalid: a frontier names a void segment, or a covered one is refused.
	invalid bool
	// lowest is the seq of the lowest void segment known, by device.
	lowest map[string]uint64
	// unread are the devices whose segments should all be read, but could not.
	unread []string
	// named are the ACL versions the valid segments of each stream read in full
	// name (streamCheck.named).
	named map[string]map[namedVersion]uint64
}

func (c *voidCover) add(d string, seq uint64) {
	if low, ok := c.lowest[d]; !ok || seq < low {
		c.lowest[d] = seq
	}
}

// coveredVoids looks for void segments among those the snapshot header h
// covers: with all set in all of their files, otherwise in the one at each
// frontier. For a stream not read in full the records count too.
func (e *Engine) coveredVoids(ctx context.Context, chain []*acl.Version, h *segment.SnapshotHeader, all bool) (voidCover, error) {
	out := voidCover{lowest: map[string]uint64{}, named: map[string]map[namedVersion]uint64{}}
	runs, err := voidRuns(ctx, e.DB, h.Scope)
	if err != nil {
		return out, err
	}
	for d, fr := range h.Streams {
		if fr.Seq == 0 {
			continue
		}
		if all {
			c, err := e.checkStream(ctx, chain, h.Scope, d, fr.Seq, frontierHash(fr), 0, nil)
			if err != nil {
				return out, err
			}
			if c.invalid > 0 || (len(c.voids) > 0 && c.voids[0].seq == fr.Seq) {
				out.invalid = true
				return out, nil
			}
			for _, v := range c.voids {
				out.add(d, v.seq)
			}
			if c.known {
				out.named[d] = c.named
				continue
			}
			out.unread = append(out.unread, d)
		} else {
			c, ok, err := e.checkSegment(ctx, chain, segmentRef{d, h.Scope, fr.Seq, frontierHash(fr)})
			if err != nil {
				return out, err
			}
			out.invalid = out.invalid || (ok && c.void)
		}
		for _, r := range runs {
			switch {
			case r.device != d:
			case r.holds(fr.Seq):
				out.invalid = true
			case r.last < fr.Seq:
				out.add(d, r.first)
			}
		}
	}
	return out, nil
}

// proof is the result of proveSnapshot for one snapshot.
type proof struct {
	issue snapIssue
	// state is the proofState the result holds for, or "" if it is final under
	// the ACL head.
	state string
	// assumed and rests are what the proof itself rests on (ReplayResult).
	assumed assumed
	rests   uint64
}

// knownBranches names all versions in sync_acl_branches. The verdict on a snapshot
// depends on them as well as on the ACL head.
func (e *Engine) knownBranches(ctx context.Context) (string, error) {
	var out string
	err := e.DB.QueryRowContext(ctx, `SELECT COALESCE(group_concat(hash), '') FROM (SELECT hash FROM sync_acl_branches ORDER BY hash)`).Scan(&out)
	return out, err
}

// proveSnapshot decides about a snapshot that covers void segments, whose
// effects its state could hold, or that needs a proof for another reason of
// branchSnapshot: it is used only if the replay from a snapshot
// that provably covers none, or from this device's own base, yields exactly
// its state. Without such a replay the result is snapUnchecked. That is
// remembered until something changes that a new attempt depends on
// (proofState): it would read the whole history again on every sync.
func (e *Engine) proveSnapshot(ctx context.Context, chain []*acl.Version, b *base) (proof, error) {
	head := chain[len(chain)-1]
	// Which snapshot may be S0 also depends on the lost versions known.
	lost, err := e.knownBranches(ctx)
	if err != nil {
		return proof{issue: snapInvalid}, err
	}
	// The base of a marked scope may not (replayBase), nor what was found with it before.
	marked, err := e.markedBases(ctx)
	if err != nil {
		return proof{issue: snapInvalid}, err
	}
	if e.proofs == nil || e.proofsHead != head.Sum || e.proofsLost != lost || e.proofsMarked != marked {
		e.proofs, e.proofsHead, e.proofsLost, e.proofsMarked = map[string]proof{}, head.Sum, lost, marked
	}
	// The hash fixes state and frontiers.
	known, ok := e.proofs[b.hash]
	if ok && known.state == "" {
		return known, nil
	}
	// Taken before the replay, so that a file arriving meanwhile counts as new.
	state, err := e.proofState(ctx, head, b.hdr.Scope)
	if err != nil {
		return proof{issue: snapInvalid}, err
	}
	if ok && known.state == state {
		return known, nil
	}
	e.readFailed = false
	res, err := e.replayFrom(ctx, chain, b.hdr.Scope, b, false, nil, true)
	if err != nil {
		return proof{issue: snapInvalid}, err
	}
	p := proof{issue: snapUnchecked, state: state, assumed: res.assumed, rests: res.rests}
	switch res.Verdict {
	case ReplayEqual:
		p.issue = snapOK
	case ReplayDifferent:
		p.issue = snapInvalid
	default:
		if e.readFailed {
			return p, nil // maybe readable the next time
		}
	}
	if p.issue != snapUnchecked && !res.ownBase {
		p.state = ""
	}
	e.proofs[b.hash] = p
	return p, nil
}

// beyondClockEpoch reports whether state holds a clock epoch above newest.
func beyondClockEpoch(state *replica.Snapshot, newest uint64) bool {
	for i := range state.Rows {
		for _, c := range state.Rows[i].Cells {
			if c.Epoch > newest {
				return true
			}
		}
	}
	for i := range state.Pending {
		if state.Pending[i].Clock.Epoch > newest {
			return true
		}
		for _, c := range state.Pending[i].Clocks {
			if c.Epoch > newest {
				return true
			}
		}
	}
	return false
}

// verifiedPosition reports whether this device verified device d's stream of
// scope s up to fr itself: its own position lies at fr, or beyond it on the
// same hash chain. Its positions prove nothing while they are due to be
// checked themselves (e.proven). Its own stream may hold segments it wrote on
// a branch it left, so that position counts only if it never left one or has
// settled the whole stream since (settleOwn).
func (e *Engine) verifiedPosition(ctx context.Context, chain []*acl.Version, lost lostBranches, s db.Scope, d string, fr segment.Frontier) (bool, error) {
	if e.proven {
		return false, nil
	}
	if d == e.self() && lost.left {
		var checked bool
		err := e.DB.QueryRowContext(ctx, `SELECT own_checked FROM sync_streams WHERE device_id = ? AND scope = ?`, d, s).Scan(&checked)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if !checked {
			return false, nil
		}
	}
	pos, err := e.position(ctx, d, s)
	if err != nil {
		return false, err
	}
	hash := pos.hash
	for seq := pos.seq; seq > fr.Seq; seq-- {
		c, ok, err := e.checkSegment(ctx, chain, segmentRef{d, s, seq, hash})
		if err != nil || !ok || (!c.valid && !c.void) {
			return false, err
		}
		hash = c.prev
	}
	return pos.seq >= fr.Seq && hash == frontierHash(fr), nil
}

// baseFile is the file of the snapshot a scope started from.
type baseFile struct {
	en  layout.Entry
	raw []byte
	hdr *segment.SnapshotHeader
}

// baseFile reads the snapshot scope s started from. cause names its author, for
// a scope that has to be rebuilt because of it. The file is nil if it is not in
// the folder or is another one, and so is cause if nothing was applied yet.
func (e *Engine) baseFile(ctx context.Context, s db.Scope) (b *baseFile, cause *rebuildCause, err error) {
	var path, hash string
	err = e.DB.QueryRowContext(ctx, `SELECT snapshot, hash FROM sync_scopes WHERE scope = ?`, s).Scan(&path, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	en, _ := layout.Parse(path)
	cause = &rebuildCause{device: en.DeviceID, scope: s, branch: true}
	raw, err := e.get(ctx, path)
	if errors.Is(err, transport.ErrNotExist) || (err == nil && wire.Hash(raw) != hash) {
		return nil, cause, nil
	}
	if err != nil {
		return nil, nil, err
	}
	f, err := segment.Parse(raw)
	if err != nil {
		return nil, cause, nil
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		return nil, cause, nil
	}
	return &baseFile{en, raw, h}, cause, nil
}

// recheckScope checks what scope s was built from under the selected chain:
// the snapshot it started from and every segment of other devices applied
// since. from is lostBranches.from. It returns nil when all of it counts,
// and otherwise the device whose snapshot or stream does not, or cannot be
// checked now (fail closed: the scope then waits as if it did not).
func (e *Engine) recheckScope(ctx context.Context, chain []*acl.Version, from uint64, s db.Scope) (*rebuildCause, error) {
	b, cause, err := e.baseFile(ctx, s)
	if err != nil || b == nil {
		return cause, err
	}
	h := b.hdr
	if h.ACLVersion >= from {
		if _, issue, err := e.checkSnapshot(ctx, chain, b.en, b.raw); err != nil || issue != snapOK {
			return cause, err
		}
	}

	applied := map[string]map[uint64]uint64{}
	rows, err := e.DB.QueryContext(ctx, `SELECT DISTINCT device_id, seq, clock_epoch FROM sync_history WHERE scope = ? AND device_id != ?`, s, e.self())
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var d string
		var seq, epoch uint64
		if err := rows.Scan(&d, &seq, &epoch); err != nil {
			rows.Close()
			return nil, err
		}
		if applied[d] == nil {
			applied[d] = map[uint64]uint64{}
		}
		applied[d][seq] = epoch
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	ends, err := streamEnds(ctx, e.DB, chain[len(chain)-1], e.self(), s)
	if err != nil {
		return nil, err
	}
	for _, d := range slices.Sorted(maps.Keys(ends)) {
		end := ends[d]
		// A base from before the fork holds only segments from before it.
		covered := h.Streams[d].Seq
		var stop uint64
		if h.ACLVersion < from {
			stop = covered
		}
		c, err := e.checkStream(ctx, chain, s, d, end.read.seq, end.read.hash, stop, applied[d])
		if err != nil {
			return nil, err
		}
		differs := !c.known || c.invalid > 0 || len(c.stale) > 0
		// The same segments have to be void as when they were read. What the
		// base covers is not recorded; the base itself was checked above. A
		// record alone does not show that a segment was not applied: a restore
		// keeps the records of a newer database.
		isVoid := map[uint64]bool{}
		for _, v := range c.voids {
			isVoid[v.seq] = true
			_, ops := applied[d][v.seq]
			differs = differs || ops || v.seq == end.counts.seq
		}
		for seq := covered + 1; !differs && seq <= end.read.seq; seq++ {
			differs = isVoid[seq] != end.holds(seq)
		}
		if differs {
			return &rebuildCause{device: d, scope: s, branch: true}, nil
		}
	}
	return nil, nil
}

// capNeed lowers the positions need a rebuild of scope s has to reach to the
// segments that count under chain. A segment that cannot be checked lowers
// nothing: the rebuild then waits instead of losing it.
func (e *Engine) capNeed(ctx context.Context, chain []*acl.Version, s db.Scope, need map[string]target) error {
	lost, err := e.lostBranches(ctx, chain)
	if err != nil || lost.from == 0 {
		return err
	}
	_, err = e.lowerNeed(ctx, chain, s, need, false)
	return err
}

// lowerNeed lowers each position in need to the last segment of its stream
// that counts before the first one refused, and reports whether it lowered
// any. With onlyValues it does so only where that one was accepted by an app
// version without the check of §13.2 rule 9 and holds an invalid value. It
// reads every stream back to its first segment.
func (e *Engine) lowerNeed(ctx context.Context, chain []*acl.Version, s db.Scope, need map[string]target, onlyValues bool) (bool, error) {
	lowered := false
	for d, t := range need {
		if t.seq == 0 || t.hash == "" {
			continue
		}
		c, err := e.checkStream(ctx, chain, s, d, t.seq, t.hash, 0, nil)
		if err != nil {
			return false, err
		}
		lower := c.invalid > 0 && c.badValue
		if !onlyValues {
			lower = c.invalid > 0 || (c.known && c.counts != t)
		}
		if lower {
			need[d] = c.counts
			lowered = true
		}
	}
	return lowered, nil
}

// ownRef names a change in this device's own stream of a scope.
type ownRef struct {
	seq uint64
	hlc string
}

// ownSent is what this device's own segments of a scope hold.
type ownSent struct {
	// By segment, as a change that was sent again may have lost columns to a purge
	// since: only the segment sync_outbox.taken_from names has all of it.
	at map[ownRef]op.Op
	// read are the segments at holds the ops of, or which no key will ever open
	// (ownContent.final). The others may be readable later.
	read map[uint64]bool
	// purges are the segments that count and hold a final erasure, but that the
	// history lacks (countingPurge). A rebuild reads them back first.
	purges []*checked
	// unread: a segment, or the file with a key of a lost branch for one, is there but
	// cannot be read now.
	unread bool
}

// ownOps returns this device's ops of scope s, as far as its own
// segments can be read back along the hash chain. A purge that does not count any
// more (accepted on a lost branch, or behind the cutoff of a device revoked since)
// erased the values of its row from sync_history and sync_outbox too; the rebuild
// takes them from here, because every other device still has them or nobody else
// does.
func (e *Engine) ownOps(ctx context.Context, chain []*acl.Version, s db.Scope) (ownSent, error) {
	self := e.self()
	out := ownSent{at: map[ownRef]op.Op{}, read: map[uint64]bool{}}
	pos, err := e.position(ctx, self, s)
	if err != nil {
		return out, err
	}
	held, err := e.heldSeqs(ctx, s)
	if err != nil {
		return out, err
	}
	hash := pos.hash
	for seq := pos.seq; seq > 0; seq-- {
		raw, err := e.readOwnSegment(ctx, segmentRef{self, s, seq, hash})
		if err != nil && unreadable(ctx, err) {
			out.unread = true
			return out, nil
		}
		if err != nil || raw == nil {
			return out, err
		}
		prev, ok := prevOf(raw)
		if !ok {
			return out, nil
		}
		c, err := e.openOwn(ctx, chain, s, raw)
		if err != nil {
			return out, err
		}
		out.unread = out.unread || c.keyUnread
		for _, o := range c.ops {
			out.at[ownRef{seq, o.HLC}] = o
		}
		if !held[seq] {
			p, err := e.countingPurge(ctx, chain, s, seq, prev, raw, c.ops)
			if err != nil {
				return out, err
			}
			if p != nil {
				out.purges = append(out.purges, p)
			}
		}
		if c.final {
			out.read[seq] = true
		}
		if prev == "" {
			break
		}
		hash = prev
	}
	return out, nil
}

// purgeWaits is the condition that a purge of the row of the entry h of
// sync_history waits for that row in sync_pending. The entry may lack the
// values it erases, if this device had applied it before a rebuild.
const purgeWaits = `EXISTS (SELECT 1 FROM sync_pending p WHERE p.scope = h.scope AND CASE WHEN json_valid(p.op) THEN
	json_extract(p.op, '$.t') = h.tbl AND json_extract(p.op, '$.pk') = h.pk AND json_extract(p.op, '$.purge') IS NOT NULL END)`

// ownErasedMissing reports whether the history of scope s holds an own op on
// a purged row, or one whose purge waits, that own (ownOps) lacks. While a
// branch left is checked, the purge may not count, and rebuilding without the op
// would lose its values.
func (e *Engine) ownErasedMissing(ctx context.Context, s db.Scope, own ownSent) (bool, error) {
	refs, err := ownErased(ctx, e.DB, e.self(), s, own)
	return len(refs) > 0, err
}

// ownErased returns the ops ownErasedMissing looks for.
func ownErased(ctx context.Context, q rowsQuerier, self string, s db.Scope, own ownSent) (map[ownRef]bool, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT seq, hlc FROM sync_history h WHERE scope = ? AND device_id = ? AND json_extract(op, '$.purge') IS NULL
		   AND (EXISTS (SELECT 1 FROM sync_field_clock c WHERE c.tbl = h.tbl AND c.pk = h.pk AND c.purged = 1) OR `+purgeWaits+`)`, s, self)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[ownRef]bool{}
	for rows.Next() {
		var r ownRef
		if err := rows.Scan(&r.seq, &r.hlc); err != nil {
			return nil, err
		}
		if _, ok := own.at[r]; !ok {
			out[r] = true
		}
	}
	return out, rows.Err()
}

// restoreValues puts the values of the written op back into o, its copy from
// sync_history. It adds no column.
func restoreValues(o *op.Op, written op.Op) {
	if !sameRow(*o, written) {
		return
	}
	for c := range o.Set {
		if v, ok := written.Set[c]; ok {
			o.Set[c] = v
		}
	}
}

func sameRow(a, b op.Op) bool {
	return a.T == b.T && op.EncodePK(a.PK) == op.EncodePK(b.PK)
}

// settleBranches records in tx that the data applied under the versions due
// was checked and, where needed, rebuilt, for every scope of readable. Data of
// a scope this device cannot read stays pending: it has no key to check it. One
// that already waits because of a revocation keeps that cause.
func settleBranches(ctx context.Context, tx *sql.Tx, readable []db.Scope, due []string) error {
	if len(due) == 0 {
		return nil
	}
	if err := clearBranchPending(ctx, tx, readable); err != nil {
		return err
	}
	for _, s := range db.Scopes {
		if slices.Contains(readable, s) {
			continue
		}
		var path string
		err := tx.QueryRowContext(ctx, `SELECT snapshot FROM sync_scopes WHERE scope = ?`, s).Scan(&path)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		en, _ := layout.Parse(path)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason, acl_branch, unchecked) VALUES (?, ?, ?, ?, 1, 1)
			 ON CONFLICT (scope) DO UPDATE SET unchecked = 1`, s, en.DeviceID, s, StartScopeUnread); err != nil {
			return err
		}
	}
	hashes, err := json.Marshal(due)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sync_acl_branches SET recheck = 'done' WHERE hash IN (SELECT value FROM json_each(?))`, string(hashes))
	return err
}

// clearBranchPending removes the pending state of scopes that stems only
// from the check after a branch was left.
func clearBranchPending(ctx context.Context, tx *sql.Tx, scopes []db.Scope) error {
	for _, s := range scopes {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_rebuild_pending WHERE scope = ? AND acl_branch = 1`, s); err != nil {
			return err
		}
	}
	return nil
}
