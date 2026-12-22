package replica

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// lastMigration is the last migration of the app versions that wrote each
// sync schema version; 0 stands for the newest one.
var lastMigration = map[int]int64{1: 20, 2: 21, 3: 22, 4: 23, 5: 24, 6: 25, 7: 26, 8: 27, 9: 40, 10: 41, 11: 0}

// schemaDB returns a database with the tables of sync schema version v and
// foreign keys off.
func schemaDB(t *testing.T, v int) *sql.DB {
	t.Helper()
	upTo, ok := lastMigration[v]
	if !ok {
		t.Fatalf("schema version %d: set the last migration before it for the version before, and 0 for it, in lastMigration", v)
	}
	conn, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	migrations := os.DirFS("../../db/migrations")
	if upTo == 0 {
		files, err := fs.Glob(migrations, "*.sql")
		if err != nil || len(files) == 0 {
			t.Fatalf("migrations: %v", err)
		}
		if upTo, err = strconv.ParseInt(slices.Max(files)[:5], 10, 64); err != nil {
			t.Fatal(err)
		}
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(context.Background(), upTo); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	return conn
}

func tableColumns(t *testing.T, conn *sql.DB, table string) []column {
	t.Helper()
	rows, err := conn.Query(`SELECT name, type, "notnull", dflt_value, pk > 0 FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []column
	for rows.Next() {
		var c column
		if err := rows.Scan(&c.name, &c.typ, &c.notNull, &c.dflt, &c.pk); err != nil {
			t.Fatal(err)
		}
		c.hasDefault = c.dflt.Valid
		out = append(out, c)
	}
	return out
}

// valueRules matches the tables of every schema version: for each synced
// table and column, every probe value is refused by CheckValues exactly when
// SQLite refuses it or stores it as an infinite number, on insert and on
// update. A migration with a new NOT NULL or CHECK fails here until
// valueRules has it.
func TestValueRulesMatchTables(t *testing.T) {
	probes := []any{nil, "", "x", "income", "expense", "Income", "income ", "income\x00", int64(0), int64(-1), int64(math.MaxInt64), 1.5, math.MaxFloat64, true, false,
		"1", "1.5", "1e308", "1e999", "-1e999", " +1e999\n", ".1e999", "1.e999", "1e999.", "1e999x", "1e+999", "1e-999", "0e999", "e999", "inf", "Infinity", "NaN", "0x1p9999", "1_0e999",
		strings.Repeat("9", 400), "9223372036854775808",
		"1" + strings.Repeat("0", 10400) + "e-999999", "1e999\x00", "1e999\x00x", "12", "007", "-3", "A-12", "Ehrenmitglied", strings.Repeat("9", 255)}
	for v := 1; v <= segment.SchemaVersion; v++ {
		t.Run(fmt.Sprintf("schema %d", v), func(t *testing.T) {
			conn := schemaDB(t, v)
			seen := map[string]bool{}
			for _, table := range db.SyncedTables {
				cols := tableColumns(t, conn, table.Name)
				if len(cols) == 0 {
					continue // added in a later version
				}
				seen[table.Name] = true
				checkConstraints(t, conn, v, table.Name)
				row := map[string]any{}
				for _, c := range cols {
					switch {
					case c.pk:
						row[c.name] = "id"
					case c.notNull:
						row[c.name] = c.erased()
						if one := allowed(v, table.Name, c.name); one != nil {
							row[c.name] = one[0]
						}
					}
				}
				for _, c := range cols {
					if c.pk || c.name == "updated_at" {
						continue
					}
					for _, probe := range probes {
						rule := CheckValues(v, table.Name, map[string]any{c.name: probe})
						if rule != nil && !errors.Is(rule, ErrInvalidValue) {
							t.Fatalf("%s.%s: %v", table.Name, c.name, rule)
						}
						for _, update := range []bool{false, true} {
							stored := storable(t, conn, table.Name, row, c.name, probe, update)
							// Only for text in a numeric column the rule is
							// stricter than SQLite (TestNumericText).
							s, isText := probe.(string)
							if stored && c.typ == "INTEGER" && isText && unsafeNumericText(s) {
								stored = false
							}
							if (rule == nil) != stored {
								t.Errorf("%s.%s = %.40q (update %v): rule says %v, table stores it: %v", table.Name, c.name, probe, update, rule, stored)
							}
						}
					}
				}
			}
			for _, r := range valueRules {
				if r.since <= v && (r.until == 0 || v < r.until) && !seen[r.table] {
					t.Errorf("rule for %s, which has no synced table", r.table)
				}
			}
		})
	}
}

func allowed(v int, table, col string) []string {
	for _, r := range columnRules[table][col] {
		if r.oneOf != nil && v >= r.since && (r.until == 0 || v < r.until) {
			return r.oneOf
		}
	}
	return nil
}

// compareChecks compares the CHECK constraints in the definition ddl of table
// with the oneOf rules of schema version v, by their exact expression: a
// changed value or form is reported, also one that only loosens the check.
func compareChecks(v int, table, ddl string) string {
	ddl = strings.Join(strings.Fields(ddl), " ")
	checks := 0
	for _, col := range slices.Sorted(maps.Keys(columnRules[table])) {
		vals := allowed(v, table, col)
		if vals == nil {
			continue
		}
		checks++
		want := "CHECK (" + col + " IN ('" + strings.Join(vals, "', '") + "'))"
		if !strings.Contains(ddl, want) {
			return fmt.Sprintf("schema %d, %s: no %s in the table", v, table, want)
		}
	}
	if n := strings.Count(strings.ToUpper(ddl), "CHECK"); n != checks {
		return fmt.Sprintf("schema %d, %s: %d CHECK constraints, valueRules has %d", v, table, n, checks)
	}
	return ""
}

// The comparison notices a CHECK that a later migration changes in place.
func TestCompareChecks(t *testing.T) {
	const ddl = "CREATE TABLE finance_transactions (id TEXT,\n type  TEXT NOT NULL CHECK (type IN ('income', 'expense')), notes TEXT%s)"
	same := fmt.Sprintf(ddl, "")
	if msg := compareChecks(segment.SchemaVersion, "finance_transactions", same); msg != "" {
		t.Errorf("unchanged table: %s", msg)
	}
	for name, changed := range map[string]string{
		"loosened":     strings.Replace(same, "'expense'", "'expense', 'transfer'", 1),
		"tightened":    strings.Replace(same, "'income', ", "", 1),
		"extended":     strings.Replace(same, "'expense')", "'expense') OR type LIKE 'x%'", 1),
		"removed":      strings.Replace(same, "CHECK (type IN ('income', 'expense'))", "", 1),
		"second check": fmt.Sprintf(ddl, " CHECK (length(notes) < 10)"),
	} {
		if compareChecks(segment.SchemaVersion, "finance_transactions", changed) == "" {
			t.Errorf("%s CHECK not noticed", name)
		}
	}
}

// Text in a numeric column is refused if any parser could read an infinite
// number from it. Digits an app might have written as text, and text that is
// no number, stay valid.
func TestNumericText(t *testing.T) {
	for _, tc := range []struct {
		v  string
		ok bool
	}{{"", true}, {"12", true}, {"007", true}, {"-3", true}, {"1.5", true}, {" 42 ", true}, {"A-12", true}, {"Ehrenmitglied", true},
		{"9223372036854775808", true}, {strings.Repeat("9", 255), true},
		{strings.Repeat("9", 256), false}, {"1e3", false}, {"1E3", false}, {"1e999", false}, {"x1e999", false}, {"12\x00", false},
		{"1" + strings.Repeat("0", 10400) + "e-999999", false}} {
		if err := CheckValues(segment.SchemaVersion, "members", map[string]any{"number": tc.v}); (err == nil) != tc.ok {
			t.Errorf("number %.40q: %v", tc.v, err)
		}
		if err := CheckValues(segment.SchemaVersion, "members", map[string]any{"comment": tc.v}); err != nil {
			t.Errorf("comment %.40q: %v", tc.v, err)
		}
	}
}

// checkConstraints fails for a constraint of a kind valueRules cannot
// describe: it would stop the sync, as a missing rule does.
func checkConstraints(t *testing.T, conn *sql.DB, v int, table string) {
	t.Helper()
	var ddl string
	if err := conn.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&ddl); err != nil {
		t.Fatal(err)
	}
	if msg := compareChecks(v, table, ddl); msg != "" {
		t.Error(msg)
	}
	for _, c := range tableColumns(t, conn, table) {
		if c.typ != "TEXT" && c.typ != "INTEGER" {
			t.Errorf("%s.%s has type %s, which valueRules does not cover", table, c.name, c.typ)
		}
	}
	if up := strings.ToUpper(ddl); strings.Contains(up, "STRICT") || strings.Contains(up, "GENERATED") {
		t.Errorf("%s: STRICT and generated columns are not covered by valueRules", table)
	}
	for what, q := range map[string]string{
		"triggers":       `SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND tbl_name = ?`,
		"UNIQUE indexes": `SELECT COUNT(*) FROM pragma_index_list(?) WHERE "unique" = 1 AND origin != 'pk'`,
	} {
		var n int
		if err := conn.QueryRow(q, table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s has %d %s: the sync would stop at a violation", table, n, what)
		}
	}
}

// storable writes v into col of a row and reports whether the table takes it
// as a value ops can carry. It leaves nothing behind.
func storable(t *testing.T, conn *sql.DB, table string, row map[string]any, col string, v any, update bool) bool {
	t.Helper()
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var names []string
	var args []any
	for c, x := range row {
		if c == col && !update {
			continue
		}
		names, args = append(names, c), append(args, x)
	}
	if !update {
		names, args = append(names, col), append(args, v)
	}
	_, err = tx.Exec(`INSERT INTO `+table+` (`+strings.Join(names, ", ")+`) VALUES (`+placeholders(len(names))+`)`, args...)
	if update {
		if err != nil {
			t.Fatalf("%s: insert %v: %v", table, row, err)
		}
		_, err = tx.Exec(`UPDATE `+table+` SET `+col+` = ?`, v)
	}
	if err != nil {
		if !strings.Contains(err.Error(), "constraint failed") {
			t.Fatalf("%s.%s: %v", table, col, err)
		}
		return false
	}
	var got any
	if err := tx.QueryRow(`SELECT ` + col + ` FROM ` + table).Scan(&got); err != nil {
		t.Fatal(err)
	}
	_, err = op.EncodeValue(got)
	return err == nil
}

// The values a purge writes meet the rules, so a row it erased is valid in
// every snapshot and in every stored copy of an op.
func TestErasedValuesMeetRules(t *testing.T) {
	conn := open(t)
	for table := range PurgeAllowlist(segment.SchemaVersion) {
		m, err := meta(ctx, conn, table)
		if err != nil {
			t.Fatal(err)
		}
		set := map[string]any{}
		for _, c := range m.purgeable() {
			set[c] = m.columns[c].erased()
		}
		for v := PurgeSchema; v <= segment.SchemaVersion; v++ {
			if err := CheckValues(v, table, set); err != nil {
				t.Errorf("schema %d: %v", v, err)
			}
		}
	}
}

// A rule holds from since on and until the version that ends it; the error
// names the first column and no value.
func TestCheckValuesBySchemaVersion(t *testing.T) {
	columnRules["test_table"] = map[string][]valueRule{
		"a": {{since: 3, notNull: true}, {since: 1, until: 5, oneOf: []string{"x"}}, {since: 5, oneOf: []string{"x", "y"}}},
		"b": {{since: 1, notNull: true}},
	}
	t.Cleanup(func() { delete(columnRules, "test_table") })
	for _, tc := range []struct {
		schema int
		v      any
		ok     bool
	}{{1, nil, true}, {2, nil, true}, {3, nil, false}, {9, nil, false},
		{1, "y", false}, {4, "y", false}, {5, "y", true}, {9, "y", true}, {9, "secret", false}, {4, "x", true}} {
		err := CheckValues(tc.schema, "test_table", map[string]any{"a": tc.v})
		if (err == nil) != tc.ok {
			t.Errorf("schema %d, %v: %v", tc.schema, tc.v, err)
		}
		if err != nil && (!errors.Is(err, ErrInvalidOp) || strings.Contains(err.Error(), "secret")) {
			t.Errorf("error %v", err)
		}
	}
	for range 20 {
		if err := CheckValues(9, "test_table", map[string]any{"b": nil, "a": nil, "c": nil}); err == nil || !strings.Contains(err.Error(), "test_table.a:") {
			t.Fatalf("error %v, want column a", err)
		}
	}
}
