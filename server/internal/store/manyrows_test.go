package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The tests of this file pass more rows to one call than SQLite accepts
// parameters in one query (32,766), see #531.

// seedRoles inserts n live roles r000001, r000002, ... whose name is the SQL
// expression name (i is the number of the row).
func seedRoles(t *testing.T, conn *sql.DB, n int, name string) {
	t.Helper()
	if _, err := conn.Exec(`WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < ?)
		INSERT INTO roles (id, name) SELECT printf('r%06d', i), `+name+` FROM c`, n); err != nil {
		t.Fatal(err)
	}
}

func rolePK(i int) string { return memberPK(fmt.Sprintf("r%06d", i)) }

// Up to 16,382 changed rows fitted into the query for the flagged values, one
// more did not (every key was passed twice, plus two parameters).
func TestDetectUniqueConflictsManyRows(t *testing.T) {
	for _, n := range []int{16382, 16383} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s, conn := newTestStore(t)
			// The last row has the name of the first one.
			seedRoles(t, conn, n, fmt.Sprintf(`'name ' || (i %% %d)`, n-1))
			pks := make([]string, n)
			for i := range pks {
				pks[i] = rolePK(i + 1)
			}
			detect(t, conn, "roles", pks...)
			got, err := s.ListConflicts(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].PK != rolePK(n) || got[0].KeptPK != rolePK(1) {
				t.Errorf("conflicts = %+v, want the last row flagged for the first", got)
			}
		})
	}
}

// Up to 32,763 rows flagged for the same value fitted into the query that
// removes outdated flags, one more did not.
func TestDetectUniqueConflictsManyWithSameValue(t *testing.T) {
	for _, n := range []int{32763, 32764} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			_, conn := newTestStore(t)
			seedRoles(t, conn, n+1, `'Trainer'`)
			check := func(want int, kept string) {
				t.Helper()
				var flagged, keepers int
				var keeper string
				if err := conn.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT kept_pk), MAX(kept_pk) FROM sync_conflicts`).
					Scan(&flagged, &keepers, &keeper); err != nil {
					t.Fatal(err)
				}
				if flagged != want || keepers != 1 || keeper != kept {
					t.Errorf("%d flags, %d keepers, last %s; want %d kept by %s", flagged, keepers, keeper, want, kept)
				}
			}
			detect(t, conn, "roles", rolePK(1))
			check(n, rolePK(1))

			// Only the flags of the rows that no longer hold the value go.
			if _, err := conn.Exec(`UPDATE roles SET deleted_at = '2025-01-01T00:00:00.000Z' WHERE id = 'r000001' OR id > 'r032000'`); err != nil {
				t.Fatal(err)
			}
			detect(t, conn, "roles", rolePK(1))
			check(31998, rolePK(2))
		})
	}
}

// The conflicts do not depend on how many keys one query gets: rows of
// different blocks share values, are flagged for older values, and flags that
// still apply lie between outdated ones.
func TestDetectUniqueConflictsBlockSize(t *testing.T) {
	const n = 40
	run := func(size int) string {
		_, conn := newTestStore(t)
		seedRoles(t, conn, n, `'name ' || (i % 5)`)
		var pks []string
		for i := 1; i <= n; i++ {
			pks = append(pks, rolePK(i))
			// The keeper is neither the first nor the last row of a value.
			setClock(t, conn, "roles", rolePK(i), "name", fmt.Sprintf("0000019a1b2c-%04x", i*17%n), "dev-a")
		}
		round := func(pks []string) {
			t.Helper()
			tx, err := conn.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err := detectUniqueConflicts(context.Background(), tx, "roles", pks, size); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}
		dump := func() string {
			t.Helper()
			rows, err := conn.Query(`SELECT pk, value, kept_pk, detected_at = 'before' FROM sync_conflicts ORDER BY pk`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var b strings.Builder
			for rows.Next() {
				var pk, value, kept string
				var before bool
				if err := rows.Scan(&pk, &value, &kept, &before); err != nil {
					t.Fatal(err)
				}
				fmt.Fprintln(&b, pk, value, kept, before)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			return b.String()
		}
		round(pks)
		first := dump()
		if got := strings.Count(first, "\n"); got != n-5 {
			t.Fatalf("block size %d: %d flags, want %d", size, got, n-5)
		}
		// Some rows are deleted, some move to a value others hold or to a free
		// one, and only the moved and deleted rows are checked again.
		for _, q := range []string{
			`UPDATE sync_conflicts SET detected_at = 'before'`,
			`UPDATE roles SET deleted_at = '2025-01-01T00:00:00.000Z' WHERE CAST(substr(id, 2) AS INTEGER) % 4 = 0`,
			`UPDATE roles SET name = 'name 1' WHERE CAST(substr(id, 2) AS INTEGER) % 4 = 1`,
			`UPDATE roles SET name = id WHERE CAST(substr(id, 2) AS INTEGER) % 8 = 2`,
		} {
			if _, err := conn.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		var changed []string
		for i := 1; i <= n; i++ {
			if i%4 <= 1 || i%8 == 2 {
				changed = append(changed, rolePK(i))
			}
		}
		round(changed)
		// Every live row but the oldest of its name is flagged, and no other.
		var wrong int
		if err := conn.QueryRow(`WITH ranked AS (
				SELECT c.pk, r.name, ROW_NUMBER() OVER w AS pos, FIRST_VALUE(c.pk) OVER w AS keeper
				FROM roles r JOIN sync_field_clock c ON c.tbl = 'roles' AND c.col = 'name' AND c.pk = json_object('id', r.id)
				WHERE r.deleted_at IS NULL WINDOW w AS (PARTITION BY r.name ORDER BY c.hlc, c.pk)),
			want AS (SELECT pk, json_quote(name) AS value, keeper FROM ranked WHERE pos > 1)
			SELECT (SELECT COUNT(*) FROM (SELECT * FROM want EXCEPT SELECT pk, value, kept_pk FROM sync_conflicts))
				+ (SELECT COUNT(*) FROM (SELECT pk, value, kept_pk FROM sync_conflicts EXCEPT SELECT * FROM want))`).Scan(&wrong); err != nil {
			t.Fatal(err)
		}
		if wrong != 0 {
			t.Errorf("block size %d: %d wrong flags:\n%s", size, wrong, dump())
		}
		return first + "--\n" + dump()
	}
	want := run(listBlock)
	for _, size := range []int{1, 2, 3, 7, n - 1, n} {
		if got := run(size); got != want {
			t.Errorf("block size %d:\n%s\nwant\n%s", size, got, want)
		}
	}
}

// Lists that grow with the club load with more members or receipts than one
// query takes parameters.
func TestManyMembersAndReceipts(t *testing.T) {
	const n = 32767
	ctx := context.Background()
	s, conn := newTestStore(t)
	for _, q := range []string{
		`INSERT INTO members (id, number, first_name, last_name) SELECT printf('m%06d', i), i, 'A', printf('L%06d', i) FROM c`,
		`INSERT INTO donation_receipts (id, number, year, sequence, kind, recipient_name, recipient_address, period_start,
			period_end, total_cents, issue_date, issuer)
		 SELECT printf('d%06d', i), printf('%06d', i), 2025, i, 'single', 'A', 'B', '2025-01-01', '2025-01-01', 100, '2025-01-01', '{}' FROM c`,
	} {
		if _, err := conn.Exec(`WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < ?) `+q, n); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO roles (id, name) VALUES ('r2', 'Trainer'), ('r1', 'Vorstand')`,
		`INSERT INTO member_roles (member_id, role_id) SELECT m.id, r.id FROM members m, roles r WHERE m.number IN (1, 32767)`,
		`INSERT INTO donation_receipt_items (id, receipt_id, item_date, kind, amount_cents)
		 SELECT 'i' || id, id, '2025-01-01', 'donation', 100 FROM donation_receipts`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	members, total, err := s.ListMembers(ctx, MemberFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != n || total != n {
		t.Fatalf("%d members of %d, want %d", len(members), total, n)
	}
	for _, m := range members {
		want := 0
		if m.Number == 1 || m.Number == n {
			want = 2
		}
		if len(m.Roles) != want || (want == 2 && (m.Roles[0].Name != "Trainer" || m.Roles[1].Name != "Vorstand")) {
			t.Fatalf("roles of member %d: %+v", m.Number, m.Roles)
		}
	}

	receipts, err := s.ListReceipts(ctx, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipts) != n {
		t.Fatalf("%d receipts, want %d", len(receipts), n)
	}
	for _, r := range receipts {
		if len(r.Items) != 1 || r.Items[0].ID != "i"+r.ID {
			t.Fatalf("items of receipt %s: %+v", r.Number, r.Items)
		}
	}

	day := time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC)
	e, err := s.CreateEvent(ctx, EventInput{Title: "Fest", Category: EventFestival, Start: day.Add(10 * time.Hour),
		End: day.Add(12 * time.Hour), TimeZone: "Europe/Berlin", Recurrence: RecurNone})
	if err != nil {
		t.Fatal(err)
	}
	sheet, err := s.AttendanceSheet(ctx, e.ID, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(sheet.Members) != n || sheet.Members[0].Number != 1 || sheet.Members[n-1].Number != n {
		t.Fatalf("%d members in the sheet, want %d in order", len(sheet.Members), n)
	}
}

// 16,000 values, each held by two rows. The time is only logged: it takes
// seconds, and took about a minute while the flags were read for each value.
func TestDetectUniqueConflictsManyPairs(t *testing.T) {
	const n = 32000
	_, conn := newTestStore(t)
	seedRoles(t, conn, n, fmt.Sprintf(`'name ' || (i %% %d)`, n/2))
	pks := make([]string, n)
	for i := range pks {
		pks[i] = rolePK(i + 1)
	}
	start := time.Now()
	detect(t, conn, "roles", pks...)
	t.Logf("first check: %v", time.Since(start))
	start = time.Now()
	detect(t, conn, "roles", pks...)
	t.Logf("second check: %v", time.Since(start))
	var flagged int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_conflicts`).Scan(&flagged); err != nil || flagged != n/2 {
		t.Errorf("%d flags (%v), want %d", flagged, err, n/2)
	}
}
