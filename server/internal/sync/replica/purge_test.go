package replica

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

const tombstone = "2027-03-01T10:00:00.000Z"

// notErased lists every synced table that a purge may not target in schema
// version 9, with the reason (ADR 0004, section 3). A new synced table fails
// TestPurgeAllowlistCoversSyncedTables until someone decides: on the
// allowlist with a new schema version, or here with a reason (§15.3).
var notErased = map[string]string{
	"roles":                         "club data",
	"groups":                        "club data",
	"sections":                      "club data",
	"tasks":                         "club data; assignee and linked member are ids only",
	"qualification_types":           "club data",
	"group_qualification_rules":     "club data",
	"households":                    "club data (payer reference cleared on delete)",
	"events":                        "club data",
	"event_audiences":               "ids only",
	"event_exceptions":              "club data",
	"assemblies":                    "club data",
	"assembly_agenda_items":         "club data",
	"assembly_resolutions":          "club data",
	"sepa_creditor":                 "club data",
	"sepa_runs":                     "finance record (§ 147 AO)",
	"sepa_run_items":                "finance record (§ 147 AO)",
	"finance_transaction_bank":      "finance record (§ 147 AO)",
	"finance_transactions":          "finance record (§ 147 AO)",
	"member_fees":                   "finance record (§ 147 AO)",
	"fee_models":                    "club data",
	"member_fee_models":             "finance record: tariff of kept charges",
	"fee_runs":                      "finance record (§ 147 AO)",
	"fee_charges":                   "finance record (§ 147 AO)",
	"member_fee_payments":           "finance record (§ 147 AO)",
	"donation_settings":             "club data",
	"donors":                        "not members",
	"finance_transaction_donations": "finance record (§ 147 AO)",
	"donation_receipts":             "finance record (§ 50 EStDV)",
	"donation_receipt_items":        "finance record (§ 50 EStDV)",
	"inventory_items":               "club data",
	"inventory_item_status":         "club data",
	"inventory_maintenance":         "club data",
}

// Every synced table is either on the allowlist of the purge schema, in the
// scope the registry gives it, or on the explicit "not erased" list; never
// both. The allowlist is a written-out constant, so this test is what
// notices a new synced table.
func TestPurgeAllowlistCoversSyncedTables(t *testing.T) {
	allow := PurgeAllowlist(PurgeSchema)
	if len(allow) != 14 {
		t.Errorf("allowlist of schema %d has %d tables, want the 14 of ADR 0004", PurgeSchema, len(allow))
	}
	for _, st := range db.SyncedTables {
		s, listed := allow[st.Name]
		_, kept := notErased[st.Name]
		switch {
		case listed && kept:
			t.Errorf("%s is on the allowlist and on the not-erased list", st.Name)
		case !listed && !kept:
			t.Errorf("%s is neither on the allowlist nor on the not-erased list: decide (ADR 0004, section 3)", st.Name)
		case listed && s != st.Scope:
			t.Errorf("%s: allowlist scope %s, registry scope %s", st.Name, s, st.Scope)
		}
	}
	for name := range allow {
		if _, ok := db.SyncedTable(name); !ok {
			t.Errorf("allowlist names %s, which is not a synced table", name)
		}
	}
	for name := range notErased {
		if _, ok := db.SyncedTable(name); !ok {
			t.Errorf("not-erased list names %s, which is not a synced table", name)
		}
	}
	for _, v := range []int{0, 1, PurgeSchema - 1} {
		if n := len(PurgeAllowlist(v)); n != 0 {
			t.Errorf("schema %d admits purges on %d tables", v, n)
		}
	}
	if !maps.Equal(PurgeAllowlist(PurgeSchema+5), allow) {
		t.Error("a later schema without its own list does not inherit the list of the purge schema")
	}
}

// A ["*"] purge clears exactly the columns ADR 0004 lists per table: keys,
// foreign keys and timestamps stay.
func TestPurgeableColumnsMatchADR(t *testing.T) {
	conn := open(t)
	want := map[string][]string{
		"members":               {"birthday", "comment", "entry_date", "exit_date", "first_name", "gender", "last_name", "number"},
		"member_roles":          nil,
		"member_groups":         nil,
		"member_sections":       nil,
		"member_honors":         {"honor_date", "kind", "milestone", "note", "title"},
		"member_membership":     {"years_adjust"},
		"member_qualifications": {"expiry_date", "issued_date", "note"},
		"household_members":     nil,
		"event_attendance":      {"status"},
		"member_contacts":       {"city", "email", "phone", "phone_mobile", "postal_code", "state", "street"},
		"member_guardians":      {"email", "name", "phone", "relation"},
		"member_bank_details":   {"account_holder", "bank_name", "bic", "iban", "sepa_mandate_date"},
		"member_sepa_mandates":  {"mandate_reference"},
		"inventory_loans":       {"due_date", "loaned_at", "notes", "returned_at"},
	}
	for table := range PurgeAllowlist(PurgeSchema) {
		m, err := meta(ctx, conn, table)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.purgeable(); !slices.Equal(got, want[table]) {
			t.Errorf("%s: purge clears %v, want %v", table, got, want[table])
		}
	}
}

func purgeOp(table string, pk map[string]any, hlcStr string) op.Op {
	return op.Op{T: table, PK: pk, HLC: hlcStr, Set: map[string]any{"deleted_at": tombstone}, Purge: []string{PurgeAll}}
}

// The receiver rules of §15.3 (§13.2 check 11) that do not depend on the
// ACL: allowlist of the segment's schema version, only ["*"], and a set
// that holds the tombstone and nothing else.
func TestValidatePurge(t *testing.T) {
	conn := open(t)
	ts := "0000019a1b2c-0001"
	m := map[string]any{"id": "m"}
	cases := []struct {
		name   string
		scope  db.Scope
		schema int
		o      op.Op
		ok     bool
	}{
		{name: "member", scope: db.ScopeMembersCore, o: purgeOp("members", m, ts), ok: true},
		{name: "bank details", scope: db.ScopeMembersBank, o: purgeOp("member_bank_details", map[string]any{"member_id": "m"}, ts), ok: true},
		{name: "loan", scope: db.ScopeInventory, o: purgeOp("inventory_loans", m, ts), ok: true},
		{name: "schema before purges", scope: db.ScopeMembersCore, schema: PurgeSchema - 1, o: purgeOp("members", m, ts)},
		{name: "list of columns", scope: db.ScopeMembersCore, o: op.Op{T: "members", PK: m, HLC: ts,
			Set: map[string]any{"deleted_at": tombstone}, Purge: []string{"first_name"}}},
		{name: "star and a column", scope: db.ScopeMembersCore, o: op.Op{T: "members", PK: m, HLC: ts,
			Set: map[string]any{"deleted_at": tombstone}, Purge: []string{"*", "first_name"}}},
		{name: "empty purge list", scope: db.ScopeMembersCore, o: op.Op{T: "members", PK: m, HLC: ts,
			Set: map[string]any{"deleted_at": tombstone}, Purge: []string{}}},
		{name: "without tombstone", scope: db.ScopeMembersCore, o: op.Op{T: "members", PK: m, HLC: ts,
			Set: map[string]any{"comment": "x"}, Purge: []string{PurgeAll}}},
		{name: "tombstone null", scope: db.ScopeMembersCore, o: op.Op{T: "members", PK: m, HLC: ts,
			Set: map[string]any{"deleted_at": nil}, Purge: []string{PurgeAll}}},
		{name: "set holds more than the tombstone", scope: db.ScopeMembersCore, o: op.Op{T: "members", PK: m, HLC: ts,
			Set: map[string]any{"deleted_at": tombstone, "first_name": "X"}, Purge: []string{PurgeAll}}},
		{name: "only purge, no set", scope: db.ScopeMembersCore, o: op.Op{T: "members", PK: m, HLC: ts, Purge: []string{PurgeAll}}},
	}
	// Every synced table outside the allowlist, in its own scope: finance
	// and SEPA tables, finance_transaction_bank and donors among them.
	for name := range notErased {
		st, _ := db.SyncedTable(name)
		pk := map[string]any{}
		for _, c := range st.PK {
			pk[c] = "x"
		}
		cases = append(cases, struct {
			name   string
			scope  db.Scope
			schema int
			o      op.Op
			ok     bool
		}{name: "not on the allowlist: " + name, scope: st.Scope, o: purgeOp(name, pk, ts)})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			schema := tc.schema
			if schema == 0 {
				schema = PurgeSchema
			}
			err := Validate(ctx, conn, schema, tc.scope, &tc.o)
			if tc.ok {
				if err != nil {
					t.Fatalf("rejected: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidPurge) || !errors.Is(err, ErrInvalidOp) {
				t.Fatalf("got %v, want ErrInvalidPurge", err)
			}
		})
	}
	// A table of the allowlist in another scope is not in that scope at all.
	o := purgeOp("members", m, ts)
	if err := Validate(ctx, conn, PurgeSchema, db.ScopeMembersBank, &o); !errors.Is(err, ErrInvalidOp) {
		t.Errorf("members in members.bank: %v", err)
	}
}

func purgeChange(id, hlcStr, dev, deletedAt string) Change {
	return Change{T: "members", PK: map[string]any{"id": id}, Set: map[string]any{"deleted_at": deletedAt},
		Purge: []string{PurgeAll}, Clock: Clock{Epoch: 1, HLC: hlcStr, Device: dev}}
}

// purgeState returns the member rows with every column, and all field
// clocks with their purge flags.
func purgeState(t *testing.T, conn *sql.DB) string {
	t.Helper()
	var rows, clocks string
	if err := conn.QueryRow(`SELECT COALESCE(group_concat(x, '|'), '') FROM (
		SELECT id || ',' || quote(number) || ',' || quote(first_name) || ',' || quote(last_name) || ',' || quote(birthday) || ',' ||
		  quote(comment) || ',' || quote(gender) || ',' || quote(created_at) || ',' || quote(deleted_at) || ',' || updated_at AS x
		FROM members ORDER BY id)`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT COALESCE(group_concat(x, '|'), '') FROM (
		SELECT pk || ' ' || col || ' ' || clock_epoch || ' ' || hlc || ' ' || device_id || ' ' || purged AS x
		FROM sync_field_clock ORDER BY pk, col)`).Scan(&clocks); err != nil {
		t.Fatal(err)
	}
	return rows + "#" + clocks
}

// A purge is absorbing and independent of arrival order (§15.3 rule 4):
// edits older or newer than the purge, a restore and a second purge end in
// the same values and clocks in every order, the erased values do not come
// back, and the tombstone is the one of the newest purge.
func TestPurgeAbsorbingOrderIndependent(t *testing.T) {
	changes := []Change{
		member("m", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m", "number": int64(7), "first_name": "Erika",
			"last_name": "Muster", "birthday": "1990-01-01", "comment": "c", "created_at": "2026-01-01T00:00:00.000Z"}),
		member("m", "0000019a1b2c-0003", devB, 1, map[string]any{"first_name": "Older than purge 2"}),
		purgeChange("m", "0000019a1b2c-0002", devA, "2027-01-01T00:00:00.000Z"),
		purgeChange("m", "0000019a1b2c-0004", devB, tombstone),
		member("m", "0000019a1b2c-0009", devB, 1, map[string]any{"comment": "newer than every purge", "gender": "female"}),
		member("m", "0000019a1b2c-000a", devA, 1, map[string]any{"deleted_at": nil}),
		member("m", "0000019a1b2c-000b", devA, 2, map[string]any{"last_name": "higher epoch", "number": int64(8)}),
	}
	perms := [][]int{
		{0, 1, 2, 3, 4, 5, 6}, {6, 5, 4, 3, 2, 1, 0}, {2, 3, 0, 1, 4, 5, 6}, {3, 6, 1, 5, 0, 4, 2},
		{0, 4, 5, 6, 1, 3, 2}, {2, 0, 3, 4, 1, 6, 5},
	}
	var want string
	for i, p := range perms {
		conn := open(t)
		var seq []Change
		for _, j := range p {
			seq = append(seq, changes[j])
		}
		apply(t, conn, seq...)
		apply(t, conn, seq...) // idempotent
		got := purgeState(t, conn)
		if i == 0 {
			want = got
			continue
		}
		if got != want {
			t.Errorf("order %v:\n%s\nwant\n%s", p, got, want)
		}
	}
	// Erased: NOT NULL columns get 0 or '', nullable ones NULL; created_at
	// and the id stay; the tombstone is the newest purge's.
	if !strings.HasPrefix(want, "m,0,'','',NULL,NULL,NULL,'2026-01-01T00:00:00.000Z','"+tombstone+"',") {
		t.Errorf("state %s", want)
	}
	for _, col := range []string{"*", "first_name", "last_name", "number", "birthday", "comment", "gender", "entry_date", "exit_date"} {
		if !strings.Contains(want, `{"id":"m"} `+col+` 1 0000019a1b2c-0004 `+devB+` 1`) {
			t.Errorf("%s has no purge mark with the newest purge's clock: %s", col, want)
		}
	}
	if !strings.Contains(want, `{"id":"m"} deleted_at 1 0000019a1b2c-0004 `+devB+` 0`) {
		t.Errorf("deleted_at does not carry the newest purge's clock: %s", want)
	}
	for _, v := range []string{"Erika", "Muster", "Older", "newer", "female", "higher epoch"} {
		if strings.Contains(want, v) {
			t.Errorf("erased value %q is still there: %s", v, want)
		}
	}
}

// A purge of a row that does not exist yet waits like any change without
// its row; once the row arrives, it is erased (§13.3 step 5).
func TestPurgeBeforeInsertWaits(t *testing.T) {
	conn := open(t)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplier(ctx, tx)
	// members has no foreign key and erased values for every NOT NULL
	// column, yet the purge does not create the row.
	res, err := a.Apply(purgeChange("m", "0000019a1b2c-0002", devA, tombstone))
	if err != nil || res.Pending == "" {
		t.Fatalf("purge of a missing row: %+v, %v", res, err)
	}
	var rows int
	tx.QueryRow(`SELECT (SELECT COUNT(*) FROM members) + (SELECT COUNT(*) FROM sync_field_clock)`).Scan(&rows)
	if rows != 0 {
		t.Errorf("purge of a missing row wrote %d rows", rows)
	}
	tx.Rollback()

	apply(t, conn,
		Change{T: "member_contacts", PK: map[string]any{"member_id": "m"}, Set: map[string]any{"deleted_at": tombstone},
			Purge: []string{PurgeAll}, Clock: Clock{Epoch: 1, HLC: "0000019a1b2c-0002", Device: devA}},
		member("m", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m", "number": int64(1), "first_name": "A", "last_name": "B"}),
		Change{T: "member_contacts", PK: map[string]any{"member_id": "m"}, Set: map[string]any{"member_id": "m", "email": "a@example.org", "city": "Kiel"},
			Clock: Clock{Epoch: 1, HLC: "0000019a1b2c-0001", Device: devA}},
	)
	var email, city sql.NullString
	var deleted string
	if err := conn.QueryRow(`SELECT email, city, deleted_at FROM member_contacts WHERE member_id = 'm'`).Scan(&email, &city, &deleted); err != nil {
		t.Fatal(err)
	}
	if email.Valid || city.Valid || deleted != tombstone {
		t.Errorf("contact after purge: %v %v %s", email, city, deleted)
	}
	var pending int
	conn.QueryRow(`SELECT COUNT(*) FROM sync_pending`).Scan(&pending)
	if pending != 0 {
		t.Errorf("%d changes still pending", pending)
	}
}

// Applying a purge removes the erased values from sync_history, sync_outbox
// and sync_pending in the same transaction, and ScrubOp keeps later copies
// of ops free of them (§15.3 rule 5).
func TestPurgeScrubsLocalTraces(t *testing.T) {
	conn := open(t)
	apply(t, conn, member("m", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m", "number": int64(1), "first_name": "Erika", "last_name": "Muster"}))
	insert := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	edit := op.Op{T: "members", PK: map[string]any{"id": "m"}, HLC: "0000019a1b2c-0003", Set: map[string]any{"first_name": "Erika", "comment": "secret", "created_at": "2026-01-01T00:00:00.000Z"}}
	other := op.Op{T: "members", PK: map[string]any{"id": "n"}, HLC: "0000019a1b2c-0003", Set: map[string]any{"first_name": "Other"}}
	raw := func(o op.Op) string { b, _ := json.Marshal(o); return string(b) }
	insert(`INSERT INTO sync_history (scope, device_id, seq, tbl, pk, clock_epoch, hlc, op) VALUES ('members.core', ?, 1, 'members', ?, 1, ?, ?)`,
		devB, op.EncodePK(edit.PK), edit.HLC, raw(edit))
	insert(`INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES ('members.core', ?, ?, 1)`, edit.HLC, raw(edit))
	insert(`INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES ('members.core', ?, ?, 1)`, other.HLC, raw(other))
	pendingCh, _ := json.Marshal(Change{T: "members", PK: edit.PK, Set: edit.Set, Clock: Clock{Epoch: 1, HLC: edit.HLC, Device: devB}})
	insert(`INSERT INTO sync_pending (scope, device_id, clock_epoch, hlc, op, reason) VALUES ('members.core', ?, 1, ?, ?, 'test')`, devB, edit.HLC, string(pendingCh))
	// Outbox entries of other rows that cannot be decoded are skipped; they
	// do not block the purge. (sync_pending is decoded as a whole by every
	// retry round, so it cannot hold such entries.)
	broken := []string{`not json`, `{"t":"members","pk":"n"}`, `{"t":"members","pk":{"id":"n"},"set":[1]}`, `{"t":"member_contacts","pk":{"member_id":"m"},"set":[1]}`}
	for _, b := range broken {
		insert(`INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES ('members.core', ?, ?, 1)`, other.HLC, b)
	}

	apply(t, conn, purgeChange("m", "0000019a1b2c-0002", devA, tombstone))
	for _, b := range broken {
		var n int
		conn.QueryRow(`SELECT COUNT(*) FROM sync_outbox WHERE op = ?`, b).Scan(&n)
		if n != 1 {
			t.Errorf("outbox entry %s of another row changed: %d copies left", b, n)
		}
	}

	var dump string
	if err := conn.QueryRow(`SELECT (SELECT group_concat(op, '|') FROM sync_history) || '#' || (SELECT group_concat(op, '|') FROM sync_outbox) || '#' ||
		COALESCE((SELECT group_concat(op, '|') FROM sync_pending), '')`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"Erika", "secret"} {
		if strings.Contains(dump, v) {
			t.Errorf("erased value %q left in local traces: %s", v, dump)
		}
	}
	for _, v := range []string{"Other", "2026-01-01T00:00:00.000Z"} {
		if !strings.Contains(dump, v) {
			t.Errorf("value %q of another row or a kept column was removed: %s", v, dump)
		}
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	late := op.Op{T: "members", PK: map[string]any{"id": "m"}, HLC: "0000019a1b2c-0009", Set: map[string]any{"last_name": "Late", "created_at": "x"}}
	if err := ScrubOp(ctx, tx, &late); err != nil {
		t.Fatal(err)
	}
	if late.Set["last_name"] != "" || late.Set["created_at"] != "x" {
		t.Errorf("scrubbed op %v", late.Set)
	}
}

// A change that was not sent yet loses the purged columns, and goes away if it
// has no other: erased values would overwrite those of the others if the purge
// does not count (§8.3). An insert, told by its key columns, keeps the columns
// the row needs, whether it names created_at or not. If another device made the
// purge, it does so only in a table whose rows no two devices can both make.
func TestPurgeDropsColumnsOfUnsentChanges(t *testing.T) {
	conn := open(t)
	if _, err := conn.Exec(`UPDATE sync_device SET device_id = ?`, devA); err != nil {
		t.Fatal(err)
	}
	apply(t, conn,
		member("m", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m", "number": int64(1), "first_name": "Erika", "last_name": "Muster"}),
		Change{T: "member_membership", PK: map[string]any{"member_id": "m"}, Set: map[string]any{"member_id": "m", "years_adjust": int64(5)},
			Clock: Clock{Epoch: 1, HLC: "0000019a1b2c-0001", Device: devA}})
	id, ref := `"pk":{"id":"m"}`, `"pk":{"member_id":"m"}`
	for _, c := range [][3]string{ // the change, what is left of it, and the author of the purge
		{`{"t":"members",` + id + `,"hlc":"1","set":{"first_name":"A","comment":null}}`, ``, devA},
		{`{"t":"members",` + id + `,"hlc":"2","set":{"first_name":"A","deleted_at":"x"}}`, `{"t":"members",` + id + `,"hlc":"2","set":{"deleted_at":"x"}}`, devB},
		{`{"t":"members",` + id + `,"hlc":"3","set":{"id":"m","number":1,"first_name":"A","last_name":"B","comment":"C"}}`,
			`{"t":"members",` + id + `,"hlc":"3","set":{"first_name":"","id":"m","last_name":"","number":0}}`, devA},
		{`{"t":"members",` + id + `,"hlc":"3","set":{"id":"m","number":1,"first_name":"A","last_name":"B","comment":"C"}}`,
			`{"t":"members",` + id + `,"hlc":"3","set":{"first_name":"","id":"m","last_name":"","number":0}}`, devB},
		{`{"t":"member_membership",` + ref + `,"hlc":"4","set":{"years_adjust":7,"created_at":"x"}}`,
			`{"t":"member_membership",` + ref + `,"hlc":"4","set":{"created_at":"x"}}`, devA},
		{`{"t":"member_membership",` + ref + `,"hlc":"5","set":{"member_id":"m","years_adjust":7}}`,
			`{"t":"member_membership",` + ref + `,"hlc":"5","set":{"member_id":"m","years_adjust":0}}`, devA},
		{`{"t":"member_membership",` + ref + `,"hlc":"5","set":{"member_id":"m","years_adjust":7}}`,
			`{"t":"member_membership",` + ref + `,"hlc":"5","set":{"member_id":"m"}}`, devB},
	} {
		if _, err := conn.Exec(`DELETE FROM sync_outbox`); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(`INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES ('members.core', '1', ?, 1)`, c[0]); err != nil {
			t.Fatal(err)
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		purge := purgeChange("m", "0000019a1b2c-0002", c[2], tombstone)
		if strings.Contains(c[0], "member_membership") {
			purge.T, purge.PK = "member_membership", map[string]any{"member_id": "m"}
		}
		if _, err := NewApplier(ctx, tx).Apply(purge); err != nil {
			t.Fatal(err)
		}
		var got sql.NullString
		if err := tx.QueryRow(`SELECT group_concat(op, '|') FROM sync_outbox`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got.String != c[1] {
			t.Errorf("%s\nbecame %s\nwant   %s", c[0], got.String, c[1])
		}
		tx.Rollback()
	}
}

// The author of a purge that still waits for its row decides in the same way.
func TestDropPurgedWithWaitingPurge(t *testing.T) {
	conn := open(t)
	if _, err := conn.Exec(`UPDATE sync_device SET device_id = ?`, devA); err != nil {
		t.Fatal(err)
	}
	pk := map[string]any{"member_id": "m"}
	for author, want := range map[string]map[string]any{
		devA: {"member_id": "m", "years_adjust": int64(0)},
		devB: {"member_id": "m"},
	} {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		purge := purgeChange("m", "0000019a1b2c-0002", author, tombstone)
		purge.T, purge.PK = "member_membership", pk
		if err := AddPending(ctx, tx, db.ScopeMembersCore, purge, "row missing"); err != nil {
			t.Fatal(err)
		}
		o := op.Op{T: "member_membership", PK: pk, HLC: "0000019a1b2c-0001", Set: map[string]any{"member_id": "m", "years_adjust": int64(7)}}
		if changed, err := DropPurged(ctx, tx, &o, true); err != nil || !changed || !maps.Equal(o.Set, want) {
			t.Errorf("purge by %s: %v, changed %v, %v", author, o.Set, changed, err)
		}
		tx.Rollback()
	}
}

// A new row gets the column a purge took back with the erased value, unless a change
// of another device that counts is known to make the row.
func TestCompleteInsert(t *testing.T) {
	conn := open(t)
	if _, err := conn.Exec(`UPDATE sync_device SET device_id = ?`, devA); err != nil {
		t.Fatal(err)
	}
	history := func(device, set string) string {
		return `INSERT INTO sync_history (scope, device_id, seq, tbl, pk, clock_epoch, hlc, op) VALUES ('members.core', '` + device + `', 5,
			'member_membership', '{"member_id":"m"}', 1, '1', '{"t":"member_membership","pk":{"member_id":"m"},"hlc":"1","set":` + set + `}')`
	}
	clock := func(device string, purged string) string {
		return `INSERT INTO sync_field_clock (tbl, pk, col, hlc, device_id, clock_epoch, purged)
			VALUES ('member_membership', '{"member_id":"m"}', 'years_adjust', '1', ` + device + `, 1, ` + purged + `)`
	}
	row, years := map[string]any{"member_id": "m", "created_at": "x"}, `{"member_id":"m","years_adjust":3}`
	for name, c := range map[string]struct {
		known   string // what the database holds
		set     map[string]any
		revoked map[string]uint64
		want    bool
	}{
		"nothing known":             {set: row, want: true},
		"other device":              {known: history(devB, years), set: row},
		"other device, no value":    {known: history(devB, `{"member_id":"m"}`), set: row, want: true},
		"own change":                {known: history(devA, years), set: row, want: true},
		"revoked, up to the cutoff": {known: history(devB, years), set: row, revoked: map[string]uint64{devB: 5}},
		"revoked, after the cutoff": {known: history(devB, years), set: row, revoked: map[string]uint64{devB: 4}, want: true},
		"clock":                     {known: clock(`'`+devB+`'`, "0"), set: row},
		"clock of a revoked device": {known: clock(`'`+devB+`'`, "0"), set: row, revoked: map[string]uint64{devB: 5}, want: true},
		"clock of a purge":          {known: clock(`'`+devB+`'`, "1"), set: row, want: true},
		"own clock":                 {known: clock(`'`+devA+`'`, "0"), set: row, want: true},
		"clock from before sync":    {known: clock(`NULL`, "0"), set: row, want: true},
		"no new row":                {set: map[string]any{"created_at": "x"}},
		"complete":                  {set: map[string]any{"member_id": "m", "years_adjust": int64(7)}},
	} {
		t.Run(name, func(t *testing.T) {
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if c.known != "" {
				if _, err := tx.Exec(c.known); err != nil {
					t.Fatal(err)
				}
			}
			o := op.Op{T: "member_membership", PK: map[string]any{"member_id": "m"}, HLC: "2", Set: maps.Clone(c.set)}
			want := maps.Clone(c.set)
			if c.want {
				want["years_adjust"] = int64(0)
			}
			if done, err := CompleteInsert(ctx, tx, &o, c.revoked); err != nil || done != c.want || !maps.Equal(o.Set, want) {
				t.Errorf("%v, completed %v, %v", o.Set, done, err)
			}
		})
	}
}

// A stored entry of the purged row that cannot be decoded fails the purge:
// its values could not be erased, so nothing of the purge is written.
func TestPurgeFailsOnUndecodableTraceOfItsRow(t *testing.T) {
	for _, tbl := range []string{"sync_outbox", "sync_pending"} {
		t.Run(tbl, func(t *testing.T) {
			conn := open(t)
			apply(t, conn, member("m", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m", "number": int64(1), "first_name": "Erika", "last_name": "Muster"}))
			bad := `{"t":"members","pk":{"id":"m"},"set":[1]}`
			q := `INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES ('members.core', '0000019a1b2c-0003', ?, 1)`
			if tbl == "sync_pending" {
				q = `INSERT INTO sync_pending (scope, device_id, clock_epoch, hlc, op, reason) VALUES ('members.core', '` + devB + `', 1, '0000019a1b2c-0003', ?, 'test')`
			}
			if _, err := conn.Exec(q, bad); err != nil {
				t.Fatal(err)
			}
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := NewApplier(ctx, tx).Apply(purgeChange("m", "0000019a1b2c-0002", devA, tombstone)); err == nil || !strings.Contains(err.Error(), "erase members") {
				t.Errorf("purge applied although a stored entry of its row could not be erased: %v", err)
			}
		})
	}
}

// A snapshot of a purged row holds erased values and the purge mark; a
// device that starts from it keeps the absorbing rule. Marks must meet the
// rules of the snapshot's schema version.
func TestSnapshotPurgeMarks(t *testing.T) {
	src := open(t)
	apply(t, src,
		member("m", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m", "number": int64(1), "first_name": "Erika", "last_name": "Muster",
			"comment": "secret", "created_at": "2026-01-01T00:00:00.000Z"}),
		purgeChange("m", "0000019a1b2c-0002", devA, tombstone),
	)
	tx, err := src.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := ReadState(ctx, tx, db.ScopeMembersCore)
	tx.Rollback()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := snap.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"Erika", "Muster", "secret"} {
		if strings.Contains(string(plain), v) {
			t.Errorf("snapshot holds erased value %q", v)
		}
	}
	if !strings.Contains(string(plain), `"purge":["*"]`) {
		t.Errorf("snapshot without purge mark: %s", plain)
	}

	dst := open(t)
	if _, err := DecodeSnapshot(ctx, dst, PurgeSchema-1, db.ScopeMembersCore, plain); !errors.Is(err, ErrInvalidPurge) {
		t.Errorf("purge mark in a snapshot of schema %d: %v", PurgeSchema-1, err)
	}
	decoded, err := DecodeSnapshot(ctx, dst, PurgeSchema, db.ScopeMembersCore, plain)
	if err != nil {
		t.Fatal(err)
	}
	tx, err = dst.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewApplier(ctx, tx).Load(db.ScopeMembersCore, decoded); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got, want := purgeState(t, dst), purgeState(t, src); got != want {
		t.Errorf("loaded state differs:\n%s\nwant\n%s", got, want)
	}
	// An older edit that arrives after the snapshot is ignored.
	apply(t, dst, member("m", "0000019a1b2c-0001", devB, 1, map[string]any{"first_name": "Erika", "deleted_at": nil}))
	if got, want := purgeState(t, dst), purgeState(t, src); got != want {
		t.Errorf("older edit changed the purged row:\n%s\nwant\n%s", got, want)
	}

	// Broken marks make the snapshot invalid.
	mutate := func(f func(r map[string]any)) []byte {
		var s map[string]any
		if err := json.Unmarshal(plain, &s); err != nil {
			t.Fatal(err)
		}
		for _, r := range s["rows"].([]any) {
			f(r.(map[string]any))
		}
		b, _ := json.Marshal(s)
		return b
	}
	for name, bad := range map[string][]byte{
		"list of columns": mutate(func(r map[string]any) { r["purge"] = []string{"first_name"} }),
		"empty purge":     mutate(func(r map[string]any) { r["purge"] = []string{} }),
		"no tombstone": mutate(func(r map[string]any) {
			delete(r["cells"].(map[string]any), "deleted_at")
		}),
	} {
		if _, err := DecodeSnapshot(ctx, dst, PurgeSchema, db.ScopeMembersCore, bad); !errors.Is(err, ErrInvalidPurge) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A mark on a table outside the allowlist.
	fin := []byte(`{"rows":[{"t":"donors","pk":{"id":"d"},"cells":{"id":{"v":"d","e":0,"h":"","d":""},"name":{"v":"","e":0,"h":"","d":""},` +
		`"deleted_at":{"v":"` + tombstone + `","e":1,"h":"0000019a1b2c-0002","d":"` + devA + `"}},"purge":["*"]}],"pending":[]}`)
	if _, err := DecodeSnapshot(ctx, dst, PurgeSchema, db.ScopeFinance, fin); !errors.Is(err, ErrInvalidPurge) {
		t.Errorf("purge mark on donors: %v", err)
	}
	// A purge change waiting in pending is checked like a purge op.
	pend := []byte(`{"rows":[],"pending":[{"t":"donors","pk":{"id":"d"},"set":{"deleted_at":"` + tombstone + `"},` +
		`"clock":{"e":1,"h":"0000019a1b2c-0002","d":"` + devA + `"},"purge":["*"]}]}`)
	if _, err := DecodeSnapshot(ctx, dst, PurgeSchema, db.ScopeFinance, pend); !errors.Is(err, ErrInvalidPurge) {
		t.Errorf("pending purge on donors: %v", err)
	}
}

// The erased value depends only on the column: NULL if nullable, else a
// constant default, else ” or 0.
func TestErasedValue(t *testing.T) {
	ns := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	for _, tc := range []struct {
		c    column
		want any
	}{
		{column{typ: "TEXT"}, nil},
		{column{typ: "INTEGER", notNull: true}, int64(0)},
		{column{typ: "TEXT", notNull: true}, ""},
		{column{typ: "TEXT", notNull: true, dflt: ns("'none'")}, "none"},
		{column{typ: "TEXT", notNull: true, dflt: ns("'it''s'")}, "it's"},
		{column{typ: "INTEGER", notNull: true, dflt: ns("16")}, int64(16)},
		{column{typ: "REAL", notNull: true, dflt: ns("1.5")}, 1.5},
		{column{typ: "TEXT", notNull: true, dflt: ns("(strftime('%Y', 'now'))")}, ""},
		{column{typ: "REAL", notNull: true}, int64(0)},
	} {
		if got := tc.c.erased(); got != tc.want {
			t.Errorf("%+v: %v, want %v", tc.c, got, tc.want)
		}
	}
}
