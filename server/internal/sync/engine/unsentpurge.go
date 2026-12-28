package engine

import (
	"context"
	"database/sql"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A final erasure (purge) goes out only on the confirmation of an admin. If this
// device loses the right to administer while one still waits in the outbox, that
// confirmation is spent: the erasure is never sent, also not once the device is
// an admin again (ADR 0010, section 2). It is undone like one of a void segment
// (undonepurge.go): settleTogether takes it out of the outbox, records the row and
// rebuilds the scope. It must not just stay applied here: a snapshot of an admin
// device would carry it to the others, and nobody could repeat it on this one.
//
// Whether it is spent follows from the versions of the ACL and what the outbox
// entry holds about them (purge_acl, purge_left), not from a mark set at the time.
// So it also holds for a backup from before the loss, and while the rebuild has to
// wait. Nor does it follow from a comparison of times: the clock of the device may
// have been changed in between.
//
// An erasure this device had noted already (undonepurge.go) is never sent either: a
// backup from before has it in the outbox once more, maybe with a confirmation that is
// not spent. If a void segment holds it too, takeBack undoes it, so that the changes
// sent before it come back in full.

// The values such an erasure took from changes that were not sent before either reach
// nobody any more. The device alone cannot tell later which changes that were: a void
// segment or a backup still holds them whole. So sync_erased_changes names them, and
// from wherever they come, they go out only with what the erasure had left
// (replica.DropErased), and this device keeps no more of them either. That does not hold
// for an erasure one of its segments holds, a void one as a rule: then the values come
// back, and the changes go out in full.

// erasedChanges are the own changes, by table, key and HLC, of which a final erasure
// that was never sent took values before they were sent.
type erasedChanges map[[3]string]bool

func readErasedChanges(ctx context.Context, q rowsQuerier) (erasedChanges, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT c.tbl, c.pk, c.hlc FROM sync_erased_changes c JOIN sync_undone_purges u ON u.tbl = c.tbl AND u.pk = c.pk AND u.hlc = c.purge_hlc
		 WHERE u.own = 1 AND u.sent IS NOT 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := erasedChanges{}
	for rows.Next() {
		var k [3]string
		if err := rows.Scan(&k[0], &k[1], &k[2]); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

func (c erasedChanges) names(o op.Op) bool {
	return o.Purge == nil && c[[3]string{o.T, op.EncodePK(o.PK), o.HLC}]
}

// readMarkedOutbox is readOutbox with outboxEntry.spent and erased set.
func readMarkedOutbox(ctx context.Context, q rowsQuerier, chain []*acl.Version, self string) ([]outboxEntry, error) {
	entries, err := readOutbox(ctx, q)
	if err != nil || len(entries) == 0 {
		return entries, err
	}
	erased, err := readErasedChanges(ctx, q)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if !erased.names(entries[i].op) {
			continue
		}
		rest := entries[i].op
		lost, err := replica.DropErased(ctx, q, &rest)
		if err != nil {
			return nil, err
		}
		// A rebuild would complete a reduced one with them (completeOutbox).
		entries[i].erased = lost || entries[i].taken >= replica.OutboxReduced
	}
	if !slices.ContainsFunc(entries, func(en outboxEntry) bool { return en.op.Purge != nil }) {
		return entries, nil
	}
	left, err := leftVersions(ctx, q, chain)
	if err != nil {
		return nil, err
	}
	notes, err := readOwnNotes(ctx, q)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		entries[i].spent = entries[i].op.Purge != nil && (notes.names(entries[i].op) || confirmationSpent(chain, left, self, entries[i]))
	}
	return entries, nil
}

// leftVersion is a version of the ACL outside the selected chain.
type leftVersion struct {
	*acl.ACL // nil if it cannot be read
	// accepted: this device had accepted it.
	accepted bool
	// at is its left_at, or "". Only for telling whether it was left again.
	at string
}

// leftVersions returns the versions this device knows outside chain, by hash.
func leftVersions(ctx context.Context, q rowsQuerier, chain []*acl.Version) (map[string]leftVersion, error) {
	rows, err := q.QueryContext(ctx, `SELECT hash, body, recheck IS NOT NULL OR left_at IS NOT NULL, COALESCE(left_at, '') FROM sync_acl_branches`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]leftVersion{}
	for rows.Next() {
		var hash string
		var body []byte
		var v leftVersion
		if err := rows.Scan(&hash, &body, &v.accepted, &v.at); err != nil {
			return nil, err
		}
		var a acl.ACL
		if wire.DecodeStrict(body, &a) == nil {
			v.ACL = &a
		}
		if indexOf(chain, hash) < 0 {
			out[hash] = v
		}
	}
	return out, rows.Err()
}

func indexOf(chain []*acl.Version, hash string) int {
	return slices.IndexFunc(chain, func(v *acl.Version) bool { return v.Hash() == hash })
}

// confirmationSpent reports whether self was no admin at some time since it
// confirmed the waiting erasure en. That is so if it is none in
//
//   - a version of the chain from the one of the confirmation on. If that is on a
//     branch left (left), those after the fork count, and if it is not known, all
//     that list self.
//   - a version it had accepted and left, except for those it had left by the time of
//     the confirmation (en.left) and those the one of the confirmation follows. One
//     left again since has another left_at and counts.
//
// If it cannot tell, it says yes: at worst the erasure is confirmed once more. One
// limit remains: a version left before the confirmation, accepted again and left
// once more at the same millisecond of a clock set back looks as if left only before.
func confirmationSpent(chain []*acl.Version, left map[string]leftVersion, self string, en outboxEntry) bool {
	if !chain[len(chain)-1].IsAdmin(self) {
		return true
	}
	lacks := func(a *acl.ACL) bool { return a.Device(self) != nil && !a.IsAdmin(self) }
	before := map[string]bool{}
	from := 0
	for hash := en.confirmed; hash != ""; {
		if i := indexOf(chain, hash); i >= 0 {
			if from = i; hash != en.confirmed {
				from++
			}
			break
		}
		v, ok := left[hash]
		if !ok || v.ACL == nil || before[hash] {
			break
		}
		if hash == en.confirmed && !v.IsAdmin(self) {
			return true
		}
		before[hash] = true
		if v.Prev == nil {
			break
		}
		hash = *v.Prev
	}
	for _, v := range chain[from:] {
		if lacks(v.ACL) {
			return true
		}
	}
	for hash, v := range left {
		if at, ok := en.left[hash]; before[hash] || !v.accepted || (ok && at == v.at) {
			continue
		}
		if v.ACL == nil || lacks(v.ACL) {
			return true
		}
	}
	return false
}

// hasSpent reports whether entries holds a final erasure of scope s that is never
// sent.
func hasSpent(entries []outboxEntry, s db.Scope) bool {
	return slices.ContainsFunc(entries, func(en outboxEntry) bool { return en.scope == s && en.spent })
}

// undoSpent takes the final erasures of scope s that are never sent out of the
// outbox in tx and records their rows. entries is the whole outbox. The caller
// rebuilds the scope in tx, which brings the values back.
//
// If the erasure was never sent, it does not bring back the purged values of the row's
// changes made before it that wait in the outbox, and none of these reaches another
// device: the person had them erased before anybody else got them under the selected
// chain. For the changes that were never sent they are gone anyway, unless a backup has
// them. One taken back from a void segment would be completed from there
// (completeOutbox); what the erasure left of it counts as never sent from now on. All
// of them are noted (sync_erased_changes).
//
// If a segment of this device holds the erasure (sentPurge), a backup brought it back
// or it was taken back itself. Then the other changes stay as they are, and the rebuild
// completes them.
func undoSpent(ctx context.Context, tx *sql.Tx, entries []outboxEntry, s db.Scope, own ownSent) error {
	notes, err := readOwnNotes(ctx, tx)
	if err != nil {
		return err
	}
	for _, purge := range entries {
		if purge.scope != s || !purge.spent {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_outbox WHERE seq = ?`, purge.id); err != nil {
			return err
		}
		sent := sentPurge(notes, purge, own)
		if err := recordOwnUndone(ctx, tx, s, purge.op, sent); err != nil {
			return err
		}
		if sent {
			continue
		}
		for _, en := range entries {
			if en.scope != s || en.op.Purge != nil || !sameRow(en.op, purge.op) || en.op.HLC >= purge.op.HLC {
				continue
			}
			if err := replica.NoteErased(ctx, tx, en.op, purge.op.HLC); err != nil {
				return err
			}
			switch {
			case en.taken == replica.OutboxEmpty:
				_, err = tx.ExecContext(ctx, `DELETE FROM sync_outbox WHERE seq = ?`, en.id)
			case en.taken == replica.OutboxReduced:
				err = replica.UpdateOutbox(ctx, tx, en.id, en.op, replica.OutboxOwn)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// sentPurge reports whether a segment of this device holds the final erasure en of the
// outbox: its note says so, it was taken back from a void one, or it is in own (ownOps).
func sentPurge(notes ownNotes, en outboxEntry, own ownSent) bool {
	if sent := notes.sent(en.op); sent.Valid {
		return sent.Bool
	}
	if en.taken != replica.OutboxOwn {
		return true
	}
	for ref, o := range own.at {
		if ref.hlc == en.op.HLC && o.Purge != nil && sameRow(o, en.op) {
			return true
		}
	}
	return false
}

// unreadOwn reports whether own (ownOps) lacks a segment of this device's stream of
// scope s of which nothing else tells what it holds: the history lacks it, as after a
// restore, and it was not settled in this database. It may hold a final erasure that
// waits in the outbox.
func (e *Engine) unreadOwn(ctx context.Context, s db.Scope, own ownSent) (bool, error) {
	rows, err := e.DB.QueryContext(ctx,
		`WITH RECURSIVE seqs(seq, last) AS (
		   SELECT settled_seq + 1, seq FROM sync_streams WHERE device_id = ?1 AND scope = ?2 AND settled_seq < seq
		   UNION ALL SELECT seq + 1, last FROM seqs WHERE seq < last)
		 SELECT seq FROM seqs WHERE NOT EXISTS (SELECT 1 FROM sync_history h WHERE h.device_id = ?1 AND h.scope = ?2 AND h.seq = seqs.seq)`, e.self(), s)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var seq uint64
		if err := rows.Scan(&seq); err != nil {
			return false, err
		}
		if !own.read[seq] {
			return true, nil
		}
	}
	return false, rows.Err()
}

// dropErased leaves of the changes of scope s in the outbox that hold values the person
// erased (outboxEntry.erased) only the rest, in tx, and reports whether there were any.
// A backup or a rebuild brought the values back. The caller rebuilds the scope in tx, so
// that this device does not keep them either. A rest that was sent does not wait again.
func dropErased(ctx context.Context, tx *sql.Tx, entries []outboxEntry, s db.Scope, self string) (bool, error) {
	found := false
	for _, en := range entries {
		if en.scope != s || !en.erased {
			continue
		}
		found = true
		if _, err := replica.DropErased(ctx, tx, &en.op); err != nil {
			return false, err
		}
		sent, err := historyHolds(ctx, tx, s, self, en.op)
		if err != nil {
			return false, err
		}
		if sent || len(en.op.Set) == 0 {
			_, err = tx.ExecContext(ctx, `DELETE FROM sync_outbox WHERE seq = ?`, en.id)
		} else {
			err = replica.UpdateOutbox(ctx, tx, en.id, en.op, replica.OutboxOwn)
		}
		if err != nil {
			return false, err
		}
	}
	return found, nil
}

// historyHolds reports whether the history holds all columns of the own change o.
func historyHolds(ctx context.Context, tx *sql.Tx, s db.Scope, self string, o op.Op) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT op FROM sync_history WHERE device_id = ? AND scope = ? AND hlc = ?`, self, s, o.HLC)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	sent := sentColumns{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return false, err
		}
		h, err := decodeOp(raw)
		if err != nil {
			return false, err
		}
		sent.add(h)
	}
	return sent.holds(o), rows.Err()
}
