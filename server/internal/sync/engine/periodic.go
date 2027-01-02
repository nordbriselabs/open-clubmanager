package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Thresholds of periodic snapshots (§15.1 "Periodic snapshots", ADR 0004
// section 7). Engine.SnapshotSegments and Engine.SnapshotAge override them.
const (
	// DefaultSnapshotSegments: a scope is due when more segments than this
	// were accepted since its newest valid snapshot.
	DefaultSnapshotSegments = 1000
	// DefaultSnapshotAge: a scope is also due when its newest valid snapshot
	// is at least this old (by its HLC) and a segment was accepted since.
	DefaultSnapshotAge = 30 * 24 * time.Hour
)

func (e *Engine) snapshotLimit() int {
	if e.SnapshotSegments > 0 {
		return e.SnapshotSegments
	}
	return DefaultSnapshotSegments
}

func (e *Engine) snapshotAge() time.Duration {
	if e.SnapshotAge > 0 {
		return e.SnapshotAge
	}
	return DefaultSnapshotAge
}

// parseSnapshotScope returns the scope of a snapshot path.
func parseSnapshotScope(p string) (db.Scope, bool) {
	en, ok := layout.Parse(p)
	if !ok || en.Kind != layout.KindSnapshot {
		return "", false
	}
	return en.Scope, true
}

// snapSeen is what the periodic check learned about one snapshot file, so
// that a file is decrypted and checked once per ACL head, not on every sync.
type snapSeen struct {
	hash string   // complete-file hash the result belongs to
	head [32]byte // hash of the ACL head it was checked under
	lost string   // the versions outside the chain known then (knownBranches)
	// valid: the snapshot passes every check of §15.1.
	valid bool
	// invalid: it fails one of them (snapInvalid). One that is neither cannot be
	// used or judged now.
	invalid bool
	// revokedAt is set for a snapshot signed by its author, who was allowed
	// to author it in the ACL version it names but no longer is in the head
	// (ADR 0004 section 7, "Replacement after an ACL change"): the first ACL
	// version after the named one in which the author lost that right. It is
	// 0 otherwise.
	revokedAt uint64
	// unchecked is set for a snapshot of a possibly lost branch with a covered
	// segment that cannot be checked (snapUnchecked).
	unchecked bool
	// acl is the ACL version a valid snapshot names.
	acl     uint64
	hlc     string
	streams map[string]segment.Frontier
	// marks holds the ["*"] purge marks of a valid snapshot by table and key.
	marks map[markRef]bool
}

type markRef struct{ table, pk string }

// periodicSnapshots writes, after a sync run, a snapshot of every scope that
// is due (snapshotDue) or owed (owedSnapshot) and that this device may author (ADR 0004 section 6:
// active, rw on admin and rw on the scope in the head, which the snapshot
// names). It runs only from a state that is derived from verified stream
// prefixes alone: no file of this device waits for upload (its frontier
// segments are in the folder), the scope's starting state is present, its
// rebuild is not pending, its base is not due to be checked (which rep.Incomplete
// lacks if replaceBases failed), it is not marked as unverified (snapshotKey), it is
// complete (floors reached), no stream of it waits or is quarantined for another
// reason than a segment of a lost branch of the ACL (streamsStop), and its outbox
// is empty (writePeriodic). A sync blocked after a restore never gets here. The
// scopes written are added to rep.Snapshots; the caller uploads them. A scope whose
// state is too large for a snapshot is passed over, and remembered (oversize.go).
func (e *Engine) periodicSnapshots(ctx context.Context, chain []*acl.Version, rep *Report) error {
	head := chain[len(chain)-1]
	self := e.self()
	unchecked, err := DueBaseScopes(ctx, e.DB)
	if err != nil {
		return err
	}
	for _, s := range readable(head, self) {
		if slices.Contains(rep.Incomplete, s) || slices.Contains(unchecked, s) {
			continue
		}
		key, err := e.snapshotKey(ctx, chain, s, len(rep.Snapshots) > 0)
		if err != nil {
			return err
		}
		if key == nil {
			continue
		}
		owed, err := e.owedSnapshot(ctx, s)
		if err != nil {
			return err
		}
		due := owed
		if !due {
			if due, err = e.snapshotDue(ctx, chain, s); err != nil {
				return err
			}
		}
		if !due {
			// An interrupted approval may still need one, and would try on every sync.
			if awaited, err := e.startAwaited(ctx, head, s); err != nil {
				return err
			} else if awaited {
				continue
			}
			if err := forgetOversize(ctx, e.DB, s); err != nil {
				return err
			}
			continue
		}
		now, err := e.oversizeState(ctx, s)
		if err != nil {
			return err
		}
		if still, err := e.stillOversize(ctx, s, now, uint64(e.snapshotLimit())); err != nil {
			return err
		} else if still {
			continue
		}
		settled, err := e.settledState(ctx, chain, s)
		if err != nil {
			return err
		}
		wrote, err := e.writePeriodic(ctx, chain, s, key, settled, snapWrite{again: owed})
		if errors.Is(err, replica.ErrSnapshotTooLarge) {
			if err := e.rememberOversize(ctx, s, now); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if wrote {
			rep.Snapshots = append(rep.Snapshots, s)
		}
	}
	return nil
}

// snapshotKey returns the key to write a snapshot of scope s with, or nil when
// this device may not write one or its state does not allow it now (see
// periodicSnapshots; that the scope is complete is left to the caller). With
// wrote set, the files waiting for upload are snapshots of the same run.
func (e *Engine) snapshotKey(ctx context.Context, chain []*acl.Version, s db.Scope, wrote bool) ([]byte, error) {
	head := chain[len(chain)-1]
	self := e.self()
	if !head.IsAdmin(self) || !head.Perm(self, s).CanWrite() {
		return nil, nil
	}
	// The local state holds the ops of this device's own segments, also of
	// those that are void: until these are sent again (settleOwn) it must not
	// become a snapshot (ADR 0010, section 2).
	// Nor must one that lacks some of them after a restore (readBack), nor one that
	// nobody verified (scopemarks.go).
	var queued, base, blocked int
	if err := e.DB.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM sync_uploads), (SELECT COUNT(*) FROM sync_scopes WHERE scope = ?1),
		   (SELECT COUNT(*) FROM sync_rebuild_pending WHERE scope = ?1)
		   + (SELECT COUNT(*) FROM sync_void_runs v WHERE v.scope = ?1 AND v.device_id = ?2 AND NOT `+settledRun+`)
		   + (SELECT COUNT(*) FROM sync_streams s WHERE s.scope = ?1 AND s.device_id = ?2 AND `+missingOwn+`)
		   + (SELECT COUNT(*) FROM sync_scope_marks WHERE scope = ?1 AND mark IS NOT NULL)`,
		s, self).Scan(&queued, &base, &blocked); err != nil {
		return nil, err
	}
	if (queued > 0 && !wrote) || base == 0 || blocked > 0 {
		return nil, nil
	}
	// Nor one nobody looked at for changes it lacks below its positions (fillBelow).
	if st, err := e.filledState(ctx, chain, s); err != nil || !st.done {
		return nil, err
	}
	// A stream that waits or is quarantined stops the snapshot, unless only a
	// segment of a lost branch of the ACL holds it (lostblock.go).
	if stop, err := e.streamsStop(ctx, chain, s); err != nil || stop {
		return nil, err
	}
	return e.key(ctx, s, head.Epochs[s])
}

// maxOwnPinAge is the age from which on an own snapshot is not pinned any more
// in place of newer ones that cannot be checked: far below the 90 days after
// which compaction may delete what a newer one covers (ADR 0010, section 4).
const maxOwnPinAge = 30 * 24 * time.Hour

// writeToPin writes and uploads a snapshot of scope s for an approval that
// cannot pin one of those in the folder (pinNewest). It lies behind the HLC
// after, if that is not "". It returns false when this device cannot vouch for
// its state of the scope now (settledState) or may not write a snapshot of it,
// or when its HLC, or after, runs so far ahead of its wall clock that pinNewest
// would not take the snapshot. With dry set it writes no snapshot, and returns
// whether every check before that passes. If the state is too large for a snapshot,
// the error is a replica.SnapshotTooLargeError, and that is remembered (oversize.go),
// also with dry set.
func (e *Engine) writeToPin(ctx context.Context, chain []*acl.Version, s db.Scope, after string, dry bool) (bool, error) {
	var clock string
	if err := e.DB.QueryRowContext(ctx, `SELECT hlc FROM sync_device WHERE id = 1`).Scan(&clock); err != nil {
		return false, err
	}
	if ts, err := hlc.Parse(max(clock, after)); err != nil || ts.Time().After(e.Now().Add(hlc.MaxDrift)) {
		return false, err
	}
	open, err := UnreachedFloorScopes(ctx, e.DB)
	if err != nil || slices.Contains(open, s) {
		return false, err
	}
	// Such a base may hold effects that nothing shows (baserecheck.go).
	due, err := DueBaseScopes(ctx, e.DB)
	if err != nil || slices.Contains(due, s) {
		return false, err
	}
	key, err := e.snapshotKey(ctx, chain, s, false)
	if err != nil || key == nil {
		return false, err
	}
	// An approval that was interrupted is tried again on every sync (ResumeApprovals), and
	// ends with its dry run if the state is too large.
	now, err := e.oversizeState(ctx, s)
	if err != nil {
		return false, err
	}
	if still, err := e.stillOversize(ctx, s, now, 0); err != nil {
		return false, err
	} else if still {
		return false, &replica.SnapshotTooLargeError{Scope: s}
	}
	settled, err := e.settledState(ctx, chain, s)
	if err != nil || settled == nil {
		return false, err
	}
	wrote, err := e.writePeriodic(ctx, chain, s, key, settled, snapWrite{again: true, after: after, dry: dry})
	if errors.Is(err, replica.ErrSnapshotTooLarge) {
		if err := e.rememberOversize(ctx, s, now); err != nil {
			return false, err
		}
	}
	if err != nil || !wrote || dry {
		return wrote && err == nil, err
	}
	// A failed upload stays queued: the next sync repeats it.
	_, err = replica.Upload(ctx, e.DB, e.Tr)
	return err == nil, err
}

// snapshotDue reports whether scope s needs a new snapshot (§15.1 "Periodic
// snapshots"): counted from the newest valid snapshot of the scope in the
// folder, by any admin, either more than SnapshotSegments segments were
// accepted since (the sum over streams of this device's position minus the
// snapshot's frontier), or the snapshot is at least SnapshotAge old by its
// HLC and a segment was accepted since, or this device holds a purge mark
// the snapshot lacks (a purge applied here, written or received). A scope
// without any valid snapshot is due, and so is one with a newer snapshot
// that became invalid because its author lost the right to author it, as
// long as the newest valid snapshot names an ACL version before the one in
// which that author lost it (a replacement names a later one, so a revoked
// device cannot make the scope due again with further files). A snapshot
// file whose HLC lies more than hlc.MaxDrift ahead of the wall clock is
// not counted as newer: it is skipped here. While a newer snapshot cannot be
// checked (snapUnchecked), a scope is also due until the folder holds a
// usable one of this device that names the head: two admin devices that cannot
// check each other's would otherwise write snapshots in turn for ever.
//
// With a floor (snapshotFloor), a scope without a valid snapshot from it on is due:
// the corrected one is gone or no longer usable. One of this device from before may be
// incomplete, and another device may have started from that one. A new one lies after
// the floor and was valid when written, so the scope is not due again next time.
func (e *Engine) snapshotDue(ctx context.Context, chain []*acl.Version, s db.Scope) (bool, error) {
	cands, err := e.snapshotFiles(ctx, s)
	if err != nil {
		return false, err
	}
	if e.seen == nil {
		e.seen = map[string]snapSeen{}
	}
	listed := map[string]bool{}
	for _, c := range cands {
		listed[c.path] = true
	}
	for p := range e.seen {
		if sc, ok := parseSnapshotScope(p); ok && sc == s && !listed[p] {
			delete(e.seen, p)
		}
	}
	floor, err := e.snapshotFloor(ctx, e.DB, s)
	if err != nil {
		return false, err
	}
	latest := e.Now().Add(hlc.MaxDrift)
	// newest is the newest valid one, and ahead the newest valid one of this
	// device that lies ahead of the clock, looked for only with a floor.
	var newest, ahead *snapSeen
	var revokedAt uint64
	unchecked := false
	for i := len(cands) - 1; i >= 0 && newest == nil; i-- {
		c := cands[i]
		if c.en.HLC < floor {
			// Nor does any older one count, unless the corrected one only lies ahead
			// of the clock.
			break
		}
		if ts, err := hlc.Parse(c.en.HLC); err != nil || ts.Time().After(latest) {
			if err == nil && floor != "" && ahead == nil && c.en.DeviceID == e.self() {
				if ahead, err = e.seeSnapshot(ctx, chain, c); err != nil {
					return false, err
				}
				if ahead != nil && !ahead.valid {
					ahead = nil
				}
			}
			continue
		}
		seen, err := e.seeSnapshot(ctx, chain, c)
		if err != nil {
			return false, err
		}
		switch {
		case seen == nil:
		case seen.valid:
			newest = seen
		case seen.unchecked:
			// Approvals then need a usable snapshot of this device (pinNewest):
			// below, the scope is due until there is one.
			unchecked = true
		case seen.revokedAt > 0:
			revokedAt = max(revokedAt, seen.revokedAt)
		}
	}
	if newest == nil {
		// Otherwise every change would bring another one ahead of the clock.
		newest = ahead
	}
	if newest == nil || newest.acl < revokedAt {
		return true, nil
	}
	if unchecked {
		mine := false
		for _, c := range cands {
			if mine || c.en.DeviceID != e.self() || e.superseded(c.en, floor) {
				continue
			}
			seen, err := e.seeSnapshot(ctx, chain, c)
			if err != nil {
				return false, err
			}
			mine = seen != nil && seen.valid && seen.acl == uint64(len(chain))
		}
		if !mine {
			return true, nil
		}
	}

	rows, err := e.DB.QueryContext(ctx, `SELECT device_id, seq FROM sync_streams WHERE scope = ?`, s)
	if err != nil {
		return false, err
	}
	var since uint64
	for rows.Next() {
		var d string
		var seq uint64
		if err := rows.Scan(&d, &seq); err != nil {
			rows.Close()
			return false, err
		}
		if fr := newest.streams[d].Seq; seq > fr {
			since += seq - fr
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	if since > uint64(e.snapshotLimit()) {
		return true, nil
	}
	ts, err := hlc.Parse(newest.hlc)
	if err != nil {
		return false, err
	}
	if since > 0 && e.Now().Sub(ts.Time()) >= e.snapshotAge() {
		return true, nil
	}
	return e.newMarks(ctx, s, newest.marks)
}

// newMarks reports whether this device holds a ["*"] purge mark on a table
// of scope s that is not in marks.
func (e *Engine) newMarks(ctx context.Context, s db.Scope, marks map[markRef]bool) (bool, error) {
	for _, t := range db.SyncedTables {
		if t.Scope != s {
			continue
		}
		rows, err := e.DB.QueryContext(ctx, `SELECT pk FROM sync_field_clock WHERE tbl = ? AND col = ? AND purged = 1`, t.Name, replica.PurgeAll)
		if err != nil {
			return false, err
		}
		found := false
		for rows.Next() {
			var pk string
			if err := rows.Scan(&pk); err != nil {
				rows.Close()
				return false, err
			}
			if !marks[markRef{t.Name, pk}] {
				found = true
				break
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return false, err
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

// seeSnapshot checks one snapshot file for snapshotDue, or returns what an
// earlier run learned about the same bytes under the same ACL head, with the same
// lost versions known. It returns nil for a file that vanished.
func (e *Engine) seeSnapshot(ctx context.Context, chain []*acl.Version, c snapshotFile) (*snapSeen, error) {
	head := chain[len(chain)-1]
	raw, err := e.get(ctx, c.path)
	if errors.Is(err, transport.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	hash := wire.Hash(raw)
	lost, err := e.knownBranches(ctx)
	if err != nil {
		return nil, err
	}
	if seen, ok := e.seen[c.path]; ok && seen.hash == hash && seen.head == head.Sum && seen.lost == lost {
		return &seen, nil
	}
	b, issue, err := e.checkSnapshot(ctx, chain, c.en, raw)
	if err != nil {
		return nil, err
	}
	seen := snapSeen{hash: hash, head: head.Sum, lost: lost, invalid: issue == snapInvalid}
	if issue == snapOK {
		seen.valid, seen.acl, seen.hlc, seen.streams = true, b.hdr.ACLVersion, b.hdr.HLC, b.hdr.Streams
		seen.marks = map[markRef]bool{}
		for i := range b.state.Rows {
			r := &b.state.Rows[i]
			if _, ok := r.PurgeMark(); ok {
				seen.marks[markRef{r.T, op.EncodePK(r.PK)}] = true
			}
		}
	} else {
		seen.revokedAt = authorRevoked(chain, raw)
	}
	if issue == snapUnchecked {
		// Not cached: the missing segment may still arrive.
		seen.unchecked = true
		return &seen, nil
	}
	e.seen[c.path] = seen
	return &seen, nil
}

// authorRevoked returns, for a snapshot raw signed by its author, who was
// allowed to author it in the ACL version it names (active, rw on admin and
// on the scope) and is no longer in the head of chain, the first ACL version
// after the named one in which the author lost that right. It returns 0 for
// any other file.
func authorRevoked(chain []*acl.Version, raw []byte) uint64 {
	head := chain[len(chain)-1]
	f, err := segment.Parse(raw)
	if err != nil {
		return 0
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		return 0
	}
	allowed := func(v *acl.Version) bool {
		return v.IsAdmin(h.DeviceID) && v.Perm(h.DeviceID, h.Scope).CanWrite()
	}
	v := versionAt(chain, h.ACLVersion)
	if v == nil || !allowed(v) || allowed(head) {
		return 0
	}
	d := head.Device(h.DeviceID)
	if d == nil {
		return 0
	}
	if pub, err := wire.ParsePublicKey(d.SignPub); err != nil || f.Verify(pub) != nil {
		return 0
	}
	for n := h.ACLVersion + 1; n <= uint64(len(chain)); n++ {
		if !allowed(versionAt(chain, n)) {
			return n
		}
	}
	return 0
}

// snapWrite says how writePeriodic writes a snapshot.
type snapWrite struct {
	// again: also if the folder holds one that says the same (wroteSame).
	again bool
	// after is an HLC the snapshot has to lie behind, or "".
	after string
	// dry: write nothing, but return whether the checks before that pass.
	dry bool
}

// writePeriodic writes a snapshot of scope s from the local state, in one
// transaction: its frontiers are this device's stream positions of the
// scope (snapshotFrontiers), its HLC a new tick of the device clock, its
// ACL version the head and its epoch the head's. It writes nothing, and
// returns false, while the outbox holds changes of the scope (the local
// state then has changes that are in no segment), when a frontier is not
// allowed, while purges are gated and the state holds one, or when the state
// holds an invalid value (Snapshot.CheckValues) or a waiting change with a value
// without a field clock (Snapshot.CheckClocks): no device of this version
// would use the snapshot. It also writes none that this device would not use
// itself after an ACL fork (branchSnapshot) or for another reason
// (wouldBeValid), and, unless how.again is set, none
// while a snapshot it wrote before with the same frontiers and ACL version is
// in the folder (wroteSame): another one would say the same, whatever keeps that
// one from counting, unless it is invalid, and the scope would be due again on
// every sync. settled is the
// result of settledState: if set, a snapshot over void segments needs no
// replay, and it is recorded as an own one with its upload. If the state is complete
// (completeState), so is the snapshot, and that is remembered too. Nothing is written
// either if the head of chain is no longer the accepted version: a device
// removed since has its key. If the state does not fit into a snapshot file, the error
// is a replica.SnapshotTooLargeError, and nothing is changed.
func (e *Engine) writePeriodic(ctx context.Context, chain []*acl.Version, s db.Scope, key []byte, settled *ownBase, how snapWrite) (bool, error) {
	head := chain[len(chain)-1]
	read := func(tx *sql.Tx) (map[string]segment.Frontier, *replica.Snapshot, error) {
		var unsent int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_outbox WHERE scope = ? AND taken_back != ?`, s, replica.OutboxEmpty).Scan(&unsent); err != nil || unsent > 0 {
			return nil, nil, err
		}
		streams, ok, err := snapshotFrontiers(ctx, tx, head, s)
		if err != nil || !ok {
			return nil, nil, err
		}
		// The own stream's row is the last segment written, which may be void.
		if fr, ok := streams[e.self()]; ok {
			if fr, err = e.lastCounting(ctx, tx, s, fr); err != nil {
				return nil, nil, err
			}
			if streams[e.self()] = fr; fr.Seq == 0 {
				delete(streams, e.self())
			}
		}
		state, err := replica.ReadState(ctx, tx, s)
		if err != nil || (!applyPurges && state.HasPurges()) {
			return nil, nil, err
		}
		if state.CheckValues() != nil {
			// Kept from before the check of §13.2 rule 9: no device would use
			// the snapshot.
			return nil, nil, nil
		}
		if state.CheckClocks() != nil {
			// The change stays in sync_pending: the scope gets its snapshot once
			// the row it waits for is there.
			return nil, nil, nil
		}
		return streams, state, nil
	}
	// The checks need the folder and the database outside the transaction that
	// writes. No other sync runs meanwhile, so the streams stay as they are.
	var checked map[string]segment.Frontier
	var state *replica.Snapshot
	if err := e.inTx(ctx, func(tx *sql.Tx) (err error) {
		checked, state, err = read(tx)
		return err
	}); err != nil || state == nil {
		return false, err
	}
	// Without a file there is no hash; the frontiers fix the state as well, as
	// no change waits in the outbox. So a proof that fails is not repeated on
	// every sync.
	id, err := json.Marshal(checked)
	if err != nil {
		return false, err
	}
	next := &base{hash: "unwritten " + string(s) + string(id), state: state, settled: settled, hdr: &segment.SnapshotHeader{
		DeviceID: e.self(), Scope: s, Epoch: head.Epochs[s], ACLVersion: head.ACL.Version, Streams: checked}}
	issue, err := e.branchSnapshot(ctx, chain, next, snapUse{})
	if err != nil || issue != snapOK {
		return false, err
	}
	if !how.again {
		if same, err := e.wroteSame(ctx, chain, s, checked); err != nil || same {
			return false, err
		}
	}
	// An invalid one does not count as the same, nor does a failed approval or a debt
	// ask for that. So this one has to be valid, or each sync would add another.
	if ok, err := e.wouldBeValid(ctx, s, checked, state); err != nil || !ok {
		return false, err
	}
	if how.dry {
		return true, nil
	}
	complete, err := e.completeState(ctx, chain, s, checked)
	if err != nil {
		return false, err
	}
	wrote := false
	err = e.inTx(ctx, func(tx *sql.Tx) error {
		if ok, err := onHead(ctx, tx, head.Hash()); err != nil || !ok || !isKeyOf(head, s, key) {
			return err
		}
		streams, state, err := read(tx)
		if err != nil || state == nil || !sameFrontiers(streams, checked) {
			return err
		}
		floor, err := e.snapshotFloor(ctx, tx, s)
		if err != nil {
			return err
		}
		if err := raiseClockTo(ctx, tx, max(floor, how.after)); err != nil {
			return err
		}
		ts, err := e.tick(ctx, tx)
		if err != nil {
			return err
		}
		dev := e.Club.Device()
		path, hash, err := replica.QueueSnapshot(ctx, tx, replica.SnapshotSpec{
			ClubID: e.Club.Genesis().ClubID, DeviceID: dev.ID, Sign: dev.Sign, Scope: s,
			Epoch: head.Epochs[s], Key: key, ACLVersion: head.ACL.Version, HLC: ts, Streams: streams,
			Limits: e.snapshotSize,
		}, state)
		if err != nil {
			return err
		}
		if err := forgetOversize(ctx, tx, s); err != nil {
			return err
		}
		if settled != nil {
			if err := recordOwnSnapshot(ctx, tx, head, s, path, hash, next.assumed, next.rests); err != nil {
				return err
			}
		}
		if complete {
			if err := rememberComplete(ctx, tx, head, s, path, hash); err != nil {
				return err
			}
		}
		// This one holds what was read back (owedSnapshot): snapshotKey lets none
		// be written while own changes are missing. Until it is in the folder,
		// the file in sync_uploads stands for the debt (queuedSnapshot). From then
		// on the own ones from before it do not count (snapshotFloor).
		if _, err := tx.ExecContext(ctx, `UPDATE sync_streams SET snapshot_owed = 0, snapshot_floor = MAX(snapshot_floor, ?)
			WHERE device_id = ? AND scope = ? AND snapshot_owed = 1`, ts.String(), dev.ID, s); err != nil {
			return err
		}
		wrote = true
		return nil
	})
	return wrote, err
}

// wroteSame reports whether the folder holds a snapshot of scope s signed by
// this device that names the head of chain and the frontiers streams. One from
// before the floor (snapshotFloor) does not count, and neither does an invalid one:
// for its content, or as it was written on a lost branch of the ACL, whose version
// has the same number as the head. Any other counts, whatever keeps it from being
// used, like a segment it covers that cannot be checked.
func (e *Engine) wroteSame(ctx context.Context, chain []*acl.Version, s db.Scope, streams map[string]segment.Frontier) (bool, error) {
	floor, err := e.snapshotFloor(ctx, e.DB, s)
	if err != nil {
		return false, err
	}
	cands, err := e.snapshotFiles(ctx, s)
	if err != nil {
		return false, err
	}
	for _, c := range cands {
		if c.en.DeviceID != e.self() || e.superseded(c.en, floor) {
			continue
		}
		raw, err := e.get(ctx, c.path)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		h := e.signedSnapshot(chain, c.en, raw)
		if h == nil || h.ACLVersion != uint64(len(chain)) || !sameFrontiers(h.Streams, streams) {
			continue
		}
		if seen, err := e.seeSnapshot(ctx, chain, c); err != nil {
			return false, err
		} else if seen != nil && !seen.invalid {
			return true, nil
		}
	}
	return false, nil
}

// wouldBeValid makes the checks of examineSnapshot that a snapshot of state with the
// frontiers streams can still fail after those of writePeriodic: its size (the error is a
// replica.SnapshotTooLargeError), its content, and the segment files at its frontiers,
// which may have been replaced in the folder.
func (e *Engine) wouldBeValid(ctx context.Context, s db.Scope, streams map[string]segment.Frontier, state *replica.Snapshot) (bool, error) {
	for d, fr := range streams {
		if other, err := e.otherSegment(ctx, d, s, fr); err != nil || other {
			return false, err
		}
	}
	plain, err := state.Encode()
	if err != nil {
		return false, err
	}
	if err := replica.CheckSnapshotSize(s, e.snapshotSize, plain); err != nil {
		return false, err
	}
	_, err = replica.DecodeSnapshot(ctx, e.DB, segment.SchemaVersion, s, plain)
	if errors.Is(err, replica.ErrInvalidOp) {
		return false, nil
	}
	return err == nil, err
}

// sameFrontiers reports whether a and b name the same positions; a missing
// frontier counts as 0.
func sameFrontiers(a, b map[string]segment.Frontier) bool {
	if !covers(a, b) || !covers(b, a) {
		return false
	}
	for d, fr := range a {
		if frontierHash(fr) != frontierHash(b[d]) {
			return false
		}
	}
	return true
}

// snapshotFrontiers returns the frontiers of a snapshot of scope s: the
// position and hash of every stream of the scope this device holds,
// including its own. It returns false if one is not allowed in a snapshot
// under head (§15.1): a stream of a device the head does not list, or of a
// revoked device beyond its cutoff (any position without a cutoff for the
// scope), or at its cutoff with another hash.
func snapshotFrontiers(ctx context.Context, tx *sql.Tx, head *acl.Version, s db.Scope) (map[string]segment.Frontier, bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT device_id, seq, COALESCE(hash, '') FROM sync_streams WHERE scope = ? AND seq > 0`, s)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := map[string]segment.Frontier{}
	for rows.Next() {
		var d, hash string
		var seq uint64
		if err := rows.Scan(&d, &seq, &hash); err != nil {
			return nil, false, err
		}
		dev := head.Device(d)
		if dev == nil || hash == "" {
			return nil, false, nil
		}
		if !dev.Active() {
			c, ok := dev.Cutoff[s]
			if !ok || seq > c.Seq || (seq == c.Seq && (c.Hash == nil || *c.Hash != hash)) {
				return nil, false, nil
			}
		}
		out[d] = segment.Frontier{Seq: seq, Hash: &hash}
	}
	return out, true, rows.Err()
}

// tick advances the device's persisted HLC (§12) in tx for a local event.
func (e *Engine) tick(ctx context.Context, tx *sql.Tx) (hlc.Timestamp, error) {
	var stored string
	if err := tx.QueryRowContext(ctx, `SELECT hlc FROM sync_device WHERE id = 1`).Scan(&stored); err != nil {
		return hlc.Timestamp{}, err
	}
	last, err := hlc.Parse(stored)
	if err != nil {
		return hlc.Timestamp{}, err
	}
	ts := hlc.NewWithSource(last, e.Now, time.Sleep).Now()
	if _, err := tx.ExecContext(ctx, `UPDATE sync_device SET hlc = ? WHERE id = 1`, ts.String()); err != nil {
		return hlc.Timestamp{}, err
	}
	return ts, nil
}
