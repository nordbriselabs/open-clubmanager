package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// outboxEntry is one row of sync_outbox.
type outboxEntry struct {
	id         int64
	scope      db.Scope
	clockEpoch uint64
	op         op.Op
	raw        string
	taken      int // replica.OutboxOwn and so on
	// from is the own void segment that holds all of a change taken back, or 0.
	from uint64
	// beforeLeft: it was made before this device last left a branch of the ACL.
	beforeLeft bool
	// confirmed and left, of a final erasure: sync_outbox.purge_acl, or "", and
	// purge_left, or nil.
	confirmed string
	left      map[string]string
	rawLeft   sql.NullString // left as it is stored
	// spent:a final erasure that is never sent (confirmationSpent, or noted before).
	// Only readMarkedOutbox sets it.
	spent bool
	// erased: it holds values the person erased for good before it was sent
	// (sync_erased_changes), or a rebuild would give it such. It waits until that is
	// set right (dropErased). Only readMarkedOutbox sets it.
	erased bool
}

// batch is a group of outbox ops of one scope that goes into segments under
// one ACL version.
type batch struct {
	scope   db.Scope
	version *acl.Version
	key     []byte
	entries []outboxEntry
}

// flush writes the outbox into segments (§11.3): one or more segments per
// scope, each persisted with the next seq and queued for upload in the same
// transaction that removes its ops from the outbox, so a crash never reuses a
// seq with different content.
//
// The writer's conflict-ordering generation must be the one its field clocks
// were stamped with, so each op goes into a segment that names the newest ACL
// version with its clock epoch in which this device may write it (normally the
// head, versionToSend). In the scopes held nothing is written (settleOwn), nor
// is a change that has to get another clock epoch first (settleEpochs), nor a final
// erasure confirmed before this device lost the right to send it, nor a change with the
// values such an erasure took (unsentpurge.go).
//
// Keys can only be fetched outside the transaction (key), and until it starts a
// member may be erased for good, which takes values out of the outbox
// (docs/sync-protocol.md §15.3 rule 5). The first look at the outbox therefore
// only tells which keys are needed; what is sent is read in the transaction. A
// change made in between is sent as well if its key is at hand, and otherwise
// waits for the next flush.
//
// The accepted ACL may change meanwhile, too. If the head of chain is no longer
// the accepted version, nothing is written, whatever changed: a device removed
// since has the key of the old version. The next sync sends with the new chain.
func (e *Engine) flush(ctx context.Context, chain []*acl.Version, held []db.Scope, rep *Report) error {
	rep.Unwritten = 0
	head := chain[len(chain)-1]
	if err := e.requeueInserts(ctx, head, held); err != nil {
		return err
	}
	entries, err := readUnsent(ctx, e.DB, chain, e.self())
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if head.MinSchema > segment.SchemaVersion {
		rep.Outdated, rep.Unwritten = true, len(entries)
		return nil
	}
	planned, _ := e.planBatches(chain, held, entries)
	for _, b := range planned {
		if _, err := e.key(ctx, b.scope, b.version.Epochs[b.scope]); err != nil {
			return err
		}
	}

	written, unwritten := 0, 0
	err = e.inTx(ctx, func(tx *sql.Tx) error {
		current, err := onHead(ctx, tx, head.Hash())
		if err != nil {
			return err
		}
		entries, err := readUnsent(ctx, tx, chain, e.self())
		if err != nil {
			return err
		}
		if !current {
			unwritten = len(entries)
			return nil
		}
		var batches []*batch
		batches, unwritten = e.planBatches(chain, held, entries)
		for _, s := range db.Scopes {
			for _, b := range batches {
				if b.scope != s {
					continue
				}
				// nil if this device lacks the key, or it was not fetched above.
				if b.key = e.keys[keyRef{s, b.version.Epochs[s]}]; !isKeyOf(b.version, s, b.key) {
					unwritten += len(b.entries)
					continue
				}
				if err := e.completeInserts(ctx, tx, head, b); err != nil {
					return err
				}
				n, err := e.writeBatch(ctx, tx, b)
				if err != nil {
					return err
				}
				written += n
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	rep.Written += written
	rep.Unwritten = unwritten
	return nil
}

// completeInserts gives new rows in b the columns they cannot exist without and
// that a purge took, unless a change of another device makes the row
// (replica.CompleteInsert). It is decided only now: which changes count may have
// changed since the purge was applied. A change of a device revoked in head counts
// only up to its cutoff, also if the rebuild for that is still due.
//
// This device has to end up with what the others get. The copy of the change that
// waits here for its row gets the columns too, for the next retry. A row that exists,
// though nothing proves it, takes the erased values at once by the usual rules: only
// where the change is newer, and not where a purge counts.
func (e *Engine) completeInserts(ctx context.Context, tx *sql.Tx, head *acl.Version, b *batch) error {
	revoked, err := revokedUpTo(ctx, tx, head, b.scope)
	if err != nil {
		return err
	}
	a := replica.NewApplier(ctx, tx)
	for i := range b.entries {
		en := &b.entries[i]
		done, err := replica.CompleteInsert(ctx, tx, &en.op, revoked)
		if err != nil {
			return err
		}
		if !done {
			continue
		}
		raw, err := json.Marshal(en.op)
		if err != nil {
			return err
		}
		en.raw = string(raw)
		if err := replica.ReducePending(ctx, tx, b.scope, e.self(), en.op); err != nil {
			return err
		}
		exists, err := replica.HasRow(ctx, tx, en.op.T, op.EncodePK(en.op.PK))
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := applyOwn(ctx, tx, a, b.scope, replica.FromOp(en.op, en.clockEpoch, e.self())); err != nil {
			return err
		}
	}
	return a.Finish()
}

// requeueQuery selects the changes requeueInserts looks at: those of this device (?1)
// that were sent and wait for their row here.
//
// CROSS JOIN makes SQLite start with sync_pending, which is nearly always empty. With
// JOIN it starts with sync_history and compares every own change with every other one
// of its scope, on every sync (#853). Each change that waits still reads the index
// entries of its scope in the own history, but does so only twice.
const requeueQuery = `SELECT h.scope, h.clock_epoch, h.op FROM sync_pending p CROSS JOIN sync_history h
	   ON h.device_id = p.device_id AND h.scope = p.scope AND h.hlc = p.hlc
	 WHERE p.device_id = ?1 AND CASE WHEN json_valid(p.op) THEN json_extract(p.op, '$.purge') IS NULL
	   AND h.tbl = json_extract(p.op, '$.t') AND h.pk = json_extract(p.op, '$.pk') END
	   AND NOT EXISTS (SELECT 1 FROM sync_outbox o WHERE o.scope = h.scope AND o.hlc = h.hlc)
	   AND NOT EXISTS (SELECT 1 FROM sync_history m WHERE m.device_id = ?1 AND m.scope = h.scope AND m.hlc = h.hlc AND m.id != h.id
	     AND (SELECT COUNT(*) FROM json_each(m.op, '$.set')) > (SELECT COUNT(*) FROM json_each(h.op, '$.set')))
	 GROUP BY h.scope, h.hlc ORDER BY h.id`

// requeueInserts puts new rows back into the outbox that were sent without the
// columns a purge took, if the change of another device that made the row does not
// count any more: a revocation or a change of the ACL branch came later. After the
// rebuild for that they wait here for their row, as on every other device, and so
// does a purge that counts. They are sent once more with the same HLC and the erased
// values (completeInserts), and not again after that: the history then holds a copy
// with more columns.
func (e *Engine) requeueInserts(ctx context.Context, head *acl.Version, held []db.Scope) error {
	self := e.self()
	return e.inTx(ctx, func(tx *sql.Tx) error {
		if ok, err := onHead(ctx, tx, head.Hash()); err != nil || !ok {
			return err
		}
		rows, err := tx.QueryContext(ctx, requeueQuery, self)
		if err != nil {
			return err
		}
		type sent struct {
			scope db.Scope
			epoch uint64
			raw   string
		}
		var again []sent
		for rows.Next() {
			var x sent
			if err := rows.Scan(&x.scope, &x.epoch, &x.raw); err != nil {
				rows.Close()
				return err
			}
			if head.Perm(self, x.scope).CanWrite() && !slices.Contains(held, x.scope) {
				again = append(again, x)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, x := range again {
			o, err := decodeOp(x.raw)
			if err != nil {
				return fmt.Errorf("own history: %w", err)
			}
			revoked, err := revokedUpTo(ctx, tx, head, x.scope)
			if err != nil {
				return err
			}
			lacks, err := replica.CompleteInsert(ctx, tx, &o, revoked)
			if err != nil {
				return err
			}
			if !lacks {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES (?, ?, ?, ?)`,
				x.scope, o.HLC, x.raw, x.epoch); err != nil {
				return err
			}
		}
		return nil
	})
}

// readUnsent returns the entries of the outbox that hold a change to send.
func readUnsent(ctx context.Context, q rowsQuerier, chain []*acl.Version, self string) ([]outboxEntry, error) {
	entries, err := readMarkedOutbox(ctx, q, chain, self)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(entries, func(en outboxEntry) bool { return en.taken == replica.OutboxEmpty }), nil
}

// planBatches groups the entries that may be sent now into batches, without
// their keys, and returns the number of the others.
func (e *Engine) planBatches(chain []*acl.Version, held []db.Scope, entries []outboxEntry) (batches []*batch, unwritten int) {
	self := e.self()
	byKey := map[string]*batch{}
	for _, en := range entries {
		// Every other device would refuse a segment with such a value and
		// stop this device's stream for good. The store cannot write one (the
		// table refuses it too); should there be one, it stays in the outbox.
		if replica.CheckValues(segment.SchemaVersion, en.op.T, en.op.Set) != nil {
			unwritten++
			continue
		}
		if slices.Contains(held, en.scope) || en.erased || outboxEpoch(chain, self, en) != en.clockEpoch {
			unwritten++
			continue
		}
		v := versionToSend(chain, self, en)
		if v == nil {
			unwritten++
			continue
		}
		k := fmt.Sprintf("%s/%d", en.scope, v.ACL.Version)
		b := byKey[k]
		if b == nil {
			b = &batch{scope: en.scope, version: v}
			byKey[k] = b
			batches = append(batches, b)
		}
		b.entries = append(b.entries, en)
	}
	return batches, unwritten
}

// writableVersion returns the newest version of the chain in which self may
// write in scope s (maySend) and whose clock epoch for s is clockEpoch.
func writableVersion(chain []*acl.Version, self string, s db.Scope, clockEpoch uint64, purge bool) *acl.Version {
	for i := len(chain) - 1; i >= 0; i-- {
		v := chain[i]
		if v.ClockEpochs[s] == clockEpoch && maySend(v, self, s, purge) {
			return v
		}
	}
	return nil
}

// versionToSend returns the version of the chain the change en in the outbox is
// sent under, or nil if self may not send it. That takes the same right in the
// head too, and a final erasure needs a device that was an admin ever since it was
// confirmed.
func versionToSend(chain []*acl.Version, self string, en outboxEntry) *acl.Version {
	purge := en.op.Purge != nil
	if en.spent || !maySend(chain[len(chain)-1], self, en.scope, purge) {
		return nil
	}
	return writableVersion(chain, self, en.scope, en.clockEpoch, purge)
}

// maySend reports whether self may write in scope s under v, and with purge set
// also final erasures: every other device would pass over the whole segment
// otherwise (§13.2, void).
func maySend(v *acl.Version, self string, s db.Scope, purge bool) bool {
	return v.Perm(self, s).CanWrite() && (!purge || v.IsAdmin(self))
}

func readOutbox(ctx context.Context, q rowsQuerier) ([]outboxEntry, error) {
	rows, err := q.QueryContext(ctx, `SELECT seq, scope, clock_epoch, op, taken_back, COALESCE(taken_from, 0),
		COALESCE(julianday(created_at) <= (SELECT MAX(julianday(left_at)) FROM sync_acl_branches), 0),
		COALESCE(purge_acl, ''), purge_left FROM sync_outbox ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []outboxEntry
	for rows.Next() {
		var en outboxEntry
		if err := rows.Scan(&en.id, &en.scope, &en.clockEpoch, &en.raw, &en.taken, &en.from, &en.beforeLeft, &en.confirmed, &en.rawLeft); err != nil {
			return nil, err
		}
		if en.left, err = decodeLeft(en.rawLeft); err != nil {
			return nil, fmt.Errorf("outbox entry %d: %w", en.id, err)
		}
		if en.op, err = decodeOp(en.raw); err != nil {
			return nil, fmt.Errorf("outbox entry %d: %w", en.id, err)
		}
		out = append(out, en)
	}
	return out, rows.Err()
}

// decodeLeft parses purge_left of sync_outbox or sync_history, nil if that is not known.
func decodeLeft(raw sql.NullString) (map[string]string, error) {
	if !raw.Valid {
		return nil, nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw.String), &out); err != nil {
		return nil, fmt.Errorf("versions left: %w", err)
	}
	return out, nil
}

// decodeOp parses one op as stored in sync_outbox or sync_history.
func decodeOp(raw string) (op.Op, error) {
	ops, err := segment.DecodeOps([]byte("[" + raw + "]"))
	if err != nil {
		return op.Op{}, err
	}
	if len(ops) != 1 {
		return op.Op{}, errors.New("not one op")
	}
	return ops[0], nil
}

// writeBatch writes the entries of b as segments of this device's stream in
// b.scope and returns the number of segments.
func (e *Engine) writeBatch(ctx context.Context, tx *sql.Tx, b *batch) (int, error) {
	self := e.self()
	// §12: ops in a segment are ordered by ascending HLC. The local clock is
	// monotonic, so this is the outbox order.
	sort.SliceStable(b.entries, func(i, j int) bool { return b.entries[i].op.HLC < b.entries[j].op.HLC })

	var seq uint64
	var prev sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT seq, hash FROM sync_streams WHERE device_id = ? AND scope = ?`,
		self, b.scope).Scan(&seq, &prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	n := 0
	for start := 0; start < len(b.entries); {
		end, size := start, 2
		for end < len(b.entries) && (end == start || size+len(b.entries[end].raw)+1 <= maxSegmentPlain) {
			size += len(b.entries[end].raw) + 1
			end++
		}
		chunk := b.entries[start:end]
		start = end

		seq++
		ops := make([]op.Op, len(chunk))
		for i, en := range chunk {
			ops[i] = en.op
		}
		plain, err := segment.EncodeOps(ops)
		if err != nil {
			return n, err
		}
		nonce, err := segment.NewNonce()
		if err != nil {
			return n, err
		}
		hdr := segment.Header{
			ClubID: e.Club.Genesis().ClubID, DeviceID: self, Scope: b.scope, Seq: seq,
			Epoch: b.version.Epochs[b.scope], ACLVersion: b.version.ACL.Version, Schema: segment.SchemaVersion,
			Nonce: nonce, HLCMin: ops[0].HLC, HLCMax: ops[len(ops)-1].HLC,
		}
		if prev.Valid {
			p := prev.String
			hdr.Prev = &p
		}
		data, err := segment.Seal(hdr, nonce, plain, b.key, e.Club.Device().Sign)
		if err != nil {
			return n, err
		}
		hash := wire.Hash(data)
		if err := replica.QueueUpload(ctx, tx, layout.SegmentPath(self, b.scope, seq), data); err != nil {
			return n, err
		}
		if err := setPosition(ctx, tx, self, b.scope, seq, hash, StatusOK, ""); err != nil {
			return n, err
		}
		for _, en := range chunk {
			if err := addHistory(ctx, tx, b.scope, self, seq, b.version.ClockEpochs[b.scope], en.op); err != nil {
				return n, err
			}
			if en.op.Purge != nil {
				// Needed should the segment turn out void (confirmations).
				if _, err := tx.ExecContext(ctx, `UPDATE sync_history SET purge_left = ? WHERE device_id = ? AND scope = ? AND seq = ? AND hlc = ?`,
					en.rawLeft, self, b.scope, seq, en.op.HLC); err != nil {
					return n, err
				}
			}
			if err := leaveOutbox(ctx, tx, en); err != nil {
				return n, err
			}
		}
		prev = sql.NullString{String: hash, Valid: true}
		n++
	}
	return n, nil
}

// leaveOutbox removes the entry en, which is in a segment now, from the outbox in
// tx. If it had lost columns to a purge and a void segment holds them, an empty
// entry stays: should the purge stop counting, the change is sent once more with
// all of its columns. Those that were sent already have the same clock and
// change nothing.
func leaveOutbox(ctx context.Context, tx *sql.Tx, en outboxEntry) error {
	if en.taken >= replica.OutboxReduced {
		en.op.Set = map[string]any{}
		return replica.UpdateOutbox(ctx, tx, en.id, en.op, replica.OutboxEmpty)
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM sync_outbox WHERE seq = ?`, en.id)
	return err
}

// setPosition records the last accepted (or, for this device, written)
// segment of a stream.
func setPosition(ctx context.Context, tx *sql.Tx, device string, s db.Scope, seq uint64, hash, status, detail string) error {
	var h any
	if seq > 0 {
		h = hash
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO sync_streams (device_id, scope, seq, hash, status, failures, detail) VALUES (?, ?, ?, ?, ?, 0, ?)
		 ON CONFLICT (device_id, scope) DO UPDATE SET seq = excluded.seq, hash = excluded.hash,
		   status = excluded.status, failures = 0, detail = excluded.detail`,
		device, s, seq, h, status, detail)
	return err
}

// addHistory records an op of an accepted segment (§20 sync_history). Values
// of columns a purge erased are recorded as erased values (§15.3 rule 5).
func addHistory(ctx context.Context, tx *sql.Tx, s db.Scope, device string, seq, clockEpoch uint64, o op.Op) error {
	o.Set = maps.Clone(o.Set)
	if err := replica.ScrubOp(ctx, tx, &o); err != nil {
		return err
	}
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO sync_history (scope, device_id, seq, tbl, pk, clock_epoch, hlc, op) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT DO NOTHING`,
		s, device, seq, o.T, op.EncodePK(o.PK), clockEpoch, o.HLC, string(data))
	return err
}
