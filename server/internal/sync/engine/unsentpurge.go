package engine

import (
	"context"
	"database/sql"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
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

// readMarkedOutbox is readOutbox with outboxEntry.spent set.
func readMarkedOutbox(ctx context.Context, q rowsQuerier, chain []*acl.Version, self string) ([]outboxEntry, error) {
	entries, err := readOutbox(ctx, q)
	if err != nil || !slices.ContainsFunc(entries, func(en outboxEntry) bool { return en.op.Purge != nil }) {
		return entries, err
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
// It does not bring back the purged values of the row's other changes in the
// outbox, and none of these reaches another device: the person had them erased
// before anybody else got them under the selected chain. For the changes that were never sent they are
// gone anyway. One taken back from a void segment would be completed from there
// (completeOutbox); what the erasure left of it counts as never sent from now on.
func undoSpent(ctx context.Context, tx *sql.Tx, entries []outboxEntry, s db.Scope) error {
	for _, purge := range entries {
		if purge.scope != s || !purge.spent {
			continue
		}
		for _, en := range entries {
			if en.scope != s || !sameRow(en.op, purge.op) || (en.id != purge.id && en.taken < replica.OutboxReduced) {
				continue
			}
			var err error
			if en.id == purge.id || en.taken == replica.OutboxEmpty {
				_, err = tx.ExecContext(ctx, `DELETE FROM sync_outbox WHERE seq = ?`, en.id)
			} else {
				err = replica.UpdateOutbox(ctx, tx, en.id, en.op, replica.OutboxOwn)
			}
			if err != nil {
				return err
			}
		}
		if err := recordOwnUndone(ctx, tx, s, purge.op); err != nil {
			return err
		}
	}
	return nil
}
