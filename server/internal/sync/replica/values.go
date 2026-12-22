package replica

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// ErrInvalidValue is returned for a value the table of its column can never
// hold (§13.2 rule 9). It wraps ErrInvalidOp. Its text names table and
// column, never the value.
var ErrInvalidValue = fmt.Errorf("%w: value", ErrInvalidOp)

// valueRules are the fixed rules of the synced tables (NOT NULL, CHECK) by
// the sync schema version that introduced them. Like purgeAllowlists they
// are written out here and never read from the database, so that the verdict
// on a segment depends only on its content and its schema version.
//
// A migration that adds, tightens or loosens a rule raises
// segment.SchemaVersion and adds an entry here; a rule that no longer holds
// gets until, the first version without it, and is never removed: older
// segments are still judged by it. TestValueRulesMatchTables compares every
// schema version with the tables its migrations create.
//
// Not listed are the primary key columns (Validate) and updated_at, which no
// op carries.
var valueRules = []struct {
	since, until int // until 0: still valid
	table        string
	notNull      string // columns that are NOT NULL
	numeric      string // columns with numeric affinity (INTEGER)
	oneOf        map[string][]string
}{
	{since: 1, table: "members", notNull: "number first_name last_name created_at", numeric: "number"},
	{since: 1, table: "roles", notNull: "name created_at"},
	{since: 1, table: "groups", notNull: "name created_at"},
	{since: 1, table: "sections", notNull: "name created_at"},
	{since: 1, table: "member_honors", notNull: "member_id kind title honor_date created_at", numeric: "milestone"},
	{since: 1, table: "member_membership", notNull: "years_adjust created_at", numeric: "years_adjust"},
	{since: 1, table: "tasks", notNull: "title status recurrence created_at"},
	{since: 1, table: "qualification_types", notNull: "name inspection_only created_at", numeric: "validity_months inspection_only"},
	{since: 1, table: "member_qualifications", notNull: "member_id type_id issued_date created_at"},
	{since: 1, table: "households", notNull: "name share_address share_bank created_at", numeric: "share_address share_bank"},
	{since: 1, table: "household_members", notNull: "household_id created_at"},
	{since: 1, table: "events", notNull: "title category starts_at ends_at all_day time_zone recurrence created_at", numeric: "all_day"},
	{since: 1, table: "event_audiences", notNull: "created_at"},
	{since: 1, table: "event_exceptions", notNull: "created_at"},
	{since: 1, table: "event_attendance", notNull: "status created_at"},
	{since: 1, table: "member_guardians", notNull: "member_id created_at"},
	{since: 1, table: "member_sepa_mandates", notNull: "mandate_reference created_at"},
	{since: 1, table: "sepa_creditor", notNull: "name creditor_id iban created_at"},
	{since: 1, table: "sepa_runs", notNull: "collection_date creditor_name creditor_id creditor_iban created_at"},
	{since: 1, table: "sepa_run_items",
		notNull: "run_id fee_id member_id amount_cents sequence_type mandate_reference mandate_date debtor_name iban remittance created_at",
		numeric: "amount_cents"},
	{since: 1, table: "finance_transaction_bank", notNull: "is_return created_at", numeric: "is_return"},
	{since: 1, table: "finance_transactions", notNull: "date description amount_cents type created_at", numeric: "amount_cents",
		oneOf: map[string][]string{"type": {"income", "expense"}}},
	{since: 1, table: "member_fees", notNull: "member_id amount_cents due_date year created_at", numeric: "amount_cents year"},
	{since: 1, table: "fee_models", notNull: "name amount_cents interval pro_rata created_at", numeric: "amount_cents min_age max_age pro_rata"},
	{since: 1, table: "member_fee_models", notNull: "created_at"},
	{since: 1, table: "fee_runs", notNull: "period_from period_to due_date created_at"},
	{since: 1, table: "fee_charges", notNull: "run_id member_id fee_model_id period_start period_end created_at"},
	{since: 1, table: "member_fee_payments", notNull: "fee_id transaction_id amount_cents created_at", numeric: "amount_cents"},
	{since: 1, table: "donation_settings",
		notNull: "issuer_name issuer_address tax_office tax_number exemption_kind exemption_date purposes fees_deductible created_at",
		numeric: "fees_deductible"},
	{since: 1, table: "donors", notNull: "name created_at"},
	{since: 1, table: "finance_transaction_donations", notNull: "expense_waiver created_at", numeric: "expense_waiver"},
	{since: 1, table: "donation_receipts",
		notNull: "number year sequence kind recipient_name recipient_address period_start period_end total_cents issue_date issuer created_at",
		numeric: "year sequence total_cents"},
	{since: 1, table: "donation_receipt_items", notNull: "receipt_id item_date kind amount_cents expense_waiver created_at",
		numeric: "amount_cents expense_waiver"},
	{since: 1, table: "inventory_items", notNull: "name category quantity location created_at", numeric: "quantity purchase_price_cents"},
	{since: 1, table: "inventory_loans", notNull: "item_id member_id loaned_at notes created_at"},
	{since: 1, table: "inventory_item_status", notNull: "condition created_at", numeric: "interval_months"},
	{since: 1, table: "inventory_maintenance", notNull: "item_id performed_on created_at", numeric: "cost_cents"},
	{since: 4, table: "group_qualification_rules", notNull: "group_id type_id created_at"},
	{since: 5, table: "assemblies", notNull: "notice_days created_at", numeric: "notice_days"},
	{since: 5, table: "assembly_agenda_items", notNull: "event_id position title created_at", numeric: "position"},
	{since: 6, table: "assemblies", notNull: "voting_min_age", numeric: "voting_min_age"},
	{since: 7, table: "assemblies", notNull: "quorum_kind quorum_value", numeric: "quorum_value"},
	{since: 8, table: "assembly_resolutions", notNull: "agenda_item_id text votes_yes votes_no votes_abstain outcome created_at",
		numeric: "votes_yes votes_no votes_abstain"},
}

// valueRule is one entry of valueRules for one column.
type valueRule struct {
	since, until     int
	notNull, numeric bool
	oneOf            []string
}

// columnRules holds valueRules by table and column.
var columnRules = func() map[string]map[string][]valueRule {
	out := map[string]map[string][]valueRule{}
	for _, e := range valueRules {
		if out[e.table] == nil {
			out[e.table] = map[string][]valueRule{}
		}
		add := func(col string, r valueRule) {
			r.since, r.until = e.since, e.until
			out[e.table][col] = append(out[e.table][col], r)
		}
		for _, c := range strings.Fields(e.notNull) {
			add(c, valueRule{notNull: true})
		}
		for _, c := range strings.Fields(e.numeric) {
			add(c, valueRule{numeric: true})
		}
		for c, vals := range e.oneOf {
			add(c, valueRule{oneOf: vals})
		}
	}
	return out
}()

// CheckValues checks the values an op or change sets in table against the
// fixed rules the table has in schema version schema, and returns
// ErrInvalidValue for the first column (by name) that breaks one. Unknown
// tables and columns are left to Validate.
func CheckValues(schema int, table string, set map[string]any) error {
	bad, why := "", ""
	for col, v := range set {
		if bad != "" && col > bad {
			continue
		}
		for _, r := range columnRules[table][col] {
			if schema < r.since || (r.until > 0 && schema >= r.until) {
				continue
			}
			if msg := r.breaks(v); msg != "" {
				bad, why = col, msg
				break
			}
		}
	}
	if bad == "" {
		return nil
	}
	return fmt.Errorf("%w: %s.%s: %s", ErrInvalidValue, table, bad, why)
}

// breaks says why v breaks the rule, or returns "".
func (r *valueRule) breaks(v any) string {
	switch s, isText := v.(string); {
	case v == nil:
		if r.notNull {
			return "must not be null"
		}
	case r.oneOf != nil && (!isText || !slices.Contains(r.oneOf, s)):
		return "is not one of the allowed values"
	case r.numeric && isText && unsafeNumericText(s):
		return "text not allowed as a number"
	}
	return ""
}

// maxNumericText is the longest text in bytes admitted in a numeric column.
// Without an exponent a number needs more than 308 digits to be infinite.
const maxNumericText = 255

// unsafeNumericText reports whether the text s is refused in a numeric
// column, where SQLite converts text that looks like a number. A text such as
// 1e999 becomes infinite, which the protocol does not have (§10): the
// uniqueness check and every snapshot of the row would fail on it.
//
// The rule does not follow SQLite's parser, whose results differ from other
// ones in corner cases. It refuses every text that could be infinite for any
// parser of decimal numbers: with an exponent (a digit and an e anywhere),
// with a NUL, or longer than maxNumericText. The app writes numbers only, and
// one that ever wrote digits as text is not affected.
func unsafeNumericText(s string) bool {
	return len(s) > maxNumericText || strings.Contains(s, "\x00") ||
		(strings.ContainsAny(s, "eE") && strings.ContainsAny(s, "0123456789"))
}

// CheckValues reports whether the tables of this app can hold every value of
// s and an encoded snapshot can carry it. A state read from the database
// fails it when a change left waiting by an app version without this check
// is invalid; other devices refuse a snapshot with it.
func (s *Snapshot) CheckValues() error {
	for i := range s.Rows {
		r := &s.Rows[i]
		set := make(map[string]any, len(r.Cells))
		for c, cell := range r.Cells {
			if f, ok := cell.V.(float64); ok && (math.IsInf(f, 0) || math.IsNaN(f)) {
				return fmt.Errorf("%w: %s.%s: number out of range", ErrInvalidValue, r.T, c)
			}
			set[c] = cell.V
		}
		if err := CheckValues(segment.SchemaVersion, r.T, set); err != nil {
			return err
		}
	}
	for i := range s.Pending {
		if err := CheckValues(segment.SchemaVersion, s.Pending[i].T, s.Pending[i].Set); err != nil {
			return err
		}
	}
	return nil
}
