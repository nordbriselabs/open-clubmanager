package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Values the synced tables refuse (§13.2 rule 9, #524): they make a segment
// invalid before anything is applied, so only its stream stops.

// badValue is the value no status, log or error may show.
const badValue = "secret-value"

func transactionOp(id, hlcStr, typ string) op.Op {
	return op.Op{T: "finance_transactions", PK: map[string]any{"id": id}, HLC: hlcStr, Set: map[string]any{
		"id": id, "date": "2026-01-01T00:00:00.000Z", "description": "D", "amount_cents": int64(100), "type": typ,
		"created_at": "2026-01-01T00:00:00.000Z"}}
}

// valueClub is a club of an admin a and the board devices w, o and r. All of
// them hold o's member "m0" and transaction "t0".
func valueClub(t *testing.T) (mem *transport.Memory, a, w, o, r *node) {
	t.Helper()
	mem = transport.NewMemory()
	a, w, o, r = newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "o", mem), newNode(t, "r", mem)
	a.create()
	for _, n := range []*node{w, o, r} {
		a.admit(n, acl.RoleBoard)
	}
	syncAll(a, w, o, r)
	mem.Put(layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 1), a.craft(craft{scope: db.ScopeMembersCore, seq: 1,
		ops: []op.Op{memberOp("m0", "0000019a1b2c-0100", 1)}}))
	mem.Put(layout.SegmentPath(a.dev.ID, db.ScopeFinance, 1), a.craft(craft{scope: db.ScopeFinance, seq: 1,
		ops: []op.Op{transactionOp("t0", "0000019a1b2c-0100", "income")}}))
	for _, n := range []*node{w, o, r} {
		n.sync()
	}
	return mem, a, w, o, r
}

func (n *node) transaction(description string) {
	n.t.Helper()
	if _, err := n.store.CreateTransaction(ctx, store.TransactionInput{Date: time.Now(), Description: description, Amount: 1, Type: "income"}); err != nil {
		n.t.Fatal(err)
	}
}

// A segment with a value a table refuses is rejected whole, whatever the
// value would do on this device: fail at once, lose against a newer one or
// wait for its row. The other streams and scopes go on in the same run.
func TestInvalidValueStopsOnlyItsStream(t *testing.T) {
	t.Parallel()
	const late, early = "0000019a1b2c-0200", "0000019a1b2c-0001"
	set := func(table, id, ts string, set map[string]any) op.Op {
		return op.Op{T: table, PK: map[string]any{"id": id}, HLC: ts, Set: set}
	}
	for _, tc := range []struct {
		name  string
		scope db.Scope
		op    op.Op
	}{
		{"CHECK on insert", db.ScopeFinance, transactionOp("t1", late, badValue)},
		{"CHECK on an existing row", db.ScopeFinance, set("finance_transactions", "t0", late, map[string]any{"type": badValue})},
		{"CHECK, older than the stored value", db.ScopeFinance, set("finance_transactions", "t0", early, map[string]any{"type": badValue})},
		{"CHECK, row missing", db.ScopeFinance, set("finance_transactions", "t9", late, map[string]any{"type": badValue})},
		{"NOT NULL on an existing row", db.ScopeMembersCore, set("members", "m0", late, map[string]any{"first_name": nil})},
		{"NOT NULL, older than the stored value", db.ScopeMembersCore, set("members", "m0", early, map[string]any{"first_name": nil})},
		{"NOT NULL, row missing", db.ScopeMembersCore, set("members", "m9", late, map[string]any{"first_name": nil})},
		{"NOT NULL with a default on insert", db.ScopeMembersCore, set("tasks", "k1", late, map[string]any{
			"id": "k1", "title": "T", "status": nil})},
		{"text that SQLite stores as infinity", db.ScopeMembersCore, set("members", "m0", late, map[string]any{"number": "1e999"})},
		{"infinity by an exponent SQLite cuts off", db.ScopeMembersCore, set("members", "m0", late, map[string]any{
			"number": "1" + strings.Repeat("0", 10400) + "e-999999"})},
		{"infinity before a NUL", db.ScopeMembersCore, set("members", "m0", late, map[string]any{"number": "1e999\x00x"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem, _, w, o, r := valueClub(t)
			good := transactionOp("good", "0000019a1b2c-0002", "expense")
			if tc.scope == db.ScopeMembersCore {
				good = memberOp("good", "0000019a1b2c-0002", 7)
			}
			ops := []op.Op{good, tc.op}
			slices.SortFunc(ops, func(x, y op.Op) int { return strings.Compare(x.HLC, y.HLC) })
			mem.Put(layout.SegmentPath(w.dev.ID, tc.scope, 1), w.craft(craft{scope: tc.scope, seq: 1, ops: ops}))
			for i := 1; i <= DefaultMaxAttempts; i++ {
				o.member(100+i, "Other", "Member")
				o.transaction(fmt.Sprint("other ", i))
				o.sync()
				before := r.count(`SELECT COUNT(*) FROM members`) + r.count(`SELECT COUNT(*) FROM finance_transactions`)
				r.sync() // fails the test if the run is aborted
				if after := r.count(`SELECT COUNT(*) FROM members`) + r.count(`SELECT COUNT(*) FROM finance_transactions`); after != before+2 {
					t.Errorf("sync %d: %d rows after %d, want the two of o", i, after, before)
				}
			}
			if st, seq := r.stream(w.dev.ID, tc.scope); st != StatusQuarantined || seq != 0 {
				t.Errorf("stream %s at %d, want %s at 0", st, seq, StatusQuarantined)
			}
			var detail string
			if err := r.conn.QueryRow(`SELECT detail FROM sync_streams WHERE device_id = ? AND scope = ?`, w.dev.ID, tc.scope).Scan(&detail); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(detail, tc.op.T+".") || strings.Contains(detail, badValue) || strings.Contains(detail, "1e999") {
				t.Errorf("detail %q, want the column and no value", detail)
			}
			if n := r.count(`SELECT COUNT(*) FROM sync_pending`) + r.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ?`, w.dev.ID); n != 0 {
				t.Errorf("%d changes of the invalid segment kept", n)
			}
			for _, s := range []db.Scope{db.ScopeMembersCore, db.ScopeFinance} {
				if st, seq := r.stream(o.dev.ID, s); st != StatusOK || seq != DefaultMaxAttempts {
					t.Errorf("o's stream of %s: %s at %d", s, st, seq)
				}
			}
		})
	}
}

// An error of the database itself still aborts the run and never counts
// against the stream.
func TestDatabaseErrorNeverQuarantines(t *testing.T) {
	_, _, _, o, r := valueClub(t)
	r.exec(`CREATE TRIGGER broken BEFORE INSERT ON members BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`)
	m := o.member(5, "Other", "Member")
	o.sync()
	for range DefaultMaxAttempts + 1 {
		r.refresh()
		if _, err := r.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "disk I/O") {
			t.Fatalf("sync on a broken database: %v", err)
		}
	}
	if st, _ := r.stream(o.dev.ID, db.ScopeMembersCore); st == StatusQuarantined || st == StatusWaiting {
		t.Errorf("stream %s after database errors", st)
	}
	r.exec(`DROP TRIGGER broken`)
	r.sync()
	if n := r.count(`SELECT COUNT(*) FROM members WHERE id = ?`, m.ID); n != 1 {
		t.Error("member missing after the database works again")
	}
}

// waitInvalid stores a change of device with an invalid value on row t0, as
// an app version without the check left it.
func (n *node) waitInvalid(device string) {
	n.t.Helper()
	data, err := json.Marshal(replica.Change{T: "finance_transactions", PK: map[string]any{"id": "t0"},
		Set: map[string]any{"type": badValue, "notes": "kept"}, Clock: replica.Clock{Epoch: 1, HLC: "0000019a1b2c-0300", Device: device}})
	if err != nil {
		n.t.Fatal(err)
	}
	n.exec(`INSERT INTO sync_pending (scope, device_id, clock_epoch, hlc, op, reason) VALUES (?, ?, 1, '0000019a1b2c-0300', ?, 'row missing')`,
		db.ScopeFinance, device, string(data))
}

// A change an earlier app version left waiting although its value is invalid
// no longer stops the sync. It is kept, says why it waits, is not applied in
// part, and goes into no snapshot.
func TestInvalidWaitingChange(t *testing.T) {
	t.Parallel()
	_, a, w, o, _ := valueClub(t)
	a.sync()
	a.waitInvalid(w.dev.ID)
	a.eng.SnapshotSegments = 1
	for i := range 3 {
		o.member(10+i, "Other", "Member")
		o.transaction("other")
		o.sync()
	}
	rep := a.sync()
	if n := a.count(`SELECT COUNT(*) FROM finance_transactions`); n != 3 {
		// t0 is a crafted segment of a itself and not in its own tables.
		t.Errorf("%d transactions, want o's 3", n)
	}
	if !slices.Contains(rep.Snapshots, db.ScopeMembersCore) || slices.Contains(rep.Snapshots, db.ScopeFinance) {
		t.Errorf("snapshots %v, want members.core and not finance", rep.Snapshots)
	}
	var reason string
	if err := a.conn.QueryRow(`SELECT reason FROM sync_pending WHERE device_id = ?`, w.dev.ID).Scan(&reason); err != nil {
		t.Fatalf("waiting change: %v", err)
	}
	if !strings.Contains(reason, "finance_transactions.type") || strings.Contains(reason, badValue) {
		t.Errorf("reason %q", reason)
	}
	if _, waiting, _, err := Counts(ctx, a.conn); err != nil || waiting != 1 {
		t.Errorf("waiting changes %d, %v; want 1", waiting, err)
	}
}

// The same with the row in place: neither the invalid value nor the valid
// one next to it is written.
func TestInvalidWaitingChangeOfExistingRow(t *testing.T) {
	_, _, w, _, r := valueClub(t)
	r.waitInvalid(w.dev.ID)
	r.sync()
	r.sync()
	if n := r.count(`SELECT COUNT(*) FROM finance_transactions WHERE id = 't0' AND type = 'income' AND notes IS NULL`); n != 1 {
		t.Error("t0 was changed")
	}
	if n := r.count(`SELECT COUNT(*) FROM sync_pending`); n != 1 {
		t.Errorf("%d waiting changes, want 1", n)
	}
}

// A snapshot with an invalid value, in a row or in its waiting part, is no
// base; a joining device starts from a valid one.
func TestInvalidValueInSnapshot(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*replica.Snapshot){
		"CHECK": func(s *replica.Snapshot) {
			c := s.Rows[0].Cells["type"]
			c.V = badValue
			s.Rows[0].Cells["type"] = c
		},
		"NOT NULL": func(s *replica.Snapshot) {
			c := s.Rows[0].Cells["description"]
			c.V = nil
			s.Rows[0].Cells["description"] = c
		},
		"waiting change": func(s *replica.Snapshot) {
			s.Pending = append(s.Pending, replica.Change{T: "finance_transactions", PK: map[string]any{"id": "t9"},
				Set: map[string]any{"type": badValue}, Clock: replica.Clock{Epoch: 1, HLC: "0000019a1b2c-0300", Device: s.Rows[0].Cells["type"].Device}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, j := newNode(t, "a", mem), newNode(t, "j", mem)
			a.create()
			a.transaction("one")
			a.sync()
			fr := a.frontiers(db.ScopeFinance)
			path, raw := a.sealSnapshot(db.ScopeFinance, "000000000001-0000", mutate, fr)
			en, _ := layout.Parse(path)
			a.eng.keys = map[keyRef][]byte{}
			if _, issue, err := a.eng.checkSnapshot(ctx, a.club.Chain(), en, raw); err != nil || issue != snapInvalid {
				t.Fatalf("issue %v, %v; want invalid", issue, err)
			}
			a.admit(j, acl.RoleBoard)
			j.sync()
			if n := j.count(`SELECT COUNT(*) FROM finance_transactions WHERE type = 'income'`); n != 1 {
				t.Errorf("%d transactions, want 1", n)
			}
			if n := j.count(`SELECT COUNT(*) FROM sync_scopes WHERE snapshot = ?`, path); n != 0 {
				t.Error("started from the invalid snapshot")
			}
		})
	}
}

// An invalid change in this device's own outbox stays there: a segment with
// it would stop this device's stream on every other device. Valid changes
// are sent.
func TestInvalidOwnChangeIsNotSent(t *testing.T) {
	t.Parallel()
	_, _, _, o, r := valueClub(t)
	bad, err := json.Marshal(op.Op{T: "finance_transactions", PK: map[string]any{"id": "t0"}, HLC: "0000019a1b2c-0400",
		Set: map[string]any{"type": badValue}})
	if err != nil {
		t.Fatal(err)
	}
	o.exec(`INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES (?, '0000019a1b2c-0400', ?, 1)`, db.ScopeFinance, string(bad))
	o.transaction("valid")
	rep := o.sync()
	if rep.Written != 1 || rep.Unwritten != 1 {
		t.Errorf("written %d, unwritten %d; want 1 and 1", rep.Written, rep.Unwritten)
	}
	if n := o.count(`SELECT COUNT(*) FROM sync_outbox`); n != 1 {
		t.Errorf("%d changes in the outbox, want the invalid one", n)
	}
	r.sync()
	if st, seq := r.stream(o.dev.ID, db.ScopeFinance); st != StatusOK || seq != 1 {
		t.Errorf("o's stream %s at %d", st, seq)
	}
	if n := r.count(`SELECT COUNT(*) FROM finance_transactions WHERE description = 'valid'`); n != 1 {
		t.Error("valid change missing")
	}
}

// A rebuild (§17.4) is not stopped by an invalid change of this device's own:
// it keeps the change waiting, and in the outbox.
func TestRebuildWithInvalidOwnChange(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	b.member(1, "Accepted", "B")
	b.sync()
	a.sync()
	c.sync()
	y := b.member(2, "Beyond", "Cutoff")
	b.sync()
	own := c.member(3, "Own", "Change")
	c.sync()
	for _, q := range []string{
		`INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES (?, '0000019a1b2c-0400', ?, 1)`,
		`INSERT INTO sync_history (scope, hlc, op, clock_epoch, device_id, seq, tbl, pk) VALUES (?, '0000019a1b2c-0400', ?, 1, '` + c.dev.ID + `', 1, 'members', '{"id":"` + own.ID + `"}')`,
	} {
		c.exec(q, db.ScopeMembersCore, `{"t":"members","pk":{"id":"`+own.ID+`"},"hlc":"0000019a1b2c-0400","set":{"last_name":null}}`)
	}
	if _, err := a.club.Revoke(ctx, b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if rep := c.sync(); len(rep.Rebuilt) == 0 {
		t.Fatal("c did not rebuild")
	}
	if n := c.count(`SELECT COUNT(*) FROM members WHERE id = ?`, y.ID); n != 0 {
		t.Error("change beyond the cutoff survived the rebuild")
	}
	if n := c.count(`SELECT COUNT(*) FROM members WHERE id = ? AND last_name = 'Change'`, own.ID); n != 1 {
		t.Error("c lost its own member")
	}
	if n, p := c.count(`SELECT COUNT(*) FROM sync_outbox`), c.count(`SELECT COUNT(*) FROM sync_pending`); n != 1 || p != 2 {
		t.Errorf("%d in the outbox, %d waiting; want 1 and 2", n, p)
	}
}

// An app version without the check may have gone past an invalid segment
// (its value lost or waited). No base ever reaches it, so a rebuild for
// another reason goes back to the segment before it instead of staying
// pending for good, and the stream is then quarantined as everywhere else.
func TestRebuildPastAcceptedInvalidSegment(t *testing.T) {
	t.Parallel()
	mem, a, w, o, r := valueClub(t)
	good := w.craft(craft{scope: db.ScopeMembersCore, seq: 1, ops: []op.Op{memberOp("good", "0000019a1b2c-0002", 7)}})
	bad := w.craft(craft{scope: db.ScopeMembersCore, seq: 2, prev: strp(wire.Hash(good)), ops: []op.Op{
		{T: "members", PK: map[string]any{"id": "m0"}, HLC: "0000019a1b2c-0003", Set: map[string]any{"first_name": nil}}}})
	mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1), good)
	a.sync()
	r.sync()
	mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 2), bad)
	r.exec(`UPDATE sync_streams SET seq = 2, hash = ? WHERE device_id = ? AND scope = ?`, wire.Hash(bad), w.dev.ID, db.ScopeMembersCore)
	beyond := o.member(9, "Beyond", "Cutoff")
	o.sync()
	r.sync()
	own := r.member(10, "Own", "Change")
	if _, err := a.club.Revoke(ctx, o.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if rep := r.sync(); len(rep.Rebuilt) == 0 {
		t.Fatalf("r did not rebuild: %+v", r.pending())
	}
	for range DefaultMaxAttempts {
		r.sync()
	}
	if st, seq := r.stream(w.dev.ID, db.ScopeMembersCore); st != StatusQuarantined || seq != 1 {
		t.Errorf("w's stream %s at %d, want %s at 1", st, seq, StatusQuarantined)
	}
	for id, want := range map[string]int{"m0": 1, "good": 1, own.ID: 1, beyond.ID: 0} {
		if n := r.count(`SELECT COUNT(*) FROM members WHERE id = ?`, id); n != want {
			t.Errorf("%d rows of %s, want %d", n, id, want)
		}
	}
}

// Positions are lowered, and streams read back to their start, only if no
// base reaches them: here a snapshot of a device that had gone past the
// invalid segment too covers it, and the rebuild keeps the position.
func TestRebuildFromSnapshotPastInvalidSegment(t *testing.T) {
	t.Parallel()
	mem, a, w, o, r := valueClub(t)
	bad := w.craft(craft{scope: db.ScopeMembersCore, seq: 1, ops: []op.Op{
		{T: "members", PK: map[string]any{"id": "m0"}, HLC: "0000019a1b2c-0003", Set: map[string]any{"first_name": nil}}}})
	mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1), bad)
	a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	r.exec(`INSERT INTO sync_streams (device_id, scope, seq, hash, status) VALUES (?, ?, 1, ?, 'ok')
		ON CONFLICT (device_id, scope) DO UPDATE SET seq = 1, hash = excluded.hash`, w.dev.ID, db.ScopeMembersCore, wire.Hash(bad))
	o.member(9, "Beyond", "Cutoff")
	o.sync()
	r.sync()
	if _, err := a.club.Revoke(ctx, o.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if rep, err := revalidateUnpinned(t, r, false); err != nil || len(rep.Rebuilt) == 0 {
		t.Fatalf("r did not rebuild: %+v, %v", r.pending(), err)
	}
	if st, seq := r.stream(w.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 1 {
		t.Errorf("w's stream %s at %d, want %s at 1", st, seq, StatusOK)
	}
}

// A segment that is valid by its own schema version but whose upcasted
// values this app's tables refuse is not the author's fault: the stream
// waits for an app update and is not quarantined.
func TestUpcastToRefusedValueWaits(t *testing.T) {
	changesPackageState(t)
	mem, _, w, _, r := valueClub(t)
	last := upcasters[resolutionElectionSchema-1]
	t.Cleanup(func() { upcasters[resolutionElectionSchema-1] = last })
	upcasters[resolutionElectionSchema-1] = func(ops []op.Op) ([]op.Op, error) {
		ops[0].Set["type"] = badValue
		return ops, nil
	}
	mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeFinance, 1), w.craft(craft{scope: db.ScopeFinance, seq: 1,
		schema: resolutionElectionSchema - 1, ops: []op.Op{transactionOp("t1", "0000019a1b2c-0200", "income")}}))
	for range DefaultMaxAttempts + 1 {
		r.sync()
	}
	if st, seq := r.stream(w.dev.ID, db.ScopeFinance); st != StatusWaiting || seq != 0 {
		t.Errorf("stream %s at %d, want %s at 0", st, seq, StatusWaiting)
	}
	upcasters[resolutionElectionSchema-1] = last
	r.sync()
	if st, seq := r.stream(w.dev.ID, db.ScopeFinance); st != StatusOK || seq != 1 {
		t.Errorf("after the update: stream %s at %d, want %s at 1", st, seq, StatusOK)
	}
}
