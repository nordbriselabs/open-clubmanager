package store_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// Synthetic personal data of the member to erase.
const (
	erasedLast  = "Musterfrau"
	erasedEmail = "erika@example.org"
	erasedIBAN  = "DE02120300000000202051"
	guardianOf  = "Hans Musterfrau"
	legacyData  = `{"lastName":"Musterfrau"}`
	// childLegacyData belongs to another member and stays.
	childLegacyData = `{"lastName":"Kind"}`
)

var today = time.Date(2026, 6, 1, 0, 0, 0, 0, time.Local)

func day(s string) *time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func ptr[T any](v T) *T { return &v }

type eraseFixture struct {
	s      *store.Store
	conn   *sql.DB
	path   string       // the database file
	member store.Member // the member to erase
	child  store.Member // a member whose guardian is the erased member
	feeID  string
}

// newEraseFixture creates a member who left on exitDate (nil: no exit date)
// with data in every member scope, in inventory and in finance.
func newEraseFixture(t *testing.T, exitDate *time.Time) eraseFixture {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "club.db")
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	s := store.New(conn)
	role, err := s.CreateNamed(ctx, store.Roles, "Trainer")
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.CreateMember(ctx, store.MemberInput{
		Number: 1, FirstName: "Erika", LastName: erasedLast, Birthday: day("1980-02-03"), ExitDate: exitDate,
		Comment: ptr("mag Kuchen"), RoleIDs: &[]string{role.ID},
		Contact: store.MemberContact{Email: ptr(erasedEmail), Street: ptr("Musterweg 1"), City: ptr("Musterstadt")},
		Bank:    store.MemberBank{AccountHolder: ptr("Erika " + erasedLast), IBAN: ptr(erasedIBAN)},
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.CreateMember(ctx, store.MemberInput{Number: 2, FirstName: "Kim", LastName: "Kind"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateGuardian(ctx, child.ID, store.GuardianInput{GuardianMemberID: &m.ID, Relation: ptr("Mutter")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateGuardian(ctx, m.ID, store.GuardianInput{Name: ptr(guardianOf), Email: ptr("hans@example.org")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateHonor(ctx, m.ID, store.HonorInput{Kind: store.HonorOther, Title: "Ehrennadel", Date: *day("2020-05-01")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateHousehold(ctx, store.HouseholdInput{Name: "Haushalt", PayerID: &m.ID, MemberIDs: []string{m.ID, child.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMandateReference(ctx, m.ID, ptr("MANDAT-1")); err != nil {
		t.Fatal(err)
	}
	item, err := s.CreateItem(ctx, store.ItemInput{Name: "Ball", Category: "sport", Quantity: 1, Location: "Halle"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateLoan(ctx, store.LoanInput{ItemID: item.ID, MemberID: m.ID, LoanedAt: *day("2025-01-01"), Notes: "für Erika"}); err != nil {
		t.Fatal(err)
	}
	fee, err := s.CreateFee(ctx, store.FeeInput{MemberID: m.ID, Amount: 60, DueDate: *day("2025-01-01"), Year: 2025})
	if err != nil {
		t.Fatal(err)
	}
	// An entry imported from a legacy database carries values in data.
	for entityID, data := range map[string]string{m.ID: legacyData, child.ID: childLegacyData} {
		if _, err := conn.Exec(`INSERT INTO audit_log (id, action, entity, entity_id, user_id, data) VALUES (?, 'UPDATE', 'Member', ?, 'u', ?)`,
			db.NewID(), entityID, data); err != nil {
			t.Fatal(err)
		}
	}
	return eraseFixture{s: s, conn: conn, path: path, member: m, child: child, feeID: fee.ID}
}

func allWritable(db.Scope) bool { return true }

func (f eraseFixture) erase(confirm string, writable func(db.Scope) bool, purge store.RowPurger) (store.ErasureResult, error) {
	return f.s.EraseMember(context.Background(), f.member.ID, store.EraseInput{ConfirmLastName: confirm, Today: today}, writable, purge)
}

// state returns a fingerprint of everything an erasure may write, to check
// that a refused or failed erasure left nothing behind.
func (f eraseFixture) state(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT id, number, first_name, last_name, COALESCE(exit_date, ''), COALESCE(deleted_at, ''), updated_at FROM members ORDER BY id`,
		`SELECT member_id, COALESCE(email, ''), COALESCE(deleted_at, '') FROM member_contacts ORDER BY member_id`,
		`SELECT member_id, COALESCE(iban, ''), COALESCE(deleted_at, '') FROM member_bank_details ORDER BY member_id`,
		`SELECT id, COALESCE(name, ''), COALESCE(deleted_at, '') FROM member_guardians ORDER BY id`,
		`SELECT id, notes, COALESCE(deleted_at, '') FROM inventory_loans ORDER BY id`,
		`SELECT id, COALESCE(deleted_at, '') FROM member_fees ORDER BY id`,
		`SELECT tbl, pk, col, hlc, purged FROM sync_field_clock ORDER BY tbl, pk, col`,
		`SELECT seq, op FROM sync_outbox ORDER BY seq`,
		`SELECT id, COALESCE(data, '') FROM audit_log ORDER BY id`,
		`SELECT hlc FROM sync_device`,
	} {
		rows, err := f.conn.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&b, vals...)
		}
		rows.Close()
	}
	return b.String()
}

// holds reports which tables or local copies still hold needle.
func holds(t *testing.T, conn *sql.DB, needle string) []string {
	t.Helper()
	tables := []string{"sync_outbox", "sync_history", "sync_pending", "sync_conflicts", "audit_log"}
	for _, tb := range db.SyncedTables {
		tables = append(tables, tb.Name)
	}
	var found []string
	for _, tb := range tables {
		rows, err := conn.Query(`SELECT * FROM ` + tb)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(fmt.Sprint(vals...), needle) && !slices.Contains(found, tb) {
				found = append(found, tb)
			}
		}
		rows.Close()
	}
	return found
}

// The erasure clears the personal data of the member in every table of ADR
// 0004 section 3 and in the local copies (outbox, audit log), keeps ids,
// tombstones and finance records, and writes one purge op per row.
func TestEraseMember(t *testing.T) {
	f := newEraseFixture(t, day("2025-12-31"))
	var users int
	f.conn.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users)
	// A uniqueness conflict (§14.2) records the e-mail address of the member,
	// once as the flagged row and once as the row that keeps the value.
	emailValue, err := op.EncodeValue(erasedEmail)
	if err != nil {
		t.Fatal(err)
	}
	contactPK := op.EncodePK(map[string]any{"member_id": f.member.ID})
	childPK := op.EncodePK(map[string]any{"member_id": f.child.ID})
	for _, c := range [][2]string{{contactPK, childPK}, {childPK, contactPK}} {
		if _, err := f.conn.Exec(`INSERT INTO sync_conflicts (tbl, pk, col, value, kept_pk) VALUES ('member_contacts', ?, 'email', ?, ?)`,
			c[0], emailValue, c[1]); err != nil {
			t.Fatal(err)
		}
	}

	res, err := f.erase(" "+erasedLast+" ", allWritable, replica.PurgeOwn)
	if err != nil {
		t.Fatal(err)
	}
	wantScopes := []db.Scope{db.ScopeInventory, db.ScopeMembersBank, db.ScopeMembersContact, db.ScopeMembersCore}
	if !slices.Equal(res.Scopes, wantScopes) {
		t.Errorf("scopes %v, want %v", res.Scopes, wantScopes)
	}

	for _, needle := range []string{erasedLast, erasedEmail, erasedIBAN, guardianOf, "Musterweg", "mag Kuchen", "MANDAT-1", "für Erika", "Mutter", "1980-02-03"} {
		if found := holds(t, f.conn, needle); len(found) > 0 {
			t.Errorf("%q is still stored in %v", needle, found)
		}
	}

	// The member row keeps its id and tombstone and is marked purged.
	var first string
	var number int
	var deleted sql.NullString
	if err := f.conn.QueryRow(`SELECT number, first_name, deleted_at FROM members WHERE id = ?`, f.member.ID).Scan(&number, &first, &deleted); err != nil {
		t.Fatal(err)
	}
	if first != "" || number != 0 || !deleted.Valid {
		t.Errorf("member row: number %d, first name %q, deleted_at %v", number, first, deleted)
	}

	// One purge op and one ["*"] mark per purged row.
	var marks, ops int
	f.conn.QueryRow(`SELECT COUNT(*) FROM sync_field_clock WHERE col = '*' AND purged = 1`).Scan(&marks)
	f.conn.QueryRow(`SELECT COUNT(*) FROM sync_outbox WHERE json_extract(op, '$.purge[0]') = '*'`).Scan(&ops)
	if res.Rows == 0 || marks != res.Rows || ops != res.Rows {
		t.Errorf("rows %d, marks %d, purge ops %d", res.Rows, marks, ops)
	}
	var memberOps int
	f.conn.QueryRow(`SELECT COUNT(*) FROM sync_outbox WHERE json_extract(op, '$.purge[0]') = '*' AND json_extract(op, '$.t') = 'members'`).Scan(&memberOps)
	if memberOps != 1 {
		t.Errorf("%d purge ops on members, want 1", memberOps)
	}

	// The guardian row of the other member that named the erased member is
	// erased; the other member keeps its data.
	var childLast string
	f.conn.QueryRow(`SELECT last_name FROM members WHERE id = ?`, f.child.ID).Scan(&childLast)
	if childLast != "Kind" {
		t.Errorf("other member: last name %q", childLast)
	}
	var otherAudit sql.NullString
	f.conn.QueryRow(`SELECT data FROM audit_log WHERE entity_id = ?`, f.child.ID).Scan(&otherAudit)
	if otherAudit.String != childLegacyData {
		t.Errorf("audit entry of another member: %v", otherAudit)
	}

	// Finance records stay (§ 147 AO); the fee keeps its amount and member.
	var amount int
	var feeMember string
	if err := f.conn.QueryRow(`SELECT amount_cents, member_id FROM member_fees WHERE id = ?`, f.feeID).Scan(&amount, &feeMember); err != nil {
		t.Fatal(err)
	}
	if amount != 6000 || feeMember != f.member.ID {
		t.Errorf("fee: %d cents of %s", amount, feeMember)
	}
	var feeMarks int
	f.conn.QueryRow(`SELECT COUNT(*) FROM sync_field_clock WHERE tbl IN ('member_fees', 'fee_charges', 'member_fee_models', 'finance_transactions') AND purged = 1`).Scan(&feeMarks)
	if feeMarks != 0 {
		t.Errorf("%d purge marks on finance tables", feeMarks)
	}

	var usersAfter int
	f.conn.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&usersAfter)
	if usersAfter != users {
		t.Errorf("users %d -> %d", users, usersAfter)
	}

	// A second erasure is refused.
	if _, err := f.erase(erasedLast, allWritable, replica.PurgeOwn); !errors.Is(err, store.ErrAlreadyErased) {
		t.Errorf("second erasure: %v, want ErrAlreadyErased", err)
	}
	// Nothing can reference the erased member again.
	if _, err := f.s.CreateGuardian(context.Background(), f.child.ID, store.GuardianInput{GuardianMemberID: &f.member.ID}); err == nil {
		t.Error("a new guardian row naming the erased member was written")
	}
}

// The erased values are not left in the database file either: not in free
// pages or cells (secure_delete) and not in the WAL file, which the erasure
// checkpoints and truncates (ADR 0004 section 2.2).
func TestEraseMemberLeavesNoValuesInFiles(t *testing.T) {
	f := newEraseFixture(t, day("2025-12-31"))
	needles := []string{erasedEmail, erasedIBAN, "Musterweg 1", "mag Kuchen", guardianOf}
	found := func() []string {
		var out []string
		for _, name := range []string{f.path, f.path + "-wal"} {
			data, err := os.ReadFile(name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range needles {
				if bytes.Contains(data, []byte(n)) {
					out = append(out, filepath.Base(name)+": "+n)
				}
			}
		}
		return out
	}
	// The fixture holds the values somewhere in the files, so the search
	// below can find them.
	if len(found()) == 0 {
		t.Fatal("the values of the fixture are not in the database files")
	}

	if _, err := f.erase(erasedLast, allWritable, replica.PurgeOwn); err != nil {
		t.Fatal(err)
	}
	if left := found(); len(left) > 0 {
		t.Errorf("erased values still in the files: %v", left)
	}
	if info, err := os.Stat(f.path + "-wal"); err == nil && info.Size() != 0 {
		t.Errorf("WAL file has %d bytes after the erasure, want 0", info.Size())
	}
}

// A member without a last name (possible after a legacy import) can be
// erased by confirming with the member's id instead; a member with a last
// name cannot.
func TestEraseMemberWithoutLastNameConfirmsByID(t *testing.T) {
	f := newEraseFixture(t, day("2025-12-31"))
	if _, err := f.conn.Exec(`UPDATE members SET last_name = '' WHERE id = ?`, f.member.ID); err != nil {
		t.Fatal(err)
	}
	for _, confirm := range []string{"", " "} {
		if _, err := f.erase(confirm, allWritable, replica.PurgeOwn); !errors.Is(err, store.ErrErasureConfirmation) {
			t.Errorf("confirmation %q: %v, want ErrErasureConfirmation", confirm, err)
		}
	}
	if _, err := f.erase(" "+f.member.ID+" ", allWritable, replica.PurgeOwn); err != nil {
		t.Fatalf("confirmation by id: %v", err)
	}

	g := newEraseFixture(t, day("2025-12-31"))
	before := g.state(t)
	if _, err := g.erase(g.member.ID, allWritable, replica.PurgeOwn); !errors.Is(err, store.ErrErasureConfirmation) {
		t.Errorf("id of a member with a last name: %v, want ErrErasureConfirmation", err)
	}
	if g.state(t) != before {
		t.Error("a refused erasure changed the database")
	}
}

// The purge ops in the outbox are valid ops of this app's schema version, as
// a receiving device checks them.
func TestEraseMemberWritesValidPurgeOps(t *testing.T) {
	f := newEraseFixture(t, day("2025-12-31"))
	if _, err := f.erase(erasedLast, allWritable, replica.PurgeOwn); err != nil {
		t.Fatal(err)
	}
	rows, err := f.conn.Query(`SELECT scope, op FROM sync_outbox WHERE json_extract(op, '$.purge') IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type entry struct{ scope, raw string }
	var entries []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.scope, &e.raw); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, e)
	}
	rows.Close()
	if len(entries) == 0 {
		t.Fatal("no purge ops in the outbox")
	}
	// The database has a single connection: read first, then open the
	// transaction Validate reads the schema in.
	tx, err := f.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, e := range entries {
		var o op.Op
		if err := json.Unmarshal([]byte(e.raw), &o); err != nil {
			t.Fatal(err)
		}
		if err := replica.Validate(context.Background(), tx, segment.SchemaVersion, db.Scope(e.scope), &o); err != nil {
			t.Errorf("purge op %s: %v", e.raw, err)
		}
	}
}

// A member who has left is one with an exit date on or before today, or one
// that is already deleted; the confirmation must repeat the last name.
func TestEraseMemberPreconditions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		exit    *time.Time
		deleted bool
		confirm string
		want    error
	}{
		{"exit date in the future", day("2026-06-02"), false, erasedLast, store.ErrMemberNotLeft},
		{"no exit date", nil, false, erasedLast, store.ErrMemberNotLeft},
		{"missing confirmation", day("2025-12-31"), false, "", store.ErrErasureConfirmation},
		{"wrong confirmation", day("2025-12-31"), false, "Muster", store.ErrErasureConfirmation},
		{"exit date today", day("2026-06-01"), false, erasedLast, nil},
		{"deleted without exit date", nil, true, erasedLast, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newEraseFixture(t, tc.exit)
			if tc.deleted {
				if err := f.s.DeleteMember(context.Background(), f.member.ID); err != nil {
					t.Fatal(err)
				}
			}
			before := f.state(t)
			_, err := f.erase(tc.confirm, allWritable, replica.PurgeOwn)
			if !errors.Is(err, tc.want) {
				t.Fatalf("erase: %v, want %v", err, tc.want)
			}
			if tc.want != nil && f.state(t) != before {
				t.Error("a refused erasure changed the database")
			}
		})
	}

	f := newEraseFixture(t, day("2025-12-31"))
	if _, err := f.s.EraseMember(context.Background(), db.NewID(), store.EraseInput{ConfirmLastName: erasedLast, Today: today},
		allWritable, replica.PurgeOwn); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown member: %v, want ErrNotFound", err)
	}
}

// Another device can store any text as an exit date. One the app cannot read
// counts as none, also when it sorts before today; a readable one counts by
// its day, whatever its format, including the exit day itself.
func TestEraseMemberStoredExitDate(t *testing.T) {
	for _, tc := range []struct {
		exit    string
		deleted bool
		want    error
	}{
		{"01.01.2099", false, store.ErrMemberNotLeft},
		{"01.01.2020", false, store.ErrMemberNotLeft},
		{"0000-kein-Datum", false, store.ErrMemberNotLeft},
		{"2026-02-30", false, store.ErrMemberNotLeft},
		{"2025-12-31 abc", false, store.ErrMemberNotLeft},
		{"", false, store.ErrMemberNotLeft},
		{"01.01.2099", true, nil},
		{"0000-kein-Datum", true, nil},
		{"2026-05-31", false, nil},
		{"2026-06-01", false, nil},
		{"2026-06-01T23:00:00-05:00", false, nil},
		{"2026-06-01 12:00:00", false, nil},
		{"2026-06-02", false, store.ErrMemberNotLeft},
		{"2026-06-02T01:00:00+05:00", false, store.ErrMemberNotLeft},
	} {
		t.Run(fmt.Sprintf("%q deleted %v", tc.exit, tc.deleted), func(t *testing.T) {
			f := newEraseFixture(t, nil)
			if tc.deleted {
				if err := f.s.DeleteMember(context.Background(), f.member.ID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.conn.Exec(`UPDATE members SET exit_date = ? WHERE id = ?`, tc.exit, f.member.ID); err != nil {
				t.Fatal(err)
			}
			before := f.state(t)
			res, err := f.erase(erasedLast, allWritable, replica.PurgeOwn)
			if !errors.Is(err, tc.want) {
				t.Fatalf("erase: %v, want %v", err, tc.want)
			}
			if tc.want != nil && f.state(t) != before {
				t.Error("a refused erasure changed the database")
			}
			if tc.want == nil && res.Rows == 0 {
				t.Error("nothing was erased")
			}
		})
	}
}

// If the device may not write a scope the erasure would write, the erasure
// is refused as a whole, names the scope and writes nothing.
func TestEraseMemberRefusesWithoutWriteAccess(t *testing.T) {
	for _, denied := range []db.Scope{db.ScopeMembersBank, db.ScopeInventory, db.ScopeFinance} {
		t.Run(string(denied), func(t *testing.T) {
			f := newEraseFixture(t, day("2025-12-31"))
			before := f.state(t)
			_, err := f.erase(erasedLast, func(s db.Scope) bool { return s != denied }, replica.PurgeOwn)
			var se *store.ScopesNotWritableError
			if !errors.As(err, &se) || !slices.Equal(se.Scopes, []db.Scope{denied}) || !errors.Is(err, store.ErrReadOnlyScope) {
				t.Fatalf("erase: %v, want the scope %s named", err, denied)
			}
			if !strings.Contains(err.Error(), string(denied)) {
				t.Errorf("error %q does not name %s", err, denied)
			}
			if f.state(t) != before {
				t.Error("a refused erasure changed the database")
			}
		})
	}
}

// An error in the middle of the purges rolls the whole erasure back: no
// tombstone, no erased value, no mark and no op stays.
func TestEraseMemberFailureLeavesNothing(t *testing.T) {
	f := newEraseFixture(t, day("2025-12-31"))
	before := f.state(t)
	calls := 0
	failing := func(ctx context.Context, tx *sql.Tx, o op.Op, epoch int64, device string) error {
		calls++
		if calls == 3 {
			return errors.New("disk full")
		}
		return replica.PurgeOwn(ctx, tx, o, epoch, device)
	}
	if _, err := f.erase(erasedLast, allWritable, failing); err == nil {
		t.Fatal("erasure succeeded despite the failing purge")
	}
	if calls != 3 {
		t.Fatalf("purge called %d times", calls)
	}
	if f.state(t) != before {
		t.Error("a failed erasure changed the database")
	}
	if found := holds(t, f.conn, erasedIBAN); !slices.Contains(found, "member_bank_details") {
		t.Errorf("IBAN after a failed erasure only in %v", found)
	}
}

// The tables an erasure purges are exactly the purge allowlist of this app's
// sync schema version (ADR 0004 sections 2.1 and 3).
func TestErasureTablesMatchPurgeAllowlist(t *testing.T) {
	got := store.ErasureTables()
	want := replica.PurgeAllowlist(segment.SchemaVersion)
	if !maps.Equal(got, want) {
		t.Errorf("erasure tables %v, purge allowlist %v", got, want)
	}
}
