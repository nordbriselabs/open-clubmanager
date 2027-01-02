package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A rebuild deletes what the device has of other devices and loads a base. If that base is
// open (completeness.go), it may lack a change whose segment is gone, and nobody else may have
// it. This file compares the field clocks before and after such a rebuild, in its transaction
// (ADR 0015, section 4). If one falls back that the rebuild is not meant to take away, the
// transaction is rolled back, and the next base is tried.

// errClocksFellBack is returned inside the rebuild transaction if the base b lacks a change
// this device has. Nothing is reset then.
type errClocksFellBack struct {
	scope db.Scope
	b     *base
	at    replica.Difference
}

func (e errClocksFellBack) Error() string {
	return fmt.Sprintf("rebuild of %s would lose a change: %s", e.scope, e.at)
}

// refusedBase is a base that would have lost a change. A rebuild that is pending is tried on
// every sync, and each attempt writes all its scopes before it finds that out. So the base is
// not tried again while nothing can have changed about it: under the same ACL version, for the
// same positions and without a file, a key or an ACL version it waits for. As the verdict also
// depends on the void segments known, it holds for refusedFor only. It is kept in memory.
type refusedBase struct {
	head  string
	need  map[string]target
	waits []snapWait
	until time.Time
	// now: it was refused in the attempt that runs.
	now bool
}

const refusedFor = time.Hour

// untilKept runs attempt again as long as it fails because a base would lose a change. That
// base is not chosen again in it, so the attempts end.
func (e *Engine) untilKept(attempt func() error) error {
	defer func() {
		for _, r := range e.refused {
			r.now = false
		}
	}()
	for {
		err := attempt()
		var lost errClocksFellBack
		if !errors.As(err, &lost) {
			return err
		}
		if e.refused == nil {
			e.refused = map[string]*refusedBase{}
		}
		b := lost.b
		e.refused[b.hash] = &refusedBase{head: b.head, need: maps.Clone(b.need), waits: slices.Clone(b.completion.found.waits),
			until: e.Now().Add(refusedFor), now: true}
	}
}

// refusesBase reports whether a rebuild of scope s to the positions need under head must not
// use the snapshot with the given complete-file hash, as it would lose a change.
func (e *Engine) refusesBase(ctx context.Context, head *acl.Version, s db.Scope, hash string, need map[string]target) (bool, error) {
	r := e.refused[hash]
	if r == nil || r.head != head.Hash() || !maps.Equal(r.need, need) {
		return false, nil
	}
	if r.now {
		return true, nil
	}
	over, err := e.waitOver(ctx, head, s, r.waits)
	if err != nil {
		return false, err
	}
	if over || !e.Now().Before(r.until) {
		delete(e.refused, hash)
		return false, nil
	}
	return true, nil
}

// mayLack reports whether nobody can tell if the base b lacks a change.
func (b *base) mayLack() bool { return b.completion != nil && !b.completion.found.final() }

// takenAway is what a rebuild has to take away of the stream of a device.
type takenAway struct {
	// fork: this device followed another branch of the stream of a removed device than the
	// one of the cutoff. What it has of it may lie on the wrong branch.
	fork bool
	// voids are the first and the last HLC of the void segments whose files are there.
	voids [][2]string
}

func (t *takenAway) void(hlc string) bool {
	return slices.ContainsFunc(t.voids, func(r [2]string) bool { return r[0] <= hlc && hlc <= r[1] })
}

// noteTaken notes in b what the files show about the changes a rebuild of scope s from b has
// to take away, beside those behind a cutoff. It reads the folder. What a file that is missing
// or cannot be read would show is not noted: then the changes count, and the data stays.
func (e *Engine) noteTaken(ctx context.Context, head *acl.Version, s db.Scope, b *base) error {
	b.taken = map[string]*takenAway{}
	ends, err := streamEnds(ctx, e.DB, head, e.self(), s)
	if err != nil {
		return err
	}
	for d, end := range ends {
		dev := head.Device(d)
		if dev == nil {
			continue
		}
		t := &takenAway{}
		b.taken[d] = t
		// Those the choice of b met are recorded only by the rebuild.
		for _, c := range slices.Concat(b.gap[d], b.voids) {
			if c.hdr.DeviceID == d && c.verdict == void {
				t.voids = append(t.voids, [2]string{c.hdr.HLCMin, c.hdr.HLCMax})
			}
		}
		if c, ok := dev.Cutoff[s]; ok && !dev.Active() && end.counts.hash != "" {
			at := end.counts
			t.fork = at.seq == c.Seq && c.Hash != nil && at.hash != *c.Hash
			if at.seq > c.Seq {
				other, err := e.cutoffFork(ctx, head, s, map[string]segment.Frontier{d: {Seq: at.seq, Hash: &at.hash}})
				if err != nil && !unreadable(ctx, err) {
					return err
				}
				t.fork = other != ""
			}
		}
		pub, err := wire.ParsePublicKey(dev.SignPub)
		if err != nil {
			continue
		}
		for _, r := range end.runs {
			for seq := r.first; seq <= min(r.last, end.counts.seq); seq++ {
				raw, err := e.get(ctx, layout.SegmentPath(d, s, seq))
				if errors.Is(err, transport.ErrNotExist) || unreadable(ctx, err) {
					continue
				}
				if err != nil {
					return err
				}
				f, err := segment.Parse(raw)
				if err != nil || f.Verify(pub) != nil {
					continue
				}
				if h, err := f.SegmentHeader(); err == nil && h.DeviceID == d && h.Scope == s && h.Seq == seq {
					t.voids = append(t.voids, [2]string{h.HLCMin, h.HLCMax})
				}
			}
		}
	}
	return nil
}

// heldScope is what this device has of a scope before a rebuild from the open base b.
type heldScope struct {
	scope   db.Scope
	b       *base
	self    string
	others  bool // readHeld
	streams map[string]*heldStream
	state   *replica.Snapshot
	history []heldOp
}

// heldStream is what is known about the stream of a device before the rebuild.
type heldStream struct {
	// upTo is the position up to which the rebuild keeps the stream, and base the one up to
	// which its changes may have come with the present base. Above that each one is in the
	// history.
	upTo, base uint64
	applied    map[uint64]bool
	// at are the segments each field of a change of the history came with. One that was void
	// may have been sent again.
	at   map[heldField][]uint64
	runs []voidRun
}

// heldField is a field a change wrote, or replica.PurgeAll for a final erasure. The HLC alone
// does not name a change: a device may give the same one to several, in different segments.
type heldField struct{ table, pk, col, hlc string }

// heldOp is a change of another device in the history.
type heldOp struct {
	device     string
	seq, epoch uint64
	op         op.Op
}

// readHeld reads in tx, before anything is reset, what those of scopes hold that are about to
// be rebuilt from an open base. With others set only what came from other devices counts.
// checkHeld compares it with the state after the rebuild.
func (e *Engine) readHeld(ctx context.Context, tx *sql.Tx, scopes []db.Scope, bases map[db.Scope]*base, others bool) ([]*heldScope, error) {
	var out []*heldScope
	for _, s := range scopes {
		if !bases[s].mayLack() {
			continue
		}
		h := &heldScope{scope: s, b: bases[s], self: e.self(), others: others, streams: map[string]*heldStream{}}
		if err := h.read(ctx, tx); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

// checkHeld returns errClocksFellBack if a scope of held lost something in the rebuild in tx.
func checkHeld(ctx context.Context, tx *sql.Tx, held []*heldScope) error {
	for _, h := range held {
		if err := h.check(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

func (h *heldScope) stream(device string) *heldStream {
	st := h.streams[device]
	if st == nil {
		st = &heldStream{applied: map[uint64]bool{}, at: map[heldField][]uint64{}}
		if device == h.self {
			st.upTo = math.MaxUint64
		}
		h.streams[device] = st
	}
	return st
}

func (h *heldScope) read(ctx context.Context, tx *sql.Tx) (err error) {
	if h.state, err = replica.ReadState(ctx, tx, h.scope); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT device_id, seq, clock_epoch, op FROM sync_history WHERE scope = ?`, h.scope)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var o heldOp
		var raw string
		if err := rows.Scan(&o.device, &o.seq, &o.epoch, &raw); err != nil {
			return err
		}
		if o.op, err = decodeOp(raw); err != nil {
			return fmt.Errorf("history: %w", err)
		}
		st := h.stream(o.device)
		st.applied[o.seq] = true
		f := heldField{o.op.T, op.EncodePK(o.op.PK), replica.PurgeAll, o.op.HLC}
		if o.op.Purge != nil {
			st.at[f] = append(st.at[f], o.seq)
		}
		for f.col = range o.op.Set {
			st.at[f] = append(st.at[f], o.seq)
		}
		if o.device != h.self { // the rebuild applies the own ones again itself
			h.history = append(h.history, o)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if err := h.readRuns(ctx, tx); err != nil {
		return err
	}
	if rows, err = tx.QueryContext(ctx, `SELECT device_id, seq FROM sync_streams WHERE scope = ?`, h.scope); err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var pos uint64
		if err := rows.Scan(&d, &pos); err != nil {
			return err
		}
		st := h.stream(d)
		if d != h.self {
			st.upTo = pos
			if t, ok := h.b.need[d]; ok {
				st.upTo = t.seq
			}
		}
		st.base = pos
		for st.base > 0 && (st.applied[st.base] || st.void(st.base)) {
			st.base--
		}
	}
	return rows.Err()
}

// readRuns adds the void segments recorded in tx.
func (h *heldScope) readRuns(ctx context.Context, tx *sql.Tx) error {
	runs, err := voidRuns(ctx, tx, h.scope)
	for _, r := range runs {
		st := h.stream(r.device)
		st.runs = append(st.runs, r)
	}
	return err
}

func (st *heldStream) void(seq uint64) bool {
	return slices.ContainsFunc(st.runs, func(r voidRun) bool { return r.holds(seq) })
}

func (h *heldScope) forked(device string) bool {
	t := h.b.taken[device]
	return t != nil && t.fork
}

// keeps reports whether the rebuild has to keep what came with the segment seq of device.
func (h *heldScope) keeps(device string, seq uint64) bool {
	st := h.stream(device)
	return seq <= st.upTo && !st.void(seq) && !h.forked(device)
}

// counts reports whether the rebuild has to keep the field col of a row with the clock c. It has to take away
// what lies behind the cutoff of a removed device and what came with a void segment. Of a
// change that came with the present base nobody knows the segment. So it does not count if that
// base covers more of the stream than the rebuild keeps, nor if a void segment holds its clock.
func (h *heldScope) counts(table, pk, col string, c replica.Clock) bool {
	d := c.Device
	if d == "" {
		d = h.self // from before the device had an id
	}
	if h.others && d == h.self {
		return false
	}
	st := h.stream(d)
	if at := st.at[heldField{table, pk, col, c.HLC}]; len(at) > 0 {
		return slices.ContainsFunc(at, func(seq uint64) bool { return h.keeps(d, seq) })
	}
	t := h.b.taken[d]
	return st.base <= st.upTo && (t == nil || (!t.fork && !t.void(c.HLC)))
}

// check returns errClocksFellBack if the scope lacks after the rebuild in tx what it held
// before and the rebuild has to keep. A change counts also if one that was taken away had
// replaced it.
func (h *heldScope) check(ctx context.Context, tx *sql.Tx) error {
	if err := h.readRuns(ctx, tx); err != nil { // the rebuild may have found some
		return err
	}
	before, after := replica.NewHeldClocks(), replica.NewHeldClocks()
	before.AddState(h.state, h.counts)
	for _, o := range h.history {
		if !h.keeps(o.device, o.seq) {
			continue
		}
		before.AddChange(replica.FromOp(o.op, o.epoch, o.device))
	}
	state, err := replica.ReadState(ctx, tx, h.scope)
	if err != nil {
		return err
	}
	after.AddState(state, nil)
	diff, err := before.FallsBack(ctx, tx, after)
	if err != nil {
		return err
	}
	if diff != nil {
		return errClocksFellBack{h.scope, h.b, *diff}
	}
	return nil
}
