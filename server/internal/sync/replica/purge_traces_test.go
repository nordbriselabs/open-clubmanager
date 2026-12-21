package replica

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// purgeOnly applies changes with Apply alone, without Finish, and commits:
// what the purge itself cleans must not depend on the caller running the
// uniqueness checks afterwards (PurgeOwn does not).
func purgeOnly(t *testing.T, conn *sql.DB, changes ...Change) {
	t.Helper()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	a := NewApplier(ctx, tx)
	for _, ch := range changes {
		if _, err := a.Apply(ch); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// conflicts returns the sync_conflicts of members.number as "pk>kept_pk".
func numberConflicts(t *testing.T, conn *sql.DB) []string {
	t.Helper()
	rows, err := conn.Query(`SELECT pk, kept_pk FROM sync_conflicts WHERE tbl = 'members' AND col = 'number' ORDER BY pk`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var pk, kept string
		if err := rows.Scan(&pk, &kept); err != nil {
			t.Fatal(err)
		}
		out = append(out, pk+">"+kept)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func memberPK(id string) string { return op.EncodePK(map[string]any{"id": id}) }

// Applying a purge clears audit_log.data of the purged row and leaves the
// entries of other rows unchanged (§15.3 rule 5, ADR 0004 section 2.2).
func TestPurgeClearsAuditData(t *testing.T) {
	conn := open(t)
	apply(t, conn,
		member("m1", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m1", "number": int64(1), "first_name": "Erika", "last_name": "Muster"}),
		member("m2", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m2", "number": int64(2), "first_name": "Max", "last_name": "Other"}),
	)
	for _, e := range [][3]string{
		{"a1", "m1", `{"lastName":"Muster","iban":"DE-SECRET-1"}`},
		{"a2", "m1", `{"street":"Musterweg 1"}`},
		{"a3", "m2", `{"lastName":"Other"}`},
		{"a4", "legacy:7", `{"lastName":"Muster"}`},
	} {
		if _, err := conn.Exec(`INSERT INTO audit_log (id, action, entity, entity_id, user_id, data) VALUES (?, 'UPDATE', 'Member', ?, 'u', ?)`,
			e[0], e[1], e[2]); err != nil {
			t.Fatal(err)
		}
	}

	purgeOnly(t, conn, purgeChange("m1", "0000019a1b2c-0002", devA, tombstone))

	data := map[string]sql.NullString{}
	rows, err := conn.Query(`SELECT id, data FROM audit_log`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		var d sql.NullString
		if err := rows.Scan(&id, &d); err != nil {
			t.Fatal(err)
		}
		data[id] = d
	}
	rows.Close()
	if len(data) != 4 {
		t.Fatalf("audit entries %v, want all 4 kept", data)
	}
	for _, id := range []string{"a1", "a2"} {
		if data[id].Valid {
			t.Errorf("audit entry %s of the purged row keeps data %q", id, data[id].String)
		}
	}
	if data["a3"].String != `{"lastName":"Other"}` {
		t.Errorf("audit entry of another row changed: %v", data["a3"])
	}
	// A legacy entry that could not be mapped names no row; it is the
	// opt-in choice of ADR 0004 section 2.2, not part of a purge.
	if !data["a4"].Valid {
		t.Error("unmapped legacy audit entry was cleared")
	}
}

// A purge clears audit_log.data only for the entity names of its table. A
// purge of a members row whose id another entity's entries carry (a sender
// that chose the id of a synced finance transaction) leaves those entries
// unchanged: finance data is never erasable (§ 147 AO, ADR 0004).
func TestPurgeClearsAuditDataOnlyOfItsEntities(t *testing.T) {
	conn := open(t)
	apply(t, conn,
		member("m1", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m1", "number": int64(1), "first_name": "Erika", "last_name": "Muster"}),
	)
	kept := []string{"FinanceTransaction", "MemberFee", "InventoryItem", "InventoryLoan", "Role", "Group", "ClubSection", "MemberHonor"}
	cleared := []string{"Member", "MemberFeeModel", "SepaMandate", "MemberDataExport", "MemberErasure"}
	for _, entity := range append(append([]string{}, kept...), cleared...) {
		if _, err := conn.Exec(`INSERT INTO audit_log (id, action, entity, entity_id, user_id, data) VALUES (?, 'UPDATE', ?, 'm1', 'u', ?)`,
			"a-"+entity, entity, `{"amount":"12.50"}`); err != nil {
			t.Fatal(err)
		}
	}

	purgeOnly(t, conn, purgeChange("m1", "0000019a1b2c-0002", devA, tombstone))

	for _, entity := range kept {
		var d sql.NullString
		if err := conn.QueryRow(`SELECT data FROM audit_log WHERE id = ?`, "a-"+entity).Scan(&d); err != nil {
			t.Fatal(err)
		}
		if d.String != `{"amount":"12.50"}` {
			t.Errorf("audit entry of %s with the purged row's id changed: %v", entity, d)
		}
	}
	for _, entity := range cleared {
		var d sql.NullString
		if err := conn.QueryRow(`SELECT data FROM audit_log WHERE id = ?`, "a-"+entity).Scan(&d); err != nil {
			t.Fatal(err)
		}
		if d.Valid {
			t.Errorf("audit entry %s of the purged member keeps data %q", entity, d.String)
		}
	}
}

// Every table on the purge allowlist whose rows the audit log names by id
// has its entity names; a table without one leaves the audit log alone.
func TestAuditEntitiesOfPurgeTables(t *testing.T) {
	for table := range auditEntitiesOf {
		if _, ok := PurgeAllowlist(PurgeSchema)[table]; !ok {
			t.Errorf("audit entities for %s, which is not on the purge allowlist", table)
		}
	}
	for _, table := range []string{"members", "inventory_loans"} {
		if len(auditEntitiesOf[table]) == 0 {
			t.Errorf("no audit entities for %s", table)
		}
	}
}

// Applying a purge deletes the uniqueness conflicts that name the purged row
// (as pk or kept_pk) and re-runs §14.2 for the old value among the remaining
// live rows, in the purge itself (§15.3 rule 5).
func TestPurgeRechecksConflictsOfPurgedRow(t *testing.T) {
	setup := func(t *testing.T, ids ...string) *sql.DB {
		t.Helper()
		conn := open(t)
		var changes []Change
		for i, id := range ids {
			// Older clock keeps the number: ids[0] keeps it, the others are flagged.
			hlcStr := "0000019a1b2c-000" + string(rune('1'+i))
			changes = append(changes, member(id, hlcStr, devA, 1,
				map[string]any{"id": id, "number": int64(7), "first_name": "F" + id, "last_name": "L" + id}))
		}
		apply(t, conn, changes...)
		return conn
	}

	t.Run("kept row purged, two rows remain", func(t *testing.T) {
		conn := setup(t, "m1", "m2", "m3")
		want := []string{memberPK("m2") + ">" + memberPK("m1"), memberPK("m3") + ">" + memberPK("m1")}
		if got := numberConflicts(t, conn); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("conflicts before the purge %v, want %v", got, want)
		}
		purgeOnly(t, conn, purgeChange("m1", "0000019a1b2c-0009", devA, tombstone))
		// m2 now keeps the number, m3 stays flagged against it.
		want = []string{memberPK("m3") + ">" + memberPK("m2")}
		if got := numberConflicts(t, conn); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("conflicts after the purge %v, want %v", got, want)
		}
	})

	t.Run("flagged row purged, one row remains", func(t *testing.T) {
		conn := setup(t, "m1", "m2")
		if got := numberConflicts(t, conn); len(got) != 1 {
			t.Fatalf("conflicts before the purge %v, want 1", got)
		}
		purgeOnly(t, conn, purgeChange("m2", "0000019a1b2c-0009", devA, tombstone))
		if got := numberConflicts(t, conn); len(got) != 0 {
			t.Errorf("conflicts after the purge %v, want none", got)
		}
	})

	t.Run("kept row purged, one row remains", func(t *testing.T) {
		conn := setup(t, "m1", "m2")
		purgeOnly(t, conn, purgeChange("m1", "0000019a1b2c-0009", devA, tombstone))
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_conflicts WHERE pk = ? OR kept_pk = ?`, memberPK("m1"), memberPK("m1")).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%d conflicts still name the purged row", n)
		}
		if got := numberConflicts(t, conn); len(got) != 0 {
			t.Errorf("conflicts after the purge %v, want none", got)
		}
	})
}

// A failure while clearing the audit log fails the whole purge: nothing of
// it is kept (no partial state).
func TestPurgeFailsWhenAuditCannotBeCleared(t *testing.T) {
	conn := open(t)
	apply(t, conn, member("m1", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m1", "number": int64(1), "first_name": "Erika", "last_name": "Muster"}))
	if _, err := conn.Exec(`INSERT INTO audit_log (id, action, entity, entity_id, user_id, data) VALUES ('a1', 'UPDATE', 'Member', 'm1', 'u', 'Muster')`); err != nil {
		t.Fatal(err)
	}
	before := purgeState(t, conn)

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TEMP TRIGGER audit_locked BEFORE UPDATE ON main.audit_log BEGIN SELECT RAISE(ABORT, 'audit locked'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := NewApplier(ctx, tx).Apply(purgeChange("m1", "0000019a1b2c-0002", devA, tombstone)); err == nil || !strings.Contains(err.Error(), "audit locked") {
		t.Fatalf("purge with a failing audit update: %v, want the error", err)
	}
	tx.Rollback()

	if after := purgeState(t, conn); after != before {
		t.Errorf("a failed purge changed the database:\n%s\n%s", before, after)
	}
	var data sql.NullString
	conn.QueryRow(`SELECT data FROM audit_log WHERE id = 'a1'`).Scan(&data)
	if data.String != "Muster" {
		t.Errorf("audit data after a failed purge: %v", data)
	}
}
