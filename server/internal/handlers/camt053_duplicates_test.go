package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Example IBANs from bank documentation, never real accounts.
const (
	clubIBAN  = "DE02120300000000202051"
	otherClub = "DE89370400440532013000"
	payerIBAN = "DE12500105170648489890"
	otherIBAN = "DE75512108001245126199"
)

// stmtEntry is one entry of a synthetic CAMT.053 statement.
type stmtEntry struct {
	ref, date, amount, ind, iban, text string
}

func (e stmtEntry) xml() string {
	ref := ""
	if e.ref != "" {
		ref = "<AcctSvcrRef>" + e.ref + "</AcctSvcrRef>"
	}
	party, acct := "Dbtr", "DbtrAcct"
	if e.ind == "DBIT" {
		party, acct = "Cdtr", "CdtrAcct"
	}
	return fmt.Sprintf(`<Ntry><Amt Ccy="EUR">%s</Amt><CdtDbtInd>%s</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts>
<BookgDt><Dt>%s</Dt></BookgDt>%s<NtryDtls><TxDtls>
<RltdPties><%s><Nm>Ida Wendt</Nm></%s><%s><Id><IBAN>%s</IBAN></Id></%s></RltdPties>
<RmtInf><Ustrd>%s</Ustrd></RmtInf></TxDtls></NtryDtls></Ntry>`,
		e.amount, e.ind, e.date, ref, party, party, acct, e.iban, acct, e.text)
}

func statement(account string, entries ...stmtEntry) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.08"><BkToCstmrStmt><Stmt>
<Acct><Id><IBAN>` + account + `</IBAN></Id></Acct>`)
	for _, e := range entries {
		b.WriteString(e.xml())
	}
	b.WriteString(`</Stmt></BkToCstmrStmt></Document>`)
	return b.String()
}

// camtDuplicateSetup returns a database and a function that imports a
// statement as a treasurer on a device without club (all scopes writable).
func camtDuplicateSetup(t *testing.T) (*sql.DB, func(xml string) openapi.Camt053ImportResponse) {
	t.Helper()
	conn, err := dbpkg.Open(context.Background(), filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))

	const secret = "test-secret"
	api := New(&config.Config{JWTSecret: secret}, conn)
	router := chi.NewRouter()
	router.Post("/import", func(w http.ResponseWriter, r *http.Request) {
		auth.Middleware(secret)(http.HandlerFunc(api.ImportFinanceTransactionsCamt053)).ServeHTTP(w,
			r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
	})
	token, err := auth.NewToken("kasse@example.org", openapi.TREASURER, secret)
	if err != nil {
		t.Fatal(err)
	}
	return conn, func(xml string) openapi.Camt053ImportResponse {
		t.Helper()
		body, _ := json.Marshal(openapi.Camt053ImportRequest{Xml: xml})
		req := httptest.NewRequest(http.MethodPost, "/import", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("import = %d: %s", rec.Code, rec.Body)
		}
		var res openapi.Camt053ImportResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
}

func liveTransactions(t *testing.T, conn *sql.DB) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM finance_transactions WHERE deleted_at IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func wantCounts(t *testing.T, label string, got openapi.Camt053ImportResponse, imported, duplicates, total int) {
	t.Helper()
	if got.ImportedCount != imported || got.DuplicateCount != duplicates || got.SkippedCount != 0 || got.TotalCount != total {
		t.Errorf("%s: imported %d, duplicates %d, skipped %d, total %d; want %d, %d, 0, %d", label,
			got.ImportedCount, got.DuplicateCount, got.SkippedCount, got.TotalCount, imported, duplicates, total)
	}
}

var (
	fee1    = stmtEntry{date: "2026-10-05", amount: "180.00", ind: "CRDT", iban: payerIBAN, text: "Beitrag 2026 Mitglied 1013"}
	fee2    = stmtEntry{date: "2026-10-07", amount: "90.00", ind: "CRDT", iban: otherIBAN, text: "Beitrag 2026 Mitglied 1007"}
	expense = stmtEntry{date: "2026-10-09", amount: "45.50", ind: "DBIT", iban: otherIBAN, text: "Rechnung 4711"}
)

// Importing the same statement twice books every entry once.
func TestCamt053DoubleImport(t *testing.T) {
	conn, importXML := camtDuplicateSetup(t)
	xml := statement(clubIBAN, fee1, fee2, expense)

	wantCounts(t, "first import", importXML(xml), 3, 0, 3)
	var before string
	conn.QueryRow(`SELECT group_concat(id || updated_at || description || amount_cents, ',') FROM finance_transactions`).Scan(&before)

	wantCounts(t, "second import", importXML(xml), 0, 3, 3)
	if n := liveTransactions(t, conn); n != 3 {
		t.Errorf("transactions after double import = %d, want 3", n)
	}
	var after string
	conn.QueryRow(`SELECT group_concat(id || updated_at || description || amount_cents, ',') FROM finance_transactions`).Scan(&after)
	if before != after {
		t.Errorf("existing transactions changed by the second import:\n%s\n%s", before, after)
	}
}

// Of an overlapping statement only the new entries are booked.
func TestCamt053PartialOverlap(t *testing.T) {
	conn, importXML := camtDuplicateSetup(t)
	wantCounts(t, "first statement", importXML(statement(clubIBAN, fee1, fee2)), 2, 0, 2)
	wantCounts(t, "overlapping statement", importXML(statement(clubIBAN, fee2, expense)), 1, 1, 2)
	if n := liveTransactions(t, conn); n != 3 {
		t.Errorf("transactions = %d, want 3", n)
	}
}

// Two genuinely identical entries in one statement are two transactions, and
// stay two when the statement or a longer one is imported again.
func TestCamt053IdenticalEntriesAreNotMerged(t *testing.T) {
	conn, importXML := camtDuplicateSetup(t)
	wantCounts(t, "first import", importXML(statement(clubIBAN, fee1, fee1)), 2, 0, 2)
	wantCounts(t, "same statement", importXML(statement(clubIBAN, fee1, fee1)), 0, 2, 2)
	wantCounts(t, "third identical entry", importXML(statement(clubIBAN, fee1, fee1, fee1)), 1, 2, 3)
	if n := liveTransactions(t, conn); n != 3 {
		t.Errorf("transactions = %d, want 3", n)
	}
}

// Entries that differ only in the counter account, the direction or the
// club's own account are not duplicates.
func TestCamt053HashFields(t *testing.T) {
	conn, importXML := camtDuplicateSetup(t)
	other := fee1
	other.iban = otherIBAN
	debit := fee1
	debit.ind = "DBIT"
	wantCounts(t, "first import", importXML(statement(clubIBAN, fee1)), 1, 0, 1)
	wantCounts(t, "other payer", importXML(statement(clubIBAN, other)), 1, 0, 1)
	wantCounts(t, "debit", importXML(statement(clubIBAN, debit)), 1, 0, 1)
	wantCounts(t, "other club account", importXML(statement(otherClub, fee1)), 1, 0, 1)
	changed := fee1
	changed.text = "Beitrag 2026 Mitglied 1014"
	wantCounts(t, "other text", importXML(statement(clubIBAN, changed)), 1, 0, 1)
	if n := liveTransactions(t, conn); n != 5 {
		t.Errorf("transactions = %d, want 5", n)
	}
}

// With a bank reference the reference decides: entries with different
// references are not merged even if all else is equal, and an entry with a
// known reference is a duplicate. NONREF counts as no reference.
func TestCamt053BankReference(t *testing.T) {
	conn, importXML := camtDuplicateSetup(t)
	a, b := fee1, fee1
	a.ref, b.ref = "2026100500001", "2026100500002"
	wantCounts(t, "first import", importXML(statement(clubIBAN, a, b)), 2, 0, 2)
	wantCounts(t, "again", importXML(statement(clubIBAN, b, a)), 0, 2, 2)

	// The bank shortened the remittance text in a later export.
	shortened := a
	shortened.text = "Beitrag 2026"
	wantCounts(t, "same reference, other text", importXML(statement(clubIBAN, shortened)), 0, 1, 1)

	c := fee2
	c.ref = "NONREF"
	wantCounts(t, "NONREF", importXML(statement(clubIBAN, c)), 1, 0, 1)
	wantCounts(t, "NONREF again", importXML(statement(clubIBAN, fee2)), 0, 1, 1)
	if n := liveTransactions(t, conn); n != 3 {
		t.Errorf("transactions = %d, want 3", n)
	}
}

// withoutBankPermission turns the device into a club member whose keys are
// not unlocked: finance stays writable for the handler, members.bank is not.
func withoutBankPermission(t *testing.T, conn *sql.DB) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status)
		VALUES (1, 'club', 'Testverein', 'pub', 'age', x'00', x'00', 'member')`); err != nil {
		t.Fatal(err)
	}
}

func storedImportKeys(t *testing.T, conn *sql.DB) string {
	t.Helper()
	var keys sql.NullString
	if err := conn.QueryRow(`SELECT group_concat(import_key, ',') FROM (SELECT import_key FROM finance_import_keys ORDER BY import_key)`).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	return keys.String
}

// On a device that may not write bank data only entries with a bank
// reference get a key, and it does not depend on the counter IBAN, so the
// payer's IBAN cannot be recovered from it. A device with the permission keys
// every entry, the ones without reference by the counter IBAN.
func TestCamt053KeyWithoutBankPermissionHasNoIBAN(t *testing.T) {
	withRef := fee2
	withRef.ref = "2026100700001"
	keys := func(bankAllowed bool, iban string) string {
		conn, importXML := camtDuplicateSetup(t)
		if !bankAllowed {
			withoutBankPermission(t, conn)
		}
		a, b := fee1, withRef
		a.iban, b.iban = iban, iban
		wantCounts(t, "import", importXML(statement(clubIBAN, a, b)), 2, 0, 2)
		if n := countRows(t, conn, "finance_transaction_bank"); bankAllowed != (n == 2) {
			t.Fatalf("bank rows = %d with bank permission %v", n, bankAllowed)
		}
		k := storedImportKeys(t, conn)
		want := 1
		if bankAllowed {
			want = 2
		}
		if got := len(strings.Split(k, ",")); k == "" || got != want {
			t.Fatalf("stored keys %q, want %d", k, want)
		}
		return k
	}
	if a, b := keys(false, payerIBAN), keys(false, otherIBAN); a != b {
		t.Errorf("keys without bank permission depend on the counter IBAN:\n%s\n%s", a, b)
	}
	if a, b := keys(true, payerIBAN), keys(true, otherIBAN); a == b {
		t.Error("keys with bank permission do not distinguish the counter IBAN")
	}

	// Without the permission duplicates are detected by the bank reference
	// only; entries without one are imported again.
	conn, importXML := camtDuplicateSetup(t)
	withoutBankPermission(t, conn)
	wantCounts(t, "first import", importXML(statement(clubIBAN, fee1, withRef, expense)), 3, 0, 3)
	wantCounts(t, "again", importXML(statement(clubIBAN, fee1, withRef, expense)), 2, 1, 3)
}

// Two members pay the same amount with the same standard text on the same
// day, and the payments arrive on two overlapping statements without bank
// references. Without the bank permission the payer's IBAN is not compared,
// so the second payment must not be taken for a duplicate of the first: it
// is imported, never silently dropped.
func TestCamt053WithoutBankPermissionKeepsSamePaymentsOfDifferentPayers(t *testing.T) {
	first := stmtEntry{date: "2026-10-05", amount: "60.00", ind: "CRDT", iban: payerIBAN, text: "Mitgliedsbeitrag 2026"}
	second := first
	second.iban = otherIBAN

	conn, importXML := camtDuplicateSetup(t)
	withoutBankPermission(t, conn)
	wantCounts(t, "first statement", importXML(statement(clubIBAN, first)), 1, 0, 1)
	wantCounts(t, "second statement", importXML(statement(clubIBAN, second)), 1, 0, 1)
	if n := liveTransactions(t, conn); n != 2 {
		t.Errorf("transactions = %d, want 2", n)
	}
	if k := storedImportKeys(t, conn); k != "" {
		t.Errorf("stored keys %q for entries without bank reference, want none", k)
	}

	// With the permission the counter IBAN tells the payments apart.
	conn, importXML = camtDuplicateSetup(t)
	wantCounts(t, "first statement, bank permission", importXML(statement(clubIBAN, first)), 1, 0, 1)
	wantCounts(t, "second statement, bank permission", importXML(statement(clubIBAN, second)), 1, 0, 1)
}

// Only imported transactions count: a booking entered by hand is not matched,
// and an imported transaction that was deleted is booked again.
func TestCamt053OnlyLiveImportsCount(t *testing.T) {
	conn, importXML := camtDuplicateSetup(t)
	if _, err := conn.Exec(`INSERT INTO finance_transactions (id, date, description, amount_cents, type)
		VALUES ('manual', '2026-10-05T00:00:00.000Z', 'Beitrag 2026 Mitglied 1013', 18000, 'income')`); err != nil {
		t.Fatal(err)
	}
	wantCounts(t, "next to a manual booking", importXML(statement(clubIBAN, fee1)), 1, 0, 1)
	if _, err := conn.Exec(`UPDATE finance_transactions SET deleted_at = '2026-11-01T00:00:00.000Z' WHERE id <> 'manual'`); err != nil {
		t.Fatal(err)
	}
	wantCounts(t, "after deleting the import", importXML(statement(clubIBAN, fee1)), 1, 0, 1)
	if n := liveTransactions(t, conn); n != 2 {
		t.Errorf("transactions = %d, want 2", n)
	}
}
