package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// position is the state of one stream in sync_streams.
type position struct {
	seq      uint64
	hash     string
	status   string
	failures int
}

func (e *Engine) position(ctx context.Context, device string, s db.Scope) (position, error) {
	p := position{status: StatusOK}
	var hash sql.NullString
	err := e.DB.QueryRowContext(ctx,
		`SELECT seq, hash, status, failures FROM sync_streams WHERE device_id = ? AND scope = ?`,
		device, s).Scan(&p.seq, &hash, &p.status, &p.failures)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	p.hash = hash.String
	return p, err
}

// setStatus updates the status of a stream without moving its position.
func (e *Engine) setStatus(ctx context.Context, device string, s db.Scope, status string, failures int, detail string) error {
	return e.putStatus(ctx, device, s, status, failures, detail, false)
}

// quarantine stops a stream. signed tells whether a segment is at fault that
// the stream's own device validly signed: then its last valid segment is known
// to be the end, unless that segment names another predecessor (checked.signed).
// Any other file, e.g. one that arrived only in part, says nothing about how
// far the stream goes, and a revocation asks first (§17.4). For a fork stored
// at a floor signed is true, but the scope stays unknown because of the floor.
func (e *Engine) quarantine(ctx context.Context, device string, s db.Scope, failures int, detail string, signed bool) error {
	return e.putStatus(ctx, device, s, StatusQuarantined, failures, detail, signed)
}

func (e *Engine) putStatus(ctx context.Context, device string, s db.Scope, status string, failures int, detail string, signed bool) error {
	_, err := e.DB.ExecContext(ctx,
		`INSERT INTO sync_streams (device_id, scope, seq, status, failures, detail, signed_fault) VALUES (?, ?, 0, ?, ?, ?, ?)
		 ON CONFLICT (device_id, scope) DO UPDATE SET status = excluded.status, failures = excluded.failures,
		   detail = excluded.detail, signed_fault = excluded.signed_fault`,
		device, s, status, failures, detail, signed)
	return err
}

// streamFiles maps device -> scope -> seq -> path of the segments found.
type streamFiles map[string]map[db.Scope]map[uint64]string

// listSegments lists segments/ once (§13.1 step 1) and keeps only names that
// match the layout exactly (§6).
func (e *Engine) listSegments(ctx context.Context) (streamFiles, error) {
	files, err := e.list(ctx, "segments/")
	if err != nil {
		return nil, err
	}
	out := streamFiles{}
	for _, f := range files {
		en, ok := layout.Parse(f.Path)
		if !ok || en.Kind != layout.KindSegment {
			continue
		}
		if out[en.DeviceID] == nil {
			out[en.DeviceID] = map[db.Scope]map[uint64]string{}
		}
		if out[en.DeviceID][en.Scope] == nil {
			out[en.DeviceID][en.Scope] = map[uint64]string{}
		}
		out[en.DeviceID][en.Scope][en.Seq] = f.Path
	}
	return out, nil
}

// pull applies the segments of other devices for every readable scope
// (§13.1), after loading the scope's starting snapshot if needed; cp is the
// pinned enrollment checkpoint, or nil.
func (e *Engine) pull(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, rep *Report) error {
	head := chain[len(chain)-1]
	self := e.self()
	files, err := e.listSegments(ctx)
	if err != nil {
		return err
	}
	pending, err := e.pendingRebuilds(ctx)
	if err != nil {
		return err
	}
	var ready []db.Scope
	for _, s := range readable(head, self) {
		// A scope whose rebuild after a revocation is pending still holds
		// effects of invalidated segments: applying more segments to it
		// would be the incremental apply §17.4 forbids.
		if _, ok := pending[s]; ok {
			rep.Incomplete = addScope(rep.Incomplete, s)
			continue
		}
		ok, err := e.ensureBase(ctx, chain, cp, s, rep)
		if err != nil {
			return err
		}
		if !ok {
			rep.Incomplete = addScope(rep.Incomplete, s)
			continue
		}
		ready = append(ready, s)
		author, err := e.pinnedBaseAuthor(ctx, cp, s)
		if err != nil {
			return err
		}
		// Read after ensureBase: loading the base sets each floor's base_seq.
		floors, err := e.floors(ctx)
		if err != nil {
			return err
		}
		devices := make([]string, 0, len(files))
		for d, byScope := range files {
			if d != self && len(byScope[s]) > 0 {
				devices = append(devices, d)
			}
		}
		sort.Strings(devices)
		for _, d := range devices {
			var fl *floor
			if f, ok := floors[s][d]; ok {
				fl = &f
			}
			if err := e.pullStream(ctx, chain, d, s, files[d][s], fl, author, rep); err != nil {
				return err
			}
		}
		if _, err := e.DB.ExecContext(ctx, `UPDATE sync_scopes SET unread = 0 WHERE scope = ? AND unread = 1`, s); err != nil {
			return err
		}
	}
	// A started scope stays incomplete until every floor of the pinned
	// checkpoint is reached (ADR 0005, section 6); its data is still shown
	// and may be written.
	if err := e.refreshFloors(ctx, head, rep); err != nil {
		return err
	}
	if err := e.floorIncomplete(ctx, ready, rep); err != nil {
		return err
	}
	// §13.3 step 5: retry changes waiting for rows after each round, only in
	// the scopes pulled above: a pending or incomplete scope gets none.
	if len(ready) == 0 {
		return nil
	}
	return e.inTx(ctx, func(tx *sql.Tx) error {
		a := replica.NewApplier(ctx, tx)
		if _, err := a.RetryPending(ready); err != nil {
			return err
		}
		return a.Finish()
	})
}

// verdict of verifying one segment.
type verdict int

const (
	accept verdict = iota
	wait           // §13.2 rules 7, 10, a newer ACL, missing cutoff prefix: not an error
	void           // rules 5, 8 (key), 11 (rights): without authority, passed over (voids.go)
	reject         // rules 1–4, 6 (invalid cutoff/hash), 8, 9: retried, then quarantined
	fatal          // rejected for good without retry (deterministic, not a partial file)
)

type checked struct {
	verdict verdict
	reason  string
	// badValue: rejected for a value the segment's schema version refuses.
	badValue bool
	hdr      *segment.Header
	hash     string
	ops      []op.Op
	// plainSize is the size of the ops of an accepted segment, decrypted and uncompressed.
	plainSize int
	// clockEpoch of the scope in the segment's ACL version (§12).
	clockEpoch uint64
	// cause of a void segment.
	cause voidCause
	// authorized: signature, chain and rights are fine under the selected
	// ACL chain (rules 1 to 5), whatever the verdict.
	authorized bool
	// signed: the stream's device validly signed this very segment, and it
	// connects to the accepted one before it (rules 1 to 4), whatever the
	// verdict. A wrong prev leaves it false: the signature proves who wrote the
	// segment, but the position it has to connect to may be the wrong one.
	signed bool
}

// pullStream processes one stream strictly in seq order (§13.1 steps 2–3).
// fl is the stream's floor of the pinned enrollment checkpoint, or nil: a
// verified segment at its seq with another hash quarantines the stream from
// there with a security warning (ADR 0005, section 7). author is the author
// of the pinned snapshot when it is the scope's base, or "": a segment right
// after its frontier that forks from the header quarantines the stream too
// (baseFork). Void segments are recorded and passed over: the position moves
// only with a segment that counts, and the next sync goes on after the
// recorded run (voids.go).
func (e *Engine) pullStream(ctx context.Context, chain []*acl.Version, device string, s db.Scope, seqs map[uint64]string, fl *floor, author string, rep *Report) error {
	head := chain[len(chain)-1]
	pos, err := e.position(ctx, device, s)
	if err != nil {
		return err
	}

	// ADR 0005 section 7: the pinning admin was beyond the pinned snapshot's
	// header on another branch. The finding is stored first, so that it is
	// never lost behind the quarantine.
	forked, err := e.baseFork(ctx, head, device, s, pos, fl, author, seqs)
	if err != nil {
		return err
	}
	if forked {
		next := pos.seq + 1
		if err := e.baseForked(ctx, s, device, next, author); err != nil {
			return err
		}
		return e.quarantine(ctx, device, s, pos.failures,
			fmt.Sprintf("segment %d: prev is not the pinned snapshot's frontier", next), true)
	}

	// §13.2 rule 6: a device revoked in the latest ACL is accepted only up
	// to its cutoff, and only once the prefix up to the cutoff is present and
	// chains to the cutoff hash.
	runs, err := streamRuns(ctx, e.DB, device, s)
	if err != nil {
		return err
	}
	tail := tailOf(runs, device, pos.seq, pos.hash)
	var cut *acl.Cutoff
	noCutoff := false
	if d := head.Device(device); d != nil && !d.Active() {
		c, ok := d.Cutoff[s]
		switch {
		case !ok && pos.seq > 0:
			if _, next := seqs[pos.seq+1]; next {
				return e.setStatus(ctx, device, s, StatusQuarantined, pos.failures, noCutoffDetail)
			}
			return nil
		case !ok:
			// Regular for a device that never had rw on the scope: its stream
			// ends at 0 if it holds nothing but void segments.
			noCutoff = true
		case pos.seq >= c.Seq || (tail != nil && tail.last == c.Seq && c.Hash != nil && tail.hash == *c.Hash):
			// Also ends a quarantine: revoking a blocked device at its last
			// valid segment is how a blocked stream is recovered (§17.4).
			return e.endStream(ctx, device, s, c.Seq)
		case pos.status == StatusQuarantined:
			return nil
		default:
			// The chain to the cutoff decides, not what was recorded: the void
			// segments up to it are read again and replace the record.
			cut, tail = &c, nil
			v, reason, err := e.checkCutoffPrefix(ctx, pos, c, seqs)
			if err != nil {
				return err
			}
			switch v {
			case wait:
				return e.setStatus(ctx, device, s, StatusWaiting, pos.failures, reason)
			case reject:
				return e.fail(ctx, device, s, pos, reason, false)
			}
		}
	}

	// Without a cutoff the stream is decided anew each time: what stopped it
	// before the revocation may be a file that proves nothing.
	if pos.status == StatusQuarantined && !noCutoff {
		return nil
	}
	// read is the last segment verified: the position, or the end of the run
	// recorded after it.
	read := target{seq: pos.seq, hash: pos.hash}
	if tail != nil {
		read = target{seq: tail.last, hash: tail.hash}
	}
	for {
		next := read.seq + 1
		if cut != nil && next > cut.Seq {
			return e.endStream(ctx, device, s, cut.Seq)
		}
		path, ok := seqs[next]
		if !ok && noCutoff {
			return e.setStatus(ctx, device, s, StatusOK, 0, noSegmentCounts)
		}
		if !ok {
			for q := range seqs {
				if q > next {
					return e.setStatus(ctx, device, s, StatusWaiting, pos.failures,
						fmt.Sprintf("segment %d missing", next))
				}
			}
			if pos.status != StatusOK || pos.failures > 0 {
				return e.setStatus(ctx, device, s, StatusOK, 0, "")
			}
			return nil
		}
		raw, err := e.Tr.Get(ctx, path)
		if errors.Is(err, transport.ErrNotExist) {
			if noCutoff {
				return e.setStatus(ctx, device, s, StatusOK, 0, noSegmentCounts)
			}
			return e.setStatus(ctx, device, s, StatusWaiting, pos.failures, fmt.Sprintf("segment %d vanished", next))
		}
		if err != nil {
			return err
		}
		c, err := e.verify(ctx, chain, device, s, next, read.hash, raw)
		if err != nil {
			return err
		}
		if noCutoff && c.verdict != void {
			// Only a segment the device had the right to write shows that the
			// cutoff is missing. Any other file proves nothing (a folder writer,
			// a file still being synced, a version that cannot give a revoked
			// device rights again): the stream ends before it.
			if c.authorized {
				return e.setStatus(ctx, device, s, StatusQuarantined, pos.failures, noCutoffDetail)
			}
			return e.setStatus(ctx, device, s, StatusOK, 0, noSegmentCounts)
		}
		switch c.verdict {
		case wait:
			return e.setStatus(ctx, device, s, StatusWaiting, pos.failures, c.reason)
		case reject:
			if tail != nil && next == tail.last+1 && e.breaksChain(head, device, s, next, tail.hash, raw) {
				if _, err := e.DB.ExecContext(ctx, `UPDATE sync_void_runs SET chain_broken = 1 WHERE device_id = ? AND scope = ? AND first_seq = ?`,
					device, s, tail.first); err != nil {
					return err
				}
			}
			return e.fail(ctx, device, s, pos, fmt.Sprintf("segment %d: %s", next, c.reason), c.signed)
		case fatal:
			return e.quarantine(ctx, device, s, pos.failures, fmt.Sprintf("segment %d: %s", next, c.reason), c.signed)
		}
		if fl != nil && fl.hash != "" && next == fl.seq && c.hash != fl.hash {
			// Validly signed by device, yet not the segment the pinning admin
			// verified at this seq: device signed two segments at one seq.
			// Stored, so that refreshFloors warns on this and every later sync.
			if err := e.floorForked(ctx, s, device, *fl); err != nil {
				return err
			}
			return e.quarantine(ctx, device, s, pos.failures,
				fmt.Sprintf("segment %d: another hash than the floor of the enrollment checkpoint", next), true)
		}
		read = target{seq: next, hash: c.hash}
		if c.verdict == void {
			if err := e.inTx(ctx, func(tx *sql.Tx) error { return recordVoid(ctx, tx, s, c) }); err != nil {
				return err
			}
			pos.status, pos.failures = StatusOK, 0
			continue
		}
		if err := e.apply(ctx, s, c); err != nil {
			return err
		}
		rep.Applied++
		pos = position{seq: next, hash: c.hash, status: StatusOK}
		// After a restore or a rebuild, the run behind it may be recorded.
		if tail = tailOf(runs, device, pos.seq, pos.hash); tail != nil && cut == nil {
			read = target{seq: tail.last, hash: tail.hash}
		}
	}
}

const (
	// noCutoffDetail is the status of a revoked device's stream that holds
	// segments which cannot count, since its cutoff is missing (§17.4).
	noCutoffDetail = "revoked device without cutoff for this scope"
	// noSegmentCounts is the status of one that holds none (§13.2).
	noSegmentCounts = "revoked; no segment of the stream counts"
)

// endStream ends the stream of a revoked device at its cutoff: what was
// recorded beyond it no longer matters.
func (e *Engine) endStream(ctx context.Context, device string, s db.Scope, cutoff uint64) error {
	if _, err := e.DB.ExecContext(ctx, `DELETE FROM sync_void_runs WHERE device_id = ? AND scope = ? AND first_seq > ?`, device, s, cutoff); err != nil {
		return err
	}
	return e.setStatus(ctx, device, s, StatusOK, 0, "revoked; stream ends at its cutoff")
}

// pinnedBaseAuthor returns the author of the snapshot the pinned enrollment
// checkpoint cp names for scope s when the scope's base is that snapshot,
// and "" otherwise (kind "streams", a replacement, no checkpoint).
func (e *Engine) pinnedBaseAuthor(ctx context.Context, cp *checkpoint.Checkpoint, s db.Scope) (string, error) {
	sc, ok := pinnedScope(cp, s)
	if !ok || sc.Kind != checkpoint.KindSnapshot || sc.Snapshot == nil {
		return "", nil
	}
	var path, hash string
	err := e.DB.QueryRowContext(ctx, `SELECT snapshot, hash FROM sync_scopes WHERE scope = ?`, s).Scan(&path, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil || path != sc.Snapshot.Path || hash != wire.FormatHash(sc.Snapshot.Hash) {
		return "", err
	}
	en, ok := layout.Parse(path)
	if !ok || en.Kind != layout.KindSnapshot {
		return "", nil
	}
	return en.DeviceID, nil
}

// baseFork reports whether the segment right after pos, the pinned
// snapshot's frontier of device's stream of scope s, signed by device in
// head, names another predecessor than the snapshot's header while the floor
// fl lies beyond that frontier (ADR 0005, section 7: the snapshot and the
// pinning admin's position belong to different forks). author is the pinned
// snapshot's author when it is the scope's base, or "". Only a segment
// signed by device counts: a folder writer cannot blame a snapshot author,
// and a file still being synced fails the signature. A revoked device's
// segment beyond its cutoff is never accepted and proves nothing about the
// snapshot. Other files take the usual way of §13.2.
func (e *Engine) baseFork(ctx context.Context, head *acl.Version, device string, s db.Scope, pos position, fl *floor, author string, seqs map[uint64]string) (bool, error) {
	if author == "" || fl == nil || fl.baseSeq == 0 || pos.seq != fl.baseSeq || fl.seq <= fl.baseSeq || pos.status == StatusQuarantined {
		return false, nil
	}
	next := pos.seq + 1
	d := head.Device(device)
	if d == nil {
		return false, nil
	}
	if !d.Active() {
		if c, ok := d.Cutoff[s]; !ok || c.Seq < next {
			return false, nil
		}
	}
	path, ok := seqs[next]
	if !ok {
		return false, nil
	}
	raw, err := e.Tr.GetLimited(ctx, path, segment.MaxFile)
	switch {
	case err != nil && ctx.Err() != nil:
		return false, ctx.Err()
	case err != nil:
		// Gone, too large for a segment or unreadable now: the stream takes
		// the usual way.
		return false, nil
	}
	pub, err := wire.ParsePublicKey(d.SignPub)
	if err != nil {
		return false, nil
	}
	prev, ok := e.linkBack(pub, device, s, next, raw)
	return ok && prev != pos.hash, nil
}

// fail counts a rejection of the next segment and quarantines the stream
// after MaxAttempts consecutive ones (§13.2: a file still being synced
// fails the signature check, so the device retries a few times first). signed
// is as for quarantine.
func (e *Engine) fail(ctx context.Context, device string, s db.Scope, pos position, reason string, signed bool) error {
	failures := pos.failures + 1
	if failures >= e.maxAttempts() {
		return e.quarantine(ctx, device, s, failures, reason, signed)
	}
	return e.setStatus(ctx, device, s, StatusWaiting, failures, "retrying: "+reason)
}

// checkCutoffPrefix verifies that the segments after pos up to the cutoff are
// present and chain to the cutoff hash (§13.2 rule 6). Only the hash chain is
// checked here; every segment is fully verified when it is applied.
func (e *Engine) checkCutoffPrefix(ctx context.Context, pos position, c acl.Cutoff, seqs map[uint64]string) (verdict, string, error) {
	prev := pos.hash
	for q := pos.seq + 1; q <= c.Seq; q++ {
		path, ok := seqs[q]
		if !ok {
			return wait, fmt.Sprintf("revoked device: segment %d up to the cutoff missing", q), nil
		}
		raw, err := e.Tr.Get(ctx, path)
		if errors.Is(err, transport.ErrNotExist) {
			return wait, fmt.Sprintf("revoked device: segment %d up to the cutoff missing", q), nil
		}
		if err != nil {
			return reject, "", err
		}
		f, err := segment.Parse(raw)
		if err != nil {
			return reject, fmt.Sprintf("segment %d: %v", q, err), nil
		}
		h, err := f.SegmentHeader()
		if err != nil {
			return reject, fmt.Sprintf("segment %d: %v", q, err), nil
		}
		if (h.Prev == nil) != (prev == "") || (h.Prev != nil && *h.Prev != prev) {
			return reject, fmt.Sprintf("segment %d does not chain to the accepted prefix", q), nil
		}
		prev = f.Hash()
	}
	if c.Hash == nil || prev != *c.Hash {
		return reject, "stream does not end at the cutoff hash", nil
	}
	return accept, "", nil
}

// verify checks one segment against the rules of §13.2 (all but the cutoffs)
// in the order that section fixes: the first rule that fails decides between
// waiting, void and rejected, so that every device reaches the same verdict.
func (e *Engine) verify(ctx context.Context, chain []*acl.Version, device string, s db.Scope, seq uint64, prevHash string, raw []byte) (*checked, error) {
	head := chain[len(chain)-1]
	authorized, signed := false, false
	no := func(v verdict, format string, args ...any) (*checked, error) {
		return &checked{verdict: v, reason: fmt.Sprintf(format, args...), authorized: authorized, signed: signed}, nil
	}
	f, err := segment.Parse(raw)
	if err != nil {
		return no(reject, "%v", err)
	}
	h, err := f.SegmentHeader()
	if err != nil {
		return no(reject, "%v", err)
	}
	// Rule 1.
	if h.DeviceID != device || h.Scope != s || h.Seq != seq {
		return no(reject, "file name does not match the header")
	}
	// Rule 2.
	if h.ClubID != e.Club.Genesis().ClubID {
		return no(reject, "segment of another club")
	}
	// Rule 3: the key of device_id in the accepted chain; revoked devices
	// stay listed. The ACL validator has checked device_id against sign_pub.
	// The key of a listed device never changes, so the signature is checked
	// before waiting too: a forged file must not look like normal waiting.
	d := head.Device(device)
	if d != nil {
		pub, err := wire.ParsePublicKey(d.SignPub)
		if err != nil {
			return no(reject, "%v", err)
		}
		if err := f.Verify(pub); err != nil {
			return no(reject, "%v", err)
		}
	}
	// Final acceptance needs the ACL chain the segment names (§13.2, last
	// paragraph): its author may know a version this device has not seen, also
	// the one that admits it.
	if h.ACLVersion > head.ACL.Version {
		return no(wait, "waiting for ACL version %d", h.ACLVersion)
	}
	if d == nil {
		return no(reject, "device is not in the ACL")
	}
	// Rule 4.
	if (h.Prev == nil) != (prevHash == "") || (h.Prev != nil && *h.Prev != prevHash) {
		return no(reject, "prev does not match the accepted segment %d", seq-1)
	}
	signed = true
	without := func(reason string) (*checked, error) {
		e.foundVoid(device, s, seq)
		return &checked{verdict: void, reason: "void: " + reason, hdr: h, hash: f.Hash(),
			cause: voidCause{Reason: reason, ACL: h.ACLVersion, Epoch: h.Epoch}}, nil
	}
	// Rule 5.
	v := versionAt(chain, h.ACLVersion)
	if v == nil {
		return no(reject, "there is no ACL version %d", h.ACLVersion)
	}
	if !v.Perm(device, s).CanWrite() {
		return without(VoidNoWrite)
	}
	if h.Epoch != v.Epochs[s] {
		return without(VoidEpoch)
	}
	authorized = true
	// Rule 10, before decrypting: a newer format may not parse.
	if h.Schema > segment.SchemaVersion {
		return no(wait, "schema %d is newer than this app (%d): please update the app", h.Schema, segment.SchemaVersion)
	}
	// Rule 7.
	key, err := e.key(ctx, s, h.Epoch)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return no(wait, "key of %s epoch %d not available", s, h.Epoch)
	}
	// Rule 8. The ACL commits to the key, so every device that has it fails to
	// open the same segments.
	plain, err := f.Open(key, h.Nonce)
	if errors.Is(err, segment.ErrDecrypt) {
		return without(VoidKey)
	}
	if err != nil {
		return no(reject, "%v", err)
	}
	ops, err := segment.DecodeOps(plain)
	if err != nil {
		return no(reject, "%v", err)
	}
	// Rule 9.
	if len(ops) == 0 {
		return no(reject, "empty segment")
	}
	// Rule 9, values: by the rules of the segment's schema version, so before
	// upcasting. The verdict depends on nothing else, in particular not on
	// whether a value would be written, lose or wait on this device.
	for i := range ops {
		if err := replica.CheckValues(h.Schema, ops[i].T, ops[i].Set); err != nil {
			return &checked{verdict: reject, reason: err.Error(), badValue: true, authorized: true, signed: true}, nil
		}
	}
	ops, err = upcastOps(h.Schema, ops)
	if err != nil {
		return no(reject, "%v", err)
	}
	purge := ""
	for i := range ops {
		// Rule 11: the allowlist and admitted forms of purges are those of
		// the segment's schema version, not of this app's.
		if err := replica.Validate(ctx, e.DB, h.Schema, s, &ops[i]); err != nil {
			if errors.Is(err, replica.ErrInvalidPurge) {
				return no(fatal, "%v", err)
			}
			if errors.Is(err, replica.ErrInvalidValue) {
				// Valid as written, but not after upcasting: the upcaster of
				// this app lacks a case. The author did nothing wrong.
				return no(wait, "%v: this app version cannot store it: please update the app", err)
			}
			if errors.Is(err, replica.ErrInvalidOp) {
				return no(reject, "%v", err)
			}
			// Of the database or the context: it says nothing about the segment.
			return nil, err
		}
		if ops[i].Purge != nil && purge == "" {
			purge = ops[i].T
		}
	}
	// Rule 8, HLC range; and §12: ops ordered by ascending HLC.
	if ops[0].HLC != h.HLCMin || ops[len(ops)-1].HLC != h.HLCMax {
		return no(reject, "hlc_min/hlc_max do not match the ops")
	}
	for i := 1; i < len(ops); i++ {
		if ops[i].HLC <= ops[i-1].HLC {
			return no(reject, "ops are not in ascending HLC order")
		}
	}
	// Rule 11: a purge also needs rw on admin in the segment's ACL version,
	// besides rw on the scope (rule 5). Last, so that a segment with invalid
	// content is refused, whoever wrote it.
	if purge != "" && !v.IsAdmin(device) {
		return without(VoidPurge)
	}
	// A valid purge waits while application is gated (applyPurges): only
	// after every other check, so that an invalid segment is still refused.
	if purge != "" && !applyPurges {
		return no(wait, "purge on %s: this version does not apply purges yet: please update the app", purge)
	}
	return &checked{verdict: accept, hdr: h, hash: f.Hash(), ops: ops, plainSize: len(plain), clockEpoch: v.ClockEpochs[s], authorized: true}, nil
}

// apply applies an accepted segment in one transaction (§13.3): every op by
// LWW against the field clocks, pending ops for missing rows, history,
// uniqueness checks, the new stream position, and the HLC receive rule (§12).
func (e *Engine) apply(ctx context.Context, s db.Scope, c *checked) error {
	return e.inTx(ctx, func(tx *sql.Tx) error {
		return e.applyIn(ctx, tx, s, c)
	})
}

// applyIn applies an accepted segment as apply does, in tx.
func (e *Engine) applyIn(ctx context.Context, tx *sql.Tx, s db.Scope, c *checked) error {
	if err := applyOps(ctx, tx, s, c); err != nil {
		return err
	}
	if err := setPosition(ctx, tx, c.hdr.DeviceID, s, c.hdr.Seq, c.hash, StatusOK, ""); err != nil {
		return err
	}
	// It can only have been recorded as void under another branch of the ACL.
	if err := dropRunsAt(ctx, tx, c.hdr.DeviceID, s, c.hdr.Seq, c.hdr.Seq); err != nil {
		return err
	}
	if err := floorApplied(ctx, tx, s, c.hdr.DeviceID, c.hdr.Seq, c.hash); err != nil {
		return err
	}
	return e.observe(ctx, tx, c.hdr.DeviceID, c.hdr.HLCMax)
}

// applyOps applies the changes of an accepted segment in tx and records them
// in the history. It leaves the stream's position alone.
func applyOps(ctx context.Context, tx *sql.Tx, s db.Scope, c *checked) error {
	a := replica.NewApplier(ctx, tx)
	for _, o := range c.ops {
		ch := replica.FromOp(o, c.clockEpoch, c.hdr.DeviceID)
		// Every applied purge op is listed (ADR 0004 section 2.1),
		// from the row as it is just before the purge.
		if o.Purge != nil {
			if err := replica.RecordPurgeOp(ctx, tx, s, ch); err != nil {
				return err
			}
		}
		res, err := a.Apply(ch)
		if err != nil {
			return err
		}
		if res.Pending != "" {
			if err := replica.AddPending(ctx, tx, s, ch, res.Pending); err != nil {
				return err
			}
		}
		if err := addHistory(ctx, tx, s, c.hdr.DeviceID, c.hdr.Seq, c.clockEpoch, o); err != nil {
			return err
		}
	}
	return a.Finish()
}

// observe applies the receive rule of §12: the local clock follows a
// received HLC unless it lies more than MAX_DRIFT ahead of the wall clock;
// then the author gets a clock warning. Acceptance does not depend on it.
func (e *Engine) observe(ctx context.Context, tx *sql.Tx, device, received string) error {
	r, err := hlc.Parse(received)
	if err != nil {
		return err
	}
	var stored string
	if err := tx.QueryRowContext(ctx, `SELECT hlc FROM sync_device WHERE id = 1`).Scan(&stored); err != nil {
		return err
	}
	last, err := hlc.Parse(stored)
	if err != nil {
		return err
	}
	clock := hlc.NewWithSource(last, e.Now, nil)
	if !clock.Observe(r) {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO sync_clock_warnings (device_id, hlc) VALUES (?, ?)
			 ON CONFLICT (device_id) DO UPDATE SET hlc = MAX(hlc, excluded.hlc),
			   seen_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`, device, received)
		return err
	}
	if clock.Last() != last {
		_, err := tx.ExecContext(ctx, `UPDATE sync_device SET hlc = ? WHERE id = 1`, clock.Last().String())
		return err
	}
	return nil
}

// sortedScopes returns scopes in registry order.
func sortedScopes(set []db.Scope) []db.Scope {
	var out []db.Scope
	for _, s := range db.Scopes {
		if slices.Contains(set, s) {
			out = append(out, s)
		}
	}
	return out
}
