package engine

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Void segments (§13.2, ADR 0010): validly signed and chained, but without
// authority under the selected chain. They are passed over and recorded in
// sync_void_runs (migration 46), one row per run. A stream's position stays at
// its last segment that counts; a run right after it (the tail) says from
// where the stream is read on. Snapshots that cover a void segment need a
// proof by replay (branchSnapshot).

// Reasons why a segment is void.
const (
	VoidNoWrite = "no_write"        // no rw on the scope in the named ACL version
	VoidEpoch   = "wrong_epoch"     // not that version's epoch
	VoidKey     = "wrong_key"       // the committed key does not open it
	VoidPurge   = "purge_not_admin" // holds a purge, without rw on admin
	// VoidMore stands for further causes a run does not list.
	VoidMore = "more"
)

// maxVoidCauses bounds the distinct causes stored for one run: its device
// chooses the epochs it names.
const maxVoidCauses = 32

// voidCause is why a segment is void: the reason with the ACL version and the
// epoch its header names.
type voidCause struct {
	Reason string `json:"reason"`
	ACL    uint64 `json:"acl"`
	Epoch  uint64 `json:"epoch"`
}

// voidSegment is one void segment of a stream.
type voidSegment struct {
	seq        uint64
	prev, hash string
	cause      voidCause
}

// voidRun is a row of sync_void_runs.
type voidRun struct {
	device      string
	scope       db.Scope
	first, last uint64
	prev, hash  string // of the segment before first, and of the one at last
	causes      []voidCause
	chainBroken bool
	warning     bool
}

func (r *voidRun) holds(seq uint64) bool { return r.first <= seq && seq <= r.last }

func (r *voidRun) addCause(c voidCause) {
	switch {
	case slices.Contains(r.causes, c):
	case len(r.causes) < maxVoidCauses:
		r.causes = append(r.causes, c)
	case r.causes[len(r.causes)-1].Reason != VoidMore:
		r.causes = append(r.causes, voidCause{Reason: VoidMore})
	}
}

// rowsQuerier is a *sql.DB or a *sql.Tx.
type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// voidRuns returns the recorded runs of all streams of scope s, or of every
// scope with "", ordered by scope, device and seq.
func voidRuns(ctx context.Context, q rowsQuerier, s db.Scope) ([]voidRun, error) {
	return queryRuns(ctx, q, `WHERE ? IN ('', scope) ORDER BY scope, device_id, first_seq`, s)
}

// queryRuns returns the recorded runs selected by where.
func queryRuns(ctx context.Context, q rowsQuerier, where string, args ...any) ([]voidRun, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT device_id, scope, first_seq, last_seq, prev_hash, last_hash, causes, chain_broken, warning FROM sync_void_runs `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []voidRun
	for rows.Next() {
		var r voidRun
		var causes string
		if err := rows.Scan(&r.device, &r.scope, &r.first, &r.last, &r.prev, &r.hash, &causes, &r.chainBroken, &r.warning); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(causes), &r.causes); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// streamRuns returns the runs of device's stream of scope s.
func streamRuns(ctx context.Context, q rowsQuerier, device string, s db.Scope) ([]voidRun, error) {
	return queryRuns(ctx, q, `WHERE device_id = ? AND scope = ? ORDER BY first_seq`, device, s)
}

// tailOf returns the run that follows the position seq with hash, or nil.
func tailOf(runs []voidRun, device string, seq uint64, hash string) *voidRun {
	for i := range runs {
		if r := &runs[i]; r.device == device && r.first == seq+1 && r.prev == hash {
			return r
		}
	}
	return nil
}

func putRun(ctx context.Context, tx *sql.Tx, r *voidRun) error {
	causes, err := json.Marshal(r.causes)
	if err != nil {
		return err
	}
	// It warns until explainVoids finds a reason not to.
	_, err = tx.ExecContext(ctx,
		`INSERT INTO sync_void_runs (device_id, scope, first_seq, last_seq, prev_hash, last_hash, causes, chain_broken) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (device_id, scope, first_seq) DO UPDATE SET last_seq = excluded.last_seq, prev_hash = excluded.prev_hash,
		   last_hash = excluded.last_hash, causes = excluded.causes, chain_broken = excluded.chain_broken, warning = 1`,
		r.device, r.scope, r.first, r.last, r.prev, r.hash, string(causes), r.chainBroken)
	return err
}

// dropRunsAt removes the runs that hold a segment from first to last.
func dropRunsAt(ctx context.Context, tx *sql.Tx, device string, s db.Scope, first, last uint64) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM sync_void_runs WHERE device_id = ? AND scope = ? AND first_seq <= ? AND last_seq >= ?`,
		device, s, last, first)
	return err
}

// recordVoid records in tx the verified void segment c of a stream of scope
// s, as part of the run that ends right before it, if there is one. It
// replaces what was recorded for that seq before. The position does not move;
// the stream is no longer waiting for c.
func recordVoid(ctx context.Context, tx *sql.Tx, s db.Scope, c *checked) error {
	device, v := c.hdr.DeviceID, c.voidSegment()
	before, err := queryRuns(ctx, tx, `WHERE device_id = ? AND scope = ? AND last_seq = ? AND last_hash = ? ORDER BY first_seq LIMIT 1`, device, s, v.seq-1, v.prev)
	if err != nil {
		return err
	}
	run := voidRun{device: device, scope: s, first: v.seq, prev: v.prev}
	if len(before) == 1 {
		run = before[0]
	}
	run.last, run.hash = v.seq, v.hash
	run.addCause(v.cause)
	if err := dropRunsAt(ctx, tx, device, s, v.seq, v.seq); err != nil {
		return err
	}
	if err := putRun(ctx, tx, &run); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sync_streams (device_id, scope, seq) VALUES (?, ?, 0)
		 ON CONFLICT (device_id, scope) DO UPDATE SET status = 'ok', failures = 0, detail = ''`, device, s); err != nil {
		return err
	}
	return floorApplied(ctx, tx, s, device, v.seq, v.hash)
}

// voidSegment returns the void segment c describes.
func (c *checked) voidSegment() voidSegment {
	v := voidSegment{seq: c.hdr.Seq, hash: c.hash, cause: c.cause}
	if c.hdr.Prev != nil {
		v.prev = *c.hdr.Prev
	}
	return v
}

// streamEnd is how far this device verified the stream of another device.
type streamEnd struct {
	// counts is the position: the last segment that counts.
	counts target
	// read is the last segment verified: counts, or the end of the tail.
	read target
	runs []voidRun
}

// holds reports whether a recorded void segment lies at seq.
func (s *streamEnd) holds(seq uint64) bool {
	return slices.ContainsFunc(s.runs, func(r voidRun) bool { return r.holds(seq) })
}

// passed reports whether the verified stream runs through t.
func (s *streamEnd) passed(t target) bool {
	return t.seq < s.read.seq || (t.seq == s.read.seq && (t.hash == "" || t.hash == s.read.hash))
}

// streamEnds returns the ends of the streams of scope s of every device but
// self, as q holds them. A tail beyond the cutoff of a device revoked in head
// does not count as read.
func streamEnds(ctx context.Context, q rowsQuerier, head *acl.Version, self string, s db.Scope) (map[string]*streamEnd, error) {
	out := map[string]*streamEnd{}
	rows, err := q.QueryContext(ctx, `SELECT device_id, seq, COALESCE(hash, '') FROM sync_streams WHERE scope = ? AND device_id != ?`, s, self)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var d string
		var end streamEnd
		if err := rows.Scan(&d, &end.counts.seq, &end.counts.hash); err != nil {
			rows.Close()
			return nil, err
		}
		out[d] = &end
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	runs, err := voidRuns(ctx, q, s)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		if r.device == self {
			continue
		}
		if out[r.device] == nil {
			out[r.device] = &streamEnd{}
		}
		out[r.device].runs = append(out[r.device].runs, r)
	}
	for d, end := range out {
		end.read = end.counts
		t := tailOf(end.runs, d, end.counts.seq, end.counts.hash)
		if t == nil {
			continue
		}
		if dev := head.Device(d); dev != nil && !dev.Active() {
			if c, ok := dev.Cutoff[s]; !ok || t.last > c.Seq {
				continue
			}
		}
		end.read = target{seq: t.last, hash: t.hash}
	}
	return out, nil
}

// dropUncheckedRuns removes the recorded runs of other devices whose verdict
// may be that of a branch this device left and which the check after leaving
// it did not cover: after a restore a run may lie ahead of the position. The
// segments are then read again when the stream gets there, instead of being
// passed over. checked are the scopes whose streams recheckScope found
// unchanged up to their ends; in a scope without a base, or one this device
// may not read, nothing was checked. from is lostBranches.from: a segment
// that names a lower version has the same verdict on every branch, and stays
// recorded. The check stays due until settleBranches, so it does not matter
// if the sync is interrupted here.
func (e *Engine) dropUncheckedRuns(ctx context.Context, head *acl.Version, from uint64, checked, open []db.Scope) error {
	hasBase := map[db.Scope]bool{}
	for _, s := range checked {
		ok, err := e.hasBase(ctx, s)
		if err != nil {
			return err
		}
		hasBase[s] = ok
	}
	return e.inTx(ctx, func(tx *sql.Tx) error {
		for _, s := range db.Scopes {
			if slices.Contains(open, s) {
				continue // rebuilt, or kept pending and not read on
			}
			ends, err := streamEnds(ctx, tx, head, e.self(), s)
			if err != nil {
				return err
			}
			for d, end := range ends {
				for _, r := range end.runs {
					if (hasBase[s] && r.first <= end.read.seq) || !r.names(from) {
						continue
					}
					if err := dropRunsAt(ctx, tx, d, s, r.first, r.last); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// lastCounting lowers fr, a frontier of this device's own stream of scope s,
// to the last segment that counts at or before it: the stream's row holds the
// last segment written, which may be void on the selected chain.
func (e *Engine) lastCounting(ctx context.Context, q rowsQuerier, s db.Scope, fr segment.Frontier) (segment.Frontier, error) {
	runs, err := streamRuns(ctx, q, e.self(), s)
	if err != nil {
		return fr, err
	}
	for _, r := range runs {
		if r.holds(fr.Seq) {
			fr = segment.Frontier{Seq: r.first - 1}
			if fr.Seq > 0 {
				fr.Hash = &r.prev
			}
			break
		}
	}
	return fr, nil
}

// saveOwnVoids replaces in tx the recorded runs of this device's own stream of
// scope s by the void segments found in it (in descending order).
func (e *Engine) saveOwnVoids(ctx context.Context, tx *sql.Tx, s db.Scope, voids []voidSegment) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_void_runs WHERE device_id = ? AND scope = ?`, e.self(), s); err != nil {
		return err
	}
	for _, r := range runsOf(e.self(), s, voids) {
		if err := putRun(ctx, tx, &r); err != nil {
			return err
		}
	}
	return nil
}

// runsOf returns the runs that voids, the void segments of a stream in
// descending order, form.
func runsOf(device string, s db.Scope, voids []voidSegment) []voidRun {
	var out []voidRun
	for _, v := range slices.Backward(voids) {
		if n := len(out); n == 0 || out[n-1].last+1 != v.seq {
			out = append(out, voidRun{device: device, scope: s, first: v.seq, prev: v.prev})
		}
		run := &out[len(out)-1]
		run.last, run.hash = v.seq, v.hash
		run.addCause(v.cause)
	}
	return out
}

// names reports whether a segment of r may name an ACL version from from on.
func (r *voidRun) names(from uint64) bool {
	return slices.ContainsFunc(r.causes, func(c voidCause) bool { return c.Reason == VoidMore || c.ACL >= from })
}

// judgedRun is a recorded run and what its segments are under the selected
// chain.
type judgedRun struct {
	old voidRun
	now []voidRun
}

// judgeRuns checks the recorded void segments of other devices in scopes
// once more after this device left a branch of the ACL, also those a base
// covers: only the branch it left may have made them void. from is
// lostBranches.from. A run whose files are not all there keeps its verdict.
func (e *Engine) judgeRuns(ctx context.Context, chain []*acl.Version, from uint64, scopes []db.Scope) ([]judgedRun, error) {
	var out []judgedRun
	for _, s := range scopes {
		runs, err := voidRuns(ctx, e.DB, s)
		if err != nil {
			return nil, err
		}
		for _, r := range runs {
			if r.device == e.self() || !r.names(from) {
				continue
			}
			c, err := e.checkStream(ctx, chain, s, r.device, r.last, r.hash, r.first-1, nil)
			if err != nil {
				return nil, err
			}
			if !c.known || c.invalid > 0 {
				continue
			}
			now := runsOf(r.device, s, c.voids)
			if n := len(now); n > 0 && now[n-1].last == r.last {
				now[n-1].chainBroken = r.chainBroken
			}
			out = append(out, judgedRun{old: r, now: now})
		}
	}
	return out, nil
}

// saveJudged replaces in tx the runs of judged by what they are now.
func saveJudged(ctx context.Context, tx *sql.Tx, judged []judgedRun) error {
	for _, j := range judged {
		if err := dropRunsAt(ctx, tx, j.old.device, j.old.scope, j.old.first, j.old.last); err != nil {
			return err
		}
		for _, r := range j.now {
			if err := putRun(ctx, tx, &r); err != nil {
				return err
			}
		}
	}
	return nil
}

// explainVoids decides for every recorded run whether admin devices warn
// about it: they do unless every cause is explained by a known version of a
// branch the root key decided against with exactly the named number, or the
// device is revoked by now, so that nothing it writes counts.
func (e *Engine) explainVoids(ctx context.Context, chain []*acl.Version) error {
	runs, err := voidRuns(ctx, e.DB, "")
	if err != nil || len(runs) == 0 {
		return err
	}
	rows, err := e.DB.QueryContext(ctx, `SELECT hash, body FROM sync_acl_branches`)
	if err != nil {
		return err
	}
	in := map[string]bool{}
	for _, v := range chain {
		in[v.Hash()] = true
	}
	lost := map[uint64][]*acl.ACL{}
	for rows.Next() {
		var hash string
		var body []byte
		if err := rows.Scan(&hash, &body); err != nil {
			rows.Close()
			return err
		}
		var a acl.ACL
		// The versions stored were valid; one that cannot be read explains
		// nothing.
		if !in[hash] && wire.DecodeStrict(body, &a) == nil {
			lost[a.Version] = append(lost[a.Version], &a)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	head := chain[len(chain)-1]
	for _, r := range runs {
		warn := r.chainBroken || slices.ContainsFunc(r.causes, func(c voidCause) bool {
			return !slices.ContainsFunc(lost[c.ACL], func(a *acl.ACL) bool { return explains(a, versionAt(chain, c.ACL), r.device, r.scope, c) })
		})
		if d := head.Device(r.device); d != nil && !d.Active() {
			warn = false
		}
		if warn == r.warning {
			continue
		}
		if _, err := e.DB.ExecContext(ctx, `UPDATE sync_void_runs SET warning = ? WHERE device_id = ? AND scope = ? AND first_seq = ?`,
			warn, r.device, r.scope, r.first); err != nil {
			return err
		}
	}
	return nil
}

// explains reports whether device could write a segment with cause c under
// the version lost, in good faith; selected is the version of the selected
// chain with the same number.
func explains(lost *acl.ACL, selected *acl.Version, device string, s db.Scope, c voidCause) bool {
	if !lost.Perm(device, s).CanWrite() || lost.Epochs[s] != c.Epoch {
		return false
	}
	switch c.Reason {
	case VoidNoWrite, VoidEpoch:
		return true
	case VoidPurge:
		return lost.IsAdmin(device)
	case VoidKey:
		check := func(a *acl.ACL) string {
			if k := a.KeyChecks[s]; c.Epoch >= 1 && c.Epoch <= uint64(len(k)) {
				return k[c.Epoch-1]
			}
			return ""
		}
		return selected != nil && check(lost) != check(selected.ACL)
	}
	return false
}

// breaksChain reports whether raw is a segment of device's stream of scope s
// at seq, signed by it, that names another predecessor than prev: after a
// recorded run, the device then signed two segments at one seq.
func (e *Engine) breaksChain(head *acl.Version, device string, s db.Scope, seq uint64, prev string, raw []byte) bool {
	d := head.Device(device)
	if d == nil {
		return false
	}
	pub, err := wire.ParsePublicKey(d.SignPub)
	if err != nil {
		return false
	}
	got, ok := e.linkBack(pub, device, s, seq, raw)
	return ok && got != prev
}

// VoidRun is a run of void segments for the sync status: ids, positions and
// reasons, never contents.
type VoidRun struct {
	DeviceID    string
	Scope       db.Scope
	First, Last uint64
	Reasons     []string
	// Warning: nothing this device knows explains the run (admin devices only).
	Warning bool
}

// VoidRuns returns the recorded runs of void segments. Only an admin device
// warns.
func VoidRuns(ctx context.Context, conn *sql.DB, admin bool) ([]VoidRun, error) {
	runs, err := voidRuns(ctx, conn, "")
	if err != nil {
		return nil, err
	}
	out := make([]VoidRun, 0, len(runs))
	for _, r := range runs {
		v := VoidRun{DeviceID: r.device, Scope: r.scope, First: r.first, Last: r.last, Warning: admin && r.warning}
		for _, c := range r.causes {
			if !slices.Contains(v.Reasons, c.Reason) {
				v.Reasons = append(v.Reasons, c.Reason)
			}
		}
		slices.SortFunc(v.Reasons, cmp.Compare[string])
		out = append(out, v)
	}
	return out, nil
}
