package db

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// The upgrade test walks a database through every schema version, one
// migration at a time, as a club that installed the first release and kept
// updating would. After each migration it adds synthetic rows to the tables
// that exist at that version (upgradeSeeds). It checks after every migration
// and once more after the last one that every row written before is still
// there with unchanged values in all columns that still exist.
//
// A new migration needs an entry in upgradeSeeds: rows for the tables it
// creates and values for the columns it adds. The test fails until it has one.

// seedRow is one synthetic row written after a migration. With where set, the
// matching rows are updated instead (for single-row tables such as
// sync_device, which gain columns but cannot take a second row).
type seedRow struct {
	table string
	set   map[string]any
	where map[string]any
}

// uid returns a synthetic UUIDv7 for test row n.
func uid(n int) string {
	return fmt.Sprintf("0193f6a0-0000-7000-8000-%012d", n)
}

// Synthetic timestamps in the database format (docs/data-model.md).
const (
	tsJan   = "2025-01-15T10:00:00.000Z"
	tsFeb   = "2025-02-20T18:30:00.000Z"
	tsMar   = "2025-03-01T08:15:00.000Z"
	tsDel   = "2025-04-02T12:00:00.000Z"
	dateOne = "2025-06-01T00:00:00.000Z"
	dateTwo = "2026-06-01T00:00:00.000Z"
)

// Ids of the synthetic rows, so later versions can reference earlier ones.
var (
	userTreasurer, userDeleted, userTrainer = uid(1), uid(2), uid(3)
	memberErika, memberMax, memberTwin      = uid(10), uid(11), uid(12)
	roleBoard, roleOld                      = uid(20), uid(21)
	groupYouth, groupOld                    = uid(22), uid(23)
	sectionFootball, sectionOld             = uid(24), uid(25)
	itemBall, itemOld                       = uid(30), uid(31)
	txIncome, txExpense                     = uid(40), uid(41)
	feeErika, feeMax                        = uid(42), uid(43)
	qualTrainer, qualClearance              = uid(50), uid(51)
	householdOne                            = uid(60)
	eventTraining, eventOld, eventAssembly  = uid(70), uid(71), uid(72)
	sepaRun                                 = uid(80)
	feeModelAdult, feeModelOld              = uid(90), uid(91)
	feeRun                                  = uid(92)
	donorOne                                = uid(100)
	receiptOne, receiptDuplicate            = uid(101), uid(102)
)

// upgradeSeeds holds the rows written after each migration, by version. Every
// migration needs an entry; after seeding, every table must hold a row and
// every column a non-NULL value, so new tables and columns cannot be missed.
// Tombstoned rows (deleted_at set) are part of the data that must survive.
var upgradeSeeds = map[int64][]seedRow{
	1: {
		{table: "users", set: map[string]any{"id": userTreasurer, "email": "kasse@example.org", "password": "$2a$10$syntheticsyntheticsynthetic", "app_role": "TREASURER", "created_at": tsJan, "updated_at": tsFeb}},
		{table: "users", set: map[string]any{"id": userDeleted, "email": "alt@example.org", "password": "$2a$10$synthetic", "app_role": "READONLY", "created_at": tsJan, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "audit_log", set: map[string]any{"id": uid(5), "action": "CREATE", "entity": "member", "entity_id": memberErika, "user_id": userTreasurer, "data": `{"first_name":"Erika"}`, "created_at": tsJan}},
		{table: "members", set: map[string]any{"id": memberErika, "number": 1, "first_name": "Erika", "last_name": "Musterfrau", "birthday": "1990-04-01T00:00:00.000Z", "entry_date": "2010-01-01T00:00:00.000Z", "exit_date": "2027-12-31T00:00:00.000Z", "comment": "Übungsleiterin", "created_at": tsJan, "updated_at": tsFeb}},
		{table: "members", set: map[string]any{"id": memberMax, "number": 2, "first_name": "Max", "last_name": "Mustermann", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "roles", set: map[string]any{"id": roleBoard, "name": "Vorstand", "created_at": tsJan, "updated_at": tsJan}},
		{table: "roles", set: map[string]any{"id": roleOld, "name": "Kassenprüfung", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "groups", set: map[string]any{"id": groupYouth, "name": "Jugend", "created_at": tsJan, "updated_at": tsJan}},
		{table: "groups", set: map[string]any{"id": groupOld, "name": "Senioren", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "sections", set: map[string]any{"id": sectionFootball, "name": "Fußball", "created_at": tsJan, "updated_at": tsJan}},
		{table: "sections", set: map[string]any{"id": sectionOld, "name": "Schach", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_roles", set: map[string]any{"member_id": memberErika, "role_id": roleBoard, "updated_at": tsJan}},
		{table: "member_roles", set: map[string]any{"member_id": memberErika, "role_id": roleOld, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_groups", set: map[string]any{"member_id": memberErika, "group_id": groupYouth, "updated_at": tsJan}},
		{table: "member_groups", set: map[string]any{"member_id": memberMax, "group_id": groupOld, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_sections", set: map[string]any{"member_id": memberErika, "section_id": sectionFootball, "updated_at": tsJan}},
		{table: "member_sections", set: map[string]any{"member_id": memberMax, "section_id": sectionOld, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "inventory_items", set: map[string]any{"id": itemBall, "name": "Ball", "description": "Größe 5", "serial_number": "SN-001", "category": "Sport", "quantity": 12, "location": "Geräteraum", "purchase_date": "2024-03-01T00:00:00.000Z", "purchase_price_cents": 2999, "created_at": tsJan, "updated_at": tsJan}},
		{table: "inventory_items", set: map[string]any{"id": itemOld, "name": "Tor", "category": "Sport", "quantity": 1, "location": "Platz", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "inventory_loans", set: map[string]any{"id": uid(32), "item_id": itemBall, "member_id": memberErika, "loaned_at": tsJan, "due_date": tsMar, "returned_at": tsFeb, "notes": "Training", "created_at": tsJan, "updated_at": tsFeb}},
		{table: "inventory_loans", set: map[string]any{"id": uid(33), "item_id": itemOld, "member_id": memberMax, "loaned_at": tsJan, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_contacts", set: map[string]any{"member_id": memberErika, "email": "erika@example.org", "phone": "+49 30 1234567", "phone_mobile": "+49 151 1234567", "street": "Musterstraße 1", "postal_code": "12345", "city": "Musterstadt", "state": "Berlin", "updated_at": tsJan}},
		{table: "member_contacts", set: map[string]any{"member_id": memberMax, "email": "max@example.org", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_bank_details", set: map[string]any{"member_id": memberErika, "account_holder": "Erika Musterfrau", "iban": "DE02120300000000202051", "bic": "BYLADEM1001", "bank_name": "Testbank", "sepa_mandate_date": "2020-01-01T00:00:00.000Z", "updated_at": tsJan}},
		{table: "member_bank_details", set: map[string]any{"member_id": memberMax, "iban": "DE02500105170137075030", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "finance_transactions", set: map[string]any{"id": txIncome, "date": tsJan, "description": "Beitrag 2025", "amount_cents": 12000, "type": "income", "category": "Beiträge", "notes": "Überweisung", "created_at": tsJan, "updated_at": tsJan}},
		{table: "finance_transactions", set: map[string]any{"id": txExpense, "date": tsFeb, "description": "Bälle", "amount_cents": 3599, "type": "expense", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_fees", set: map[string]any{"id": feeErika, "member_id": memberErika, "amount_cents": 12000, "due_date": tsJan, "paid_date": tsFeb, "description": "Jahresbeitrag", "year": 2025, "created_at": tsJan, "updated_at": tsFeb}},
		{table: "member_fees", set: map[string]any{"id": feeMax, "member_id": memberMax, "amount_cents": 6000, "due_date": tsJan, "year": 2025, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "user_preferences", set: map[string]any{"id": uid(6), "user_id": userTreasurer, "key": "theme", "value": "dark", "updated_at": tsJan}},
		{table: "refresh_tokens", set: map[string]any{"id": uid(7), "token": "synthetic-refresh", "user_id": userTreasurer, "created_at": tsJan, "expires_at": tsMar}},
		{table: "password_reset_tokens", set: map[string]any{"id": uid(8), "token": "synthetic-reset", "user_id": userTreasurer, "created_at": tsJan, "expires_at": tsMar}},
	},
	2: {
		// The member number is no longer unique in SQLite: two devices may
		// assign the same number, and both rows must survive later updates.
		{table: "members", set: map[string]any{"id": memberTwin, "number": 1, "first_name": "Erik", "last_name": "Zwilling", "updated_at": tsMar}},
		{table: "sync_device", where: map[string]any{"id": 1}, set: map[string]any{"device_id": uid(200), "sign_key_ref": "keyring:sign", "enc_key_ref": "keyring:enc", "hlc": "0194a1b2c3d4-0001"}},
		{table: "sync_field_clock", set: map[string]any{"tbl": "members", "pk": `{"id":"` + memberErika + `"}`, "col": "first_name", "hlc": "0194a1b2c3d4-0001", "device_id": uid(200)}},
		{table: "sync_outbox", set: map[string]any{"seq": 1, "scope": "members.core", "hlc": "0194a1b2c3d4-0001", "op": `{"t":"members"}`, "created_at": tsMar}},
		{table: "sync_conflicts", set: map[string]any{"tbl": "members", "pk": `{"id":"` + memberTwin + `"}`, "col": "number", "value": "1", "kept_pk": `{"id":"` + memberErika + `"}`, "detected_at": tsMar}},
	},
	3: {
		{table: "sync_device", where: map[string]any{"id": 1}, set: map[string]any{"sign_pub": "c3ludGhldGljLXNpZ24tcHVi", "age_recipient": "age1synthetic"}},
		{table: "sync_club", set: map[string]any{"id": 1, "club_id": uid(201), "name": "TSV Beispiel", "root_sign_pub": "c3ludGhldGljLXJvb3Q", "root_age_recipient": "age1syntheticroot", "genesis": []byte("genesis"), "genesis_sig": []byte("sig"), "acl_version": 1, "acl_hash": "aclhash1", "status": "member", "transport": `{"kind":"folder"}`, "join_invite_id": uid(202), "created_at": tsMar}},
		{table: "sync_acl", set: map[string]any{"version": 1, "hash": "aclhash1", "body": []byte(`{"v":1}`), "sig": []byte("aclsig")}},
		{table: "sync_keys", set: map[string]any{"scope": "members.core", "epoch": 1, "wrapped": []byte("wrapped-key")}},
		{table: "sync_key_drafts", set: map[string]any{"scope": "members.bank", "epoch": 2, "wrapped": []byte("draft-key")}},
		{table: "sync_invites", set: map[string]any{"invite_id": uid(202), "secret": []byte("invite-secret"), "role": "TREASURER", "person": "Kasse", "created_at": tsMar, "expires_at": dateOne, "used_at": tsMar, "used_by": uid(203)}},
		{table: "sync_streams", set: map[string]any{"device_id": uid(200), "scope": "members.core", "seq": 3, "hash": "segmenthash", "status": "ok"}},
	},
	4: {
		{table: "sync_field_clock", set: map[string]any{"tbl": "members", "pk": `{"id":"` + memberErika + `"}`, "col": "last_name", "hlc": "0194a1b2c3d4-0002", "device_id": uid(203), "clock_epoch": 2}},
		{table: "sync_outbox", set: map[string]any{"seq": 2, "scope": "finance", "hlc": "0194a1b2c3d4-0003", "op": `{"t":"finance_transactions"}`, "created_at": tsMar, "clock_epoch": 2}},
		{table: "sync_clock_epochs", set: map[string]any{"scope": "members.core", "clock_epoch": 2}},
		{table: "sync_streams", set: map[string]any{"device_id": uid(203), "scope": "finance", "seq": 1, "hash": "otherhash", "status": "waiting", "failures": 2, "detail": "segment not yet complete"}},
		{table: "sync_scopes", set: map[string]any{"scope": "members.core", "snapshot": "snapshots/members.core/1.age", "hash": "snaphash", "loaded_at": tsMar}},
		{table: "sync_uploads", set: map[string]any{"path": "segments/x/4.age", "data": []byte("segment-bytes"), "created_at": tsMar}},
		{table: "sync_pending", set: map[string]any{"id": 1, "scope": "members.core", "device_id": uid(203), "clock_epoch": 2, "hlc": "0194a1b2c3d4-0004", "op": `{"t":"member_roles"}`, "reason": "missing reference", "created_at": tsMar}},
		{table: "sync_history", set: map[string]any{"id": 1, "scope": "members.core", "device_id": uid(203), "seq": 1, "tbl": "members", "pk": `{"id":"` + memberErika + `"}`, "clock_epoch": 2, "hlc": "0194a1b2c3d4-0002", "op": `{"t":"members"}`, "applied_at": tsMar}},
		{table: "sync_clock_warnings", set: map[string]any{"device_id": uid(203), "hlc": "0194ffffffff-0000", "seen_at": tsMar}},
	},
	5: {
		{table: "member_membership", set: map[string]any{"member_id": memberErika, "years_adjust": -2, "created_at": tsMar, "updated_at": tsMar}},
		{table: "member_membership", set: map[string]any{"member_id": memberMax, "years_adjust": 1, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_honors", set: map[string]any{"id": uid(52), "member_id": memberErika, "kind": "membership", "milestone": 25, "title": "Silberne Ehrennadel", "honor_date": tsMar, "note": "Jahreshauptversammlung", "created_at": tsMar, "updated_at": tsMar}},
		{table: "member_honors", set: map[string]any{"id": uid(53), "member_id": memberMax, "kind": "other", "title": "Dank", "honor_date": tsMar, "updated_at": tsDel, "deleted_at": tsDel}},
	},
	6: {
		{table: "qualification_types", set: map[string]any{"id": qualTrainer, "name": "Trainer-C-Lizenz", "validity_months": 48, "inspection_only": 0, "created_at": tsMar, "updated_at": tsMar}},
		{table: "qualification_types", set: map[string]any{"id": qualClearance, "name": "Erweitertes Führungszeugnis", "inspection_only": 1, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_qualifications", set: map[string]any{"id": uid(54), "member_id": memberErika, "type_id": qualTrainer, "issued_date": tsJan, "expiry_date": "2029-01-15T00:00:00.000Z", "note": "Lehrgang", "created_at": tsMar, "updated_at": tsMar}},
		{table: "member_qualifications", set: map[string]any{"id": uid(55), "member_id": memberMax, "type_id": qualClearance, "issued_date": tsJan, "updated_at": tsDel, "deleted_at": tsDel}},
	},
	7: {
		{table: "tasks", set: map[string]any{"id": uid(56), "title": "Hallenzeiten beantragen", "description": "Für die Saison", "due_date": dateOne, "status": "in_progress", "recurrence": "yearly", "assignee_member_id": memberErika, "assignee_role_id": roleBoard, "linked_member_id": memberErika, "created_at": tsMar, "updated_at": tsMar}},
		{table: "tasks", set: map[string]any{"id": uid(57), "title": "Alt", "status": "done", "updated_at": tsDel, "deleted_at": tsDel}},
	},
	8: {
		{table: "households", set: map[string]any{"id": householdOne, "name": "Familie Musterfrau", "payer_member_id": memberErika, "share_address": 1, "share_bank": 1, "created_at": tsMar, "updated_at": tsMar}},
		{table: "households", set: map[string]any{"id": uid(61), "name": "Alt", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "household_members", set: map[string]any{"member_id": memberErika, "household_id": householdOne, "created_at": tsMar, "updated_at": tsMar}},
		{table: "household_members", set: map[string]any{"member_id": memberMax, "household_id": householdOne, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_guardians", set: map[string]any{"id": uid(62), "member_id": memberTwin, "guardian_member_id": memberErika, "name": "Erika Musterfrau", "relation": "Mutter", "email": "erika@example.org", "phone": "+49 30 1234567", "created_at": tsMar, "updated_at": tsMar}},
		{table: "member_guardians", set: map[string]any{"id": uid(63), "member_id": memberMax, "name": "Alt", "updated_at": tsDel, "deleted_at": tsDel}},
	},
	9: {
		{table: "inventory_item_status", set: map[string]any{"item_id": itemBall, "condition": "damaged", "interval_months": 12, "next_due_date": dateOne, "created_at": tsMar, "updated_at": tsMar}},
		{table: "inventory_item_status", set: map[string]any{"item_id": itemOld, "condition": "retired", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "inventory_maintenance", set: map[string]any{"id": uid(34), "item_id": itemBall, "performed_on": tsMar, "performed_by": "Platzwart", "note": "Ventil", "cost_cents": 3599, "transaction_id": txExpense, "created_at": tsMar, "updated_at": tsMar}},
		{table: "inventory_maintenance", set: map[string]any{"id": uid(35), "item_id": itemOld, "performed_on": tsMar, "updated_at": tsDel, "deleted_at": tsDel}},
	},
	10: {
		{table: "events", set: map[string]any{"id": eventTraining, "title": "Training", "description": "Jugend", "location": "Halle", "category": "training", "starts_at": "2025-03-04T17:00:00.000Z", "ends_at": "2025-03-04T18:30:00.000Z", "all_day": 0, "time_zone": "Europe/Berlin", "recurrence": "weekly", "recurrence_until": "2025-12-31", "created_at": tsMar, "updated_at": tsMar}},
		{table: "events", set: map[string]any{"id": eventOld, "title": "Sommerfest", "starts_at": dateOne, "ends_at": dateOne, "all_day": 1, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "event_audiences", set: map[string]any{"event_id": eventTraining, "kind": "group", "target_id": groupYouth, "created_at": tsMar, "updated_at": tsMar}},
		{table: "event_audiences", set: map[string]any{"event_id": eventTraining, "kind": "section", "target_id": sectionOld, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "event_exceptions", set: map[string]any{"event_id": eventTraining, "occurrence_date": "2025-04-15", "created_at": tsMar, "updated_at": tsMar}},
		{table: "event_exceptions", set: map[string]any{"event_id": eventTraining, "occurrence_date": "2025-04-22", "updated_at": tsDel, "deleted_at": tsDel}},
	},
	11: {
		// The users table was rebuilt for this role; only now can it be stored.
		{table: "users", set: map[string]any{"id": userTrainer, "email": "trainer@example.org", "password": "$2a$10$synthetic", "app_role": "TRAINER", "created_at": tsMar, "updated_at": tsMar}},
	},
	12: {
		{table: "event_attendance", set: map[string]any{"event_id": eventTraining, "occurrence_date": "2025-03-04", "member_id": memberErika, "status": "present", "created_at": tsMar, "updated_at": tsMar}},
		{table: "event_attendance", set: map[string]any{"event_id": eventTraining, "occurrence_date": "2025-03-04", "member_id": memberTwin, "status": "excused", "updated_at": tsDel, "deleted_at": tsDel}},
	},
	13: {
		{table: "sepa_creditor", set: map[string]any{"id": "club", "name": "TSV Beispiel e.V.", "creditor_id": "DE98ZZZ09999999999", "iban": "DE02100100109307118603", "bic": "PBNKDEFF", "remittance_template": "Beitrag {year}", "created_at": tsMar, "updated_at": tsMar}},
		{table: "sepa_creditor", set: map[string]any{"id": uid(81), "name": "Alt", "creditor_id": "DE98ZZZ09999999999", "iban": "DE02100100109307118603", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_sepa_mandates", set: map[string]any{"member_id": memberErika, "mandate_reference": "M-0001", "created_at": tsMar, "updated_at": tsMar}},
		{table: "member_sepa_mandates", set: map[string]any{"member_id": memberMax, "mandate_reference": "M-0002", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "sepa_runs", set: map[string]any{"id": sepaRun, "collection_date": dateOne, "creditor_name": "TSV Beispiel e.V.", "creditor_id": "DE98ZZZ09999999999", "creditor_iban": "DE02100100109307118603", "creditor_bic": "PBNKDEFF", "paid_date": dateOne, "created_at": tsMar, "updated_at": tsMar}},
		{table: "sepa_runs", set: map[string]any{"id": uid(82), "collection_date": dateOne, "creditor_name": "Alt", "creditor_id": "DE98ZZZ09999999999", "creditor_iban": "DE02100100109307118603", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "sepa_run_items", set: map[string]any{"id": uid(83), "run_id": sepaRun, "fee_id": feeErika, "member_id": memberErika, "amount_cents": 12000, "sequence_type": "FRST", "mandate_reference": "M-0001", "mandate_date": "2020-01-01T00:00:00.000Z", "debtor_name": "Erika Musterfrau", "iban": "DE02120300000000202051", "bic": "BYLADEM1001", "remittance": "Beitrag 2025", "created_at": tsMar, "updated_at": tsMar}},
		{table: "sepa_run_items", set: map[string]any{"id": uid(84), "run_id": sepaRun, "fee_id": feeMax, "member_id": memberMax, "amount_cents": 6000, "sequence_type": "RCUR", "mandate_reference": "M-0002", "mandate_date": "2020-01-01T00:00:00.000Z", "debtor_name": "Max Mustermann", "iban": "DE02500105170137075030", "remittance": "Beitrag 2025", "updated_at": tsDel, "deleted_at": tsDel}},
	},
	14: {
		{table: "fee_models", set: map[string]any{"id": feeModelAdult, "name": "Erwachsene", "amount_cents": 12000, "interval": "yearly", "min_age": 18, "max_age": 99, "pro_rata": 1, "created_at": tsMar, "updated_at": tsMar}},
		{table: "fee_models", set: map[string]any{"id": feeModelOld, "name": "Alt", "amount_cents": 500, "interval": "monthly", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_fee_models", set: map[string]any{"member_id": memberErika, "fee_model_id": feeModelAdult, "created_at": tsMar, "updated_at": tsMar}},
		{table: "member_fee_models", set: map[string]any{"member_id": memberMax, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "fee_runs", set: map[string]any{"id": feeRun, "period_from": "2025-01-01", "period_to": "2025-12-31", "due_date": tsJan, "created_at": tsMar, "updated_at": tsMar}},
		{table: "fee_runs", set: map[string]any{"id": uid(93), "period_from": "2024-01-01", "period_to": "2024-12-31", "due_date": tsJan, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "fee_charges", set: map[string]any{"fee_id": feeErika, "run_id": feeRun, "member_id": memberErika, "fee_model_id": feeModelAdult, "period_start": "2025-01-01", "period_end": "2025-12-31", "created_at": tsMar, "updated_at": tsMar}},
		{table: "fee_charges", set: map[string]any{"fee_id": feeMax, "run_id": feeRun, "member_id": memberMax, "fee_model_id": feeModelOld, "period_start": "2025-01-01", "period_end": "2025-12-31", "updated_at": tsDel, "deleted_at": tsDel}},
	},
	15: {
		{table: "finance_transaction_bank", set: map[string]any{"transaction_id": txIncome, "counterparty_name": "Erika Musterfrau", "counterparty_iban": "DE02120300000000202051", "end_to_end_id": "E2E-1", "mandate_reference": "M-0001", "is_return": 1, "return_reason": "AC04", "dismissed_at": tsMar, "created_at": tsMar, "updated_at": tsMar}},
		{table: "finance_transaction_bank", set: map[string]any{"transaction_id": txExpense, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "member_fee_payments", set: map[string]any{"id": uid(44), "fee_id": feeErika, "transaction_id": txIncome, "amount_cents": 12000, "prior_paid_date": tsJan, "created_at": tsMar, "updated_at": tsMar}},
		{table: "member_fee_payments", set: map[string]any{"id": uid(45), "fee_id": feeMax, "transaction_id": txIncome, "amount_cents": -6000, "updated_at": tsDel, "deleted_at": tsDel}},
	},
	16: {
		{table: "donation_settings", set: map[string]any{"id": "club", "issuer_name": "TSV Beispiel e.V.", "issuer_address": "Musterstraße 1, 12345 Musterstadt", "tax_office": "Finanzamt Musterstadt", "tax_number": "12/345/67890", "exemption_kind": "notice", "exemption_date": tsJan, "assessment_period": "2023", "purposes": "Förderung des Sports", "fees_deductible": 1, "signatory": "Erika Musterfrau", "place": "Musterstadt", "created_at": tsMar, "updated_at": tsMar}},
		{table: "donation_settings", set: map[string]any{"id": uid(103), "issuer_name": "Alt", "issuer_address": "Alt", "tax_office": "Alt", "tax_number": "0", "exemption_kind": "assessment", "exemption_date": tsJan, "purposes": "Alt", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "donors", set: map[string]any{"id": donorOne, "name": "Firma Beispiel GmbH", "street": "Weg 2", "postal_code": "12345", "city": "Musterstadt", "notes": "Sponsor", "created_at": tsMar, "updated_at": tsMar}},
		{table: "donors", set: map[string]any{"id": uid(104), "name": "Alt", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "finance_transaction_donations", set: map[string]any{"transaction_id": txIncome, "member_id": memberErika, "expense_waiver": 1, "created_at": tsMar, "updated_at": tsMar}},
		{table: "finance_transaction_donations", set: map[string]any{"transaction_id": txExpense, "donor_id": donorOne, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "donation_receipts", set: map[string]any{"id": receiptOne, "number": "2025-001", "year": 2025, "sequence": 1, "kind": "single", "member_id": memberErika, "recipient_name": "Erika Musterfrau", "recipient_address": "Musterstraße 1, 12345 Musterstadt", "period_start": tsJan, "period_end": tsJan, "total_cents": 12000, "issue_date": tsMar, "issuer": "TSV Beispiel e.V.", "created_by": userTreasurer, "created_at": tsMar, "updated_at": tsMar}},
		{table: "donation_receipts", set: map[string]any{"id": receiptDuplicate, "number": "2025-001", "year": 2025, "sequence": 1, "kind": "collective", "donor_id": donorOne, "recipient_name": "Firma Beispiel GmbH", "recipient_address": "Weg 2", "period_start": tsJan, "period_end": tsMar, "total_cents": 12000, "issue_date": tsMar, "issuer": "TSV Beispiel e.V.", "duplicate_of": receiptOne, "voided_at": tsDel, "void_reason": "Fehler", "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "donation_receipt_items", set: map[string]any{"id": uid(105), "receipt_id": receiptOne, "item_date": tsJan, "kind": "donation", "amount_cents": 12000, "expense_waiver": 1, "transaction_id": txIncome, "created_at": tsMar, "updated_at": tsMar}},
		{table: "donation_receipt_items", set: map[string]any{"id": uid(106), "receipt_id": receiptDuplicate, "item_date": tsJan, "kind": "membership_fee", "amount_cents": 6000, "fee_id": feeMax, "updated_at": tsDel, "deleted_at": tsDel}},
	},
	17: {
		{table: "password_reset_tokens", set: map[string]any{"id": uid(9), "token_hash": strings.Repeat("ab", 32), "user_id": userTreasurer, "created_at": tsMar, "expires_at": dateOne}},
	},
	18: {
		{table: "refresh_tokens", set: map[string]any{"id": uid(110), "token_hash": strings.Repeat("cd", 32), "family_id": uid(111), "email": "kasse@example.org", "app_role": "TREASURER", "user_id": userTreasurer, "created_at": tsMar, "expires_at": dateOne, "replaced_at": tsMar}},
	},
	19: {
		{table: "finance_import_keys", set: map[string]any{"transaction_id": txIncome, "import_key": strings.Repeat("ef", 32), "created_at": tsMar}},
	},
	20: {
		{table: "sync_club", where: map[string]any{"id": 1}, set: map[string]any{"restore_blocked": "other_club"}},
		{table: "sync_restore_marks", set: map[string]any{"id": 1, "marks": `{"acl_version":1}`, "created_at": tsMar}},
	},
	21: {
		{table: "members", where: map[string]any{"id": memberErika}, set: map[string]any{"gender": "female"}},
		{table: "members", where: map[string]any{"id": memberMax}, set: map[string]any{"gender": "male"}},
	},
	22: {
		{table: "tasks", where: map[string]any{"id": uid(56)}, set: map[string]any{"linked_event_id": eventTraining}},
	},
	23: {
		{table: "group_qualification_rules", set: map[string]any{"id": uid(120), "group_id": groupYouth, "type_id": qualTrainer, "created_at": tsMar, "updated_at": tsMar}},
		{table: "group_qualification_rules", set: map[string]any{"id": uid(121), "group_id": groupOld, "type_id": qualClearance, "updated_at": tsDel, "deleted_at": tsDel}},
	},
	24: {
		{table: "events", set: map[string]any{"id": eventAssembly, "title": "Jahreshauptversammlung", "starts_at": dateOne, "ends_at": dateOne, "category": "assembly", "created_at": tsMar, "updated_at": tsMar}},
		{table: "assemblies", set: map[string]any{"event_id": eventAssembly, "notice_days": 21, "created_at": tsMar, "updated_at": tsMar}},
		{table: "assemblies", set: map[string]any{"event_id": eventOld, "notice_days": 14, "updated_at": tsDel, "deleted_at": tsDel}},
		{table: "assembly_agenda_items", set: map[string]any{"id": uid(130), "event_id": eventAssembly, "position": 1, "title": "Bericht des Vorstands", "description": "Rückblick auf das Jahr", "created_at": tsMar, "updated_at": tsMar}},
		{table: "assembly_agenda_items", set: map[string]any{"id": uid(131), "event_id": eventOld, "position": 2, "title": "Alt", "updated_at": tsDel, "deleted_at": tsDel}},
	},
	25: {
		{table: "assemblies", where: map[string]any{"event_id": eventAssembly}, set: map[string]any{"voting_min_age": 18}},
	},
	26: {
		{table: "assemblies", where: map[string]any{"event_id": eventAssembly}, set: map[string]any{"quorum_kind": "percent", "quorum_value": 10}},
	},
	27: {
		{table: "assembly_resolutions", set: map[string]any{"id": uid(140), "agenda_item_id": uid(130), "text": "Der Vorstand wird entlastet.", "votes_yes": 42, "votes_no": 3, "votes_abstain": 5, "outcome": "adopted", "created_at": tsMar, "updated_at": tsMar}},
		{table: "assembly_resolutions", set: map[string]any{"id": uid(141), "agenda_item_id": uid(131), "text": "Alt", "votes_yes": 1, "votes_no": 2, "votes_abstain": 0, "outcome": "rejected", "updated_at": tsDel, "deleted_at": tsDel}},
	},
	28: {
		{table: "sync_field_clock", set: map[string]any{"tbl": "members", "pk": `{"id":"` + memberMax + `"}`, "col": "*", "hlc": "0194a1b2c3d4-0003", "device_id": uid(203), "clock_epoch": 2, "purged": 1}},
		{table: "sync_field_clock", set: map[string]any{"tbl": "members", "pk": `{"id":"` + memberMax + `"}`, "col": "first_name", "hlc": "0194a1b2c3d4-0003", "device_id": uid(203), "clock_epoch": 2, "purged": 1}},
	},
	29: {
		{table: "sync_purge_list", set: map[string]any{"id": 1, "source": "op", "tbl": "members", "pk": `{"id":"` + memberMax + `"}`, "scope": "members.core", "author": uid(203), "hlc": "0194a1b2c3d4-0003", "row_known": 1, "members": `[{"id":"` + memberMax + `","known":true}]`, "suspicious": 0, "recorded_at": tsMar}},
	},
	30: {
		{table: "sync_purge_list", set: map[string]any{"id": 2, "source": "snapshot", "tbl": "member_bank_details", "pk": `{"member_id":"` + memberErika + `"}`, "scope": "members.bank", "author": uid(203), "hlc": "0194a1b2c3d4-0004", "purge_device": uid(204), "row_known": 1, "members": `[{"id":"` + memberErika + `","known":true}]`, "suspicious": 1, "recorded_at": tsMar}},
	},
	31: {
		{table: "sync_purge_list", set: map[string]any{"id": 3, "source": "snapshot", "tbl": "members", "pk": `{"id":"` + memberTwin + `"}`, "scope": "members.core", "author": uid(203), "hlc": "0194a1b2c3d4-0005", "purge_device": uid(204), "row_known": 1, "members": `[{"id":"` + memberTwin + `","known":true}]`, "suspicious": 1, "not_received": 1, "clock_vs_verified": "newer", "recorded_at": tsMar}},
		{table: "sync_rebuild_marks", set: map[string]any{"scope": "members.core", "verified_epoch": 2, "verified_hlc": "0194a1b2c3d4-0004", "marks": `[{"t":"members","pk":"{\"id\":\"` + memberMax + `\"}","e":2,"h":"0194a1b2c3d4-0003","d":"` + uid(203) + `"}]`, "recorded_at": tsMar}},
	},
	32: {
		{table: "sync_club", where: map[string]any{"id": 1}, set: map[string]any{"join_request_hash": []byte(strings.Repeat("h", 32))}},
	},
	33: {
		{table: "sync_club", where: map[string]any{"id": 1}, set: map[string]any{
			"join_active_seen_at": tsMar, "checkpoint_path": "checkpoints/" + uid(205) + "/0123456789abcdef0123456789abcdef.ckp",
			"checkpoint_file_hash": []byte(strings.Repeat("c", 32)), "checkpoint_plaintext": []byte("OCK1 synthetic"),
			"checkpoint_receipt": "0731", "checkpoint_fixed_at": tsMar, "checkpoint_reread_path": "checkpoints/" + uid(205) + "/0123456789abcdef0123456789abcdef.ckp",
			"checkpoint_reread_count": 2, "checkpoint_reread_at": tsMar, "join_failed": "several_files",
		}},
	},
	34: {
		{table: "sync_club", where: map[string]any{"id": 1}, set: map[string]any{
			"checkpoint_code_attempts": 1, "checkpoint_code_ok_at": tsMar, "checkpoint_pinned_at": tsMar,
			"checkpoint_body": []byte(`{"type":"ocm.checkpoint"}`), "checkpoint_author": uid(206), "checkpoint_required": 1,
		}},
	},
	35: {
		{table: "sync_club", where: map[string]any{"id": 1}, set: map[string]any{
			"checkpoint_done": []byte("OCD1 synthetic"), "checkpoint_done_at": tsMar, "checkpoint_deleted_at": tsMar,
		}},
	},
	36: {
		{table: "sync_rebuild_pending", set: map[string]any{
			"scope": "members.core", "device_id": uid(204), "cause_scope": "members.core", "cutoff_seq": 2,
			"cutoff_hash": "sha256:" + strings.Repeat("ab", 32), "reason": "rebuild_behind", "security_warning": 1,
			"since": tsMar, "updated_at": tsMar,
		}},
	},
	37: {
		{table: "sync_checkpoint_floors", set: map[string]any{
			"scope": "members.core", "device_id": uid(204), "seq": 3,
			"hash": "sha256:" + strings.Repeat("cd", 32), "base_seq": 4, "reached_at": tsMar,
		}},
		{table: "sync_checkpoint_floors", set: map[string]any{
			"scope": "finance", "device_id": uid(204), "seq": 2,
			"hash": "sha256:" + strings.Repeat("ef", 32), "base_seq": 5, "fork_seen_at": tsMar,
		}},
	},
	38: {
		{table: "sync_checkpoint_floors", set: map[string]any{
			"scope": "inventory", "device_id": uid(204), "seq": 4,
			"hash": "sha256:" + strings.Repeat("aa", 32), "base_seq": 3,
			"base_fork_seq": 4, "base_fork_author": uid(206),
		}},
	},
	39: {
		{table: "sync_invites", where: map[string]any{"invite_id": uid(202)}, set: map[string]any{"version": 2, "challenge_issued": 1, "contested": 1, "withdrawn": 1}},
		{table: "sync_club", where: map[string]any{"id": 1}, set: map[string]any{"join_nonce": []byte("nonce"), "join_challenge": []byte(`{"type":"ocm.join.challenge"}`), "join_reveal_written": 1, "join_discarded": 1}},
		{table: "sync_join_pins", set: map[string]any{"invite_id": uid(204), "device_id": uid(203), "request": []byte(`{"type":"ocm.join.v2"}`), "request_hash": []byte("request-hash"), "challenge": []byte("n_A"), "reveal": []byte("n_N"), "wrong_codes": 1, "failed": "bad_reveal", "created_at": tsMar}},
	},
	40: {
		{table: "print_template", set: map[string]any{"id": 1, "club_name": "TV Musterstadt e.V.", "accent_color": "#1a2b3c", "font": "times", "footer": "VR 1234", "page_numbers": 1, "logo_png": []byte("\x89PNG synthetic"), "logo_width": 10, "logo_height": 5, "updated_at": tsMar}},
	},
	41: {
		{table: "tasks", where: map[string]any{"id": uid(56)}, set: map[string]any{"linked_inventory_id": itemBall}},
	},
	42: {
		{table: "assembly_resolutions", where: map[string]any{"id": uid(140)}, set: map[string]any{"election_role_id": roleBoard, "election_member_id": memberErika}},
	},
	43: {
		{table: "sync_issued_checkpoints", set: map[string]any{"device_id": uid(205), "checkpoint_id": "00112233445566778899aabbccddeeff", "invite_id": uid(202), "request_hash": []byte("request-hash"), "planned_at": tsMar, "acl_version": 2, "acl_hash": "sha256:synthetic", "ciphertext": []byte("age"), "code": "07314402", "written_at": tsMar, "uploaded_at": tsMar, "receipt_mismatches": 1, "released_at": tsMar, "closed_at": tsMar}},
	},
	44: {
		{table: "sync_acl_branches", set: map[string]any{"hash": "aclhash2", "version": 2, "body": []byte(`{"v":2}`), "sig": []byte("aclsig2"), "seen_at": tsMar, "left_at": tsMar}},
		{table: "sync_key_files", set: map[string]any{"scope": "members.bank", "epoch": 2, "recipient": "root", "wrapped": []byte("key-file")}},
	},
	45: {
		{table: "sync_acl_branches", where: map[string]any{"hash": "aclhash2"}, set: map[string]any{"recheck": "done"}},
		{table: "sync_rebuild_pending", where: map[string]any{"scope": "members.core"}, set: map[string]any{"acl_branch": 1}},
		{table: "sync_streams", where: map[string]any{"scope": "members.core"}, set: map[string]any{"own_checked": 0}}, // migration 53 resets a 1, see TestOwnSettledMigration
	},
	46: {
		{table: "sync_void_runs", set: map[string]any{"device_id": uid(205), "scope": "members.core", "first_seq": 2, "last_seq": 4, "prev_hash": "sha256:one", "last_hash": "sha256:four", "causes": `[{"reason":"no_write","acl":2,"epoch":1}]`, "chain_broken": 0, "warning": 1}},
	},
	47: {
		{table: "sync_own_snapshots", set: map[string]any{"path": "snapshots/members.core/2.snap", "scope": "members.core", "hash": "sha256:own", "assumed": `{"dev":3}`}},
		{table: "sync_scopes", where: map[string]any{"scope": "members.core"}, set: map[string]any{"accepted": "own", "assumed": `{"dev":3}`}},
	},
	48: {
		{table: "sync_scopes", where: map[string]any{"scope": "members.core"}, set: map[string]any{"unread": 1}},
		{table: "sync_streams", where: map[string]any{"scope": "members.core"}, set: map[string]any{"signed_fault": 1}},
	},
	49: {
		{table: "sync_key_files", set: map[string]any{"scope": "finance", "epoch": 3, "recipient": "root", "wrapped": []byte("key-file"), "base": "sha256:base"}},
	},
	50: {
		{table: "sync_unfinished_clubs", set: map[string]any{"club_id": "club-unfinished", "folder": "/shared/Open ClubManager – TSV"}},
	},
	51: {
		{table: "sync_key_recipients", set: map[string]any{"scope": "finance", "key_check": "sha256:check", "recipient": "dev-b", "found": 1}},
	},
	52: {
		{table: "sync_streams", where: map[string]any{"scope": "members.core"}, set: map[string]any{"snapshot_owed": 1}},
	},
	53: {
		{table: "sync_streams", where: map[string]any{"scope": "members.core"}, set: map[string]any{"own_checked": 1, "settled_seq": 7}},
	},
	54: {
		{table: "sync_rebuild_pending", where: map[string]any{"scope": "members.core"}, set: map[string]any{"unchecked": 1}},
	},
	55: {
		{table: "sync_undone_purges", set: map[string]any{"tbl": "members", "pk": `{"id":"m"}`, "scope": "members.core", "own": 1, "noted_at": tsMar}},
	},
	56: {
		{table: "sync_outbox", where: map[string]any{"scope": "members.core"}, set: map[string]any{"taken_back": 1, "taken_from": 4}},
	},
	57: {
		{table: "sync_outbox", where: map[string]any{"scope": "members.core"}, set: map[string]any{"purge_acl": "sha256:acl", "purge_left": "{}"}},
	},
	58: {
		{table: "sync_spare_keys", set: map[string]any{"scope": "members.core", "epoch": 2, "wrapped": []byte("wrapped"), "draft": 1}},
	},
	59: {
		{table: "sync_key_files", set: map[string]any{"scope": "finance", "epoch": 4, "recipient": "root", "wrapped": []byte("key-file"), "base": "sha256:base", "base_acl_version": 4, "base_acl_hash": "sha256:acl"}},
	},
	60: {
		{table: "sync_undone_purges", set: map[string]any{"tbl": "members", "pk": `{"id":"m"}`, "hlc": "0194a1b2c3d4-0003", "scope": "members.core", "own": 1, "noted_at": tsMar}},
	},
	61: {
		{table: "sync_undone_purges", where: map[string]any{"hlc": "0194a1b2c3d4-0003"}, set: map[string]any{"sent": 0}},
		{table: "sync_erased_changes", set: map[string]any{"tbl": "members", "pk": `{"id":"m"}`, "purge_hlc": "0194a1b2c3d4-0003", "hlc": "0194a1b2c3d4-0001"}},
	},
	62: {
		{table: "sync_history", where: map[string]any{"id": 1}, set: map[string]any{"read_early": 1}},
	},
	63: {
		{table: "sync_history", where: map[string]any{"id": 1}, set: map[string]any{"purge_left": "{}"}},
	},
	64: {
		{table: "sync_base_invalid", set: map[string]any{"scope": "members.core", "base_hash": "sha256:base", "device_id": uid(205), "seq": 2}},
	},
	65: {
		{table: "sync_scopes", where: map[string]any{"scope": "members.core"}, set: map[string]any{"base_due": 1}},
	},
	66: {
		{table: "sync_streams", where: map[string]any{"scope": "members.core"}, set: map[string]any{"snapshot_floor": "0194a1b2c3d4-0005"}},
	},
	67: {
		{table: "sync_scopes", where: map[string]any{"scope": "members.core"}, set: map[string]any{"rests_acl": 2}},
		{table: "sync_own_snapshots", where: map[string]any{"scope": "members.core"}, set: map[string]any{"rests_acl": 2}},
	},
	68: {
		{table: "sync_scope_marks", set: map[string]any{"scope": "inventory", "mark": "other_base", "floors_reached": 1}},
		{table: "sync_pinned_types", set: map[string]any{"scope": "inventory", "hash": "sha256:pinned", "type": "ordinary"}},
	},
	69: {
		{table: "sync_start_floors", set: map[string]any{"scope": "inventory", "device_id": "other", "author": "admin", "seq": 4, "hash": "sha256:floor"}},
	},
	70: {
		{table: "sync_snapshot_verdicts", set: map[string]any{"hash": "sha256:snap", "acl_head": "sha256:acl", "scope": "inventory", "path": "snapshots/inventory/1/a.snap",
			"verdict": "lacking", "gap": 1, "segments": `[{"d":"other","s":2,"h":"sha256:seg"}]`}},
	},
	71: {
		{table: "sync_scopes", where: map[string]any{"scope": "members.core"}, set: map[string]any{"filled_acl": "sha256:acl", "fill_gap": 1}},
	},
	72: {
		{table: "sync_base_invalid", set: map[string]any{"scope": "members.core", "base_hash": "sha256:base", "device_id": uid(205), "seq": 2, "acl_head": "sha256:acl"}},
	},
	73: {
		{table: "sync_scopes", where: map[string]any{"scope": "members.core"}, set: map[string]any{"oversize_at": tsMar, "oversize_segments": 7, "oversize_purges": 1}},
	},
}

// upgradeDroppedTables lists, by version, tables whose rows a migration drops
// on purpose. Only add a table here when its old rows cannot hold user data.
var upgradeDroppedTables = map[int64][]string{
	// Password reset tokens were never written before; the table was
	// recreated to store token hashes (#184).
	17: {"password_reset_tokens"},
	// Refresh tokens were never written before; the table was recreated
	// keyed by e-mail with token hashes.
	18: {"refresh_tokens"},
}

func TestUpgradeKeepsDataOfEverySchemaVersion(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "club.db")+"?_pragma=foreign_keys(1)&_pragma=trusted_schema(0)")
	if err != nil {
		t.Fatal(err)
	}
	// One connection, as in Open: migration 11 relies on its PRAGMAs applying
	// to its own statements.
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })

	migrations, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if problems := seedCoverageProblems(provider.ListSources(), upgradeSeeds, upgradeDroppedTables); len(problems) > 0 {
		t.Fatal(strings.Join(problems, "\n"))
	}

	kept := dbSnapshot{}
	before := dbSnapshot{}
	steps := 0
	for {
		res, err := provider.UpByOne(ctx)
		if errors.Is(err, goose.ErrNoNextVersion) {
			break
		}
		if err != nil {
			t.Fatalf("migrate from %d rows of data: %v", before.rowCount(), err)
		}
		v := res.Source.Version
		steps++
		label := fmt.Sprintf("migration %s", filepath.Base(res.Source.Path))
		dropped := upgradeDroppedTables[v]
		for _, p := range lostData(t, conn, before, dropped) {
			t.Errorf("%s: %s", label, p)
		}
		for _, table := range dropped {
			delete(kept, table)
		}

		for _, row := range upgradeSeeds[v] {
			if err := writeSeedRow(conn, row); err != nil {
				t.Fatalf("seed rows of %s, table %s: %v", label, row.table, err)
			}
		}
		before = takeSnapshot(t, conn)
		for _, p := range unseeded(before) {
			t.Errorf("after %s: %s", label, p)
		}
		kept.merge(before)
	}
	if steps != len(provider.ListSources()) {
		t.Fatalf("applied %d migrations, want %d", steps, len(provider.ListSources()))
	}

	for _, p := range lostData(t, conn, kept, nil) {
		t.Errorf("after the last migration: %s", p)
	}
	rows, err := conn.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		var table string
		var rowid sql.NullInt64
		var parent string
		var fk int
		_ = rows.Scan(&table, &rowid, &parent, &fk)
		t.Errorf("broken foreign key after the last migration: %s row %v references %s", table, rowid, parent)
	}
}

// seedCoverageProblems reports migrations without seed rows and seed or
// dropped-table entries for versions that do not exist.
func seedCoverageProblems(sources []*goose.Source, seeds map[int64][]seedRow, dropped map[int64][]string) []string {
	var problems []string
	versions := map[int64]bool{}
	for _, s := range sources {
		versions[s.Version] = true
		if len(seeds[s.Version]) == 0 {
			problems = append(problems, fmt.Sprintf(
				"migration %s has no test data: add rows for the tables and columns it creates to upgradeSeeds[%d] in upgrade_test.go",
				filepath.Base(s.Path), s.Version))
		}
	}
	for _, v := range slices.Sorted(maps.Keys(seeds)) {
		if !versions[v] {
			problems = append(problems, fmt.Sprintf("upgradeSeeds[%d] has no migration", v))
		}
	}
	for _, v := range slices.Sorted(maps.Keys(dropped)) {
		if !versions[v] {
			problems = append(problems, fmt.Sprintf("upgradeDroppedTables[%d] has no migration", v))
		}
	}
	return problems
}

func writeSeedRow(conn *sql.DB, row seedRow) error {
	cols := sortedKeys(row.set)
	args := make([]any, 0, len(row.set)+len(row.where))
	for _, c := range cols {
		args = append(args, row.set[c])
	}
	if row.where == nil {
		q := fmt.Sprintf(`INSERT INTO %q (%s) VALUES (%s)`, row.table,
			quoteIdents(cols), strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", "))
		_, err := conn.Exec(q, args...)
		return err
	}
	assign := make([]string, len(cols))
	for i, c := range cols {
		assign[i] = fmt.Sprintf("%q = ?", c)
	}
	whereCols := sortedKeys(row.where)
	cond := make([]string, len(whereCols))
	for i, c := range whereCols {
		cond[i] = fmt.Sprintf("%q = ?", c)
		args = append(args, row.where[c])
	}
	res, err := conn.Exec(fmt.Sprintf(`UPDATE %q SET %s WHERE %s`, row.table,
		strings.Join(assign, ", "), strings.Join(cond, " AND ")), args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return fmt.Errorf("update matched no row (%v)", err)
	}
	return nil
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func quoteIdents(cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = fmt.Sprintf("%q", c)
	}
	return strings.Join(q, ", ")
}

// tableSnapshot holds the rows of one table, keyed by their primary key.
type tableSnapshot struct {
	pk   []string
	cols []string
	rows map[string]map[string]any
}

// dbSnapshot holds the rows of every table except goose's version table.
type dbSnapshot map[string]*tableSnapshot

func (s dbSnapshot) rowCount() int {
	n := 0
	for _, ts := range s {
		n += len(ts.rows)
	}
	return n
}

// merge adds the rows of other, replacing rows with the same key.
func (s dbSnapshot) merge(other dbSnapshot) {
	for table, ots := range other {
		ts, ok := s[table]
		if !ok {
			ts = &tableSnapshot{rows: map[string]map[string]any{}}
			s[table] = ts
		}
		if len(ts.rows) > 0 && !slices.Equal(ts.pk, ots.pk) {
			ts.rekey(ots)
		}
		ts.pk, ts.cols = ots.pk, ots.cols
		for k, r := range ots.rows {
			ts.rows[k] = r
		}
	}
}

// rekey gives the rows of ts the keys they have in now, after a migration changed
// the primary key. One that is not there keeps its old key, so that it is reported as
// lost.
func (ts *tableSnapshot) rekey(now *tableSnapshot) {
	same := func(a, b map[string]any) bool {
		return !slices.ContainsFunc(ts.pk, func(c string) bool { return valueString(a[c]) != valueString(b[c]) })
	}
	rows := map[string]map[string]any{}
	for old, r := range ts.rows {
		key := old
		for k, n := range now.rows {
			if same(r, n) {
				key = k
				break
			}
		}
		rows[key] = r
	}
	ts.rows = rows
}

func rowKey(t *testing.T, table string, pk []string, row map[string]any) string {
	t.Helper()
	vals := make([]string, len(pk))
	for i, c := range pk {
		v, ok := row[c]
		if !ok {
			t.Fatalf("table %s: primary key column %s is gone, rows cannot be matched", table, c)
		}
		vals[i] = valueString(v)
	}
	b, _ := json.Marshal(vals)
	return string(b)
}

func valueString(v any) string {
	if b, ok := v.([]byte); ok {
		return "blob:" + hex.EncodeToString(b)
	}
	return fmt.Sprintf("%T:%v", v, v)
}

func takeSnapshot(t *testing.T, conn *sql.DB) dbSnapshot {
	t.Helper()
	tableRows, err := conn.Query(`SELECT name FROM sqlite_master WHERE type = 'table'
		AND name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for tableRows.Next() {
		var name string
		if err := tableRows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	tableRows.Close()

	snap := dbSnapshot{}
	for _, table := range tables {
		ts := &tableSnapshot{pk: primaryKey(t, conn, table), rows: map[string]map[string]any{}}
		if len(ts.pk) == 0 {
			t.Fatalf("table %s has no primary key; the upgrade test cannot match its rows", table)
		}
		rows, err := conn.Query(fmt.Sprintf(`SELECT * FROM %q`, table))
		if err != nil {
			t.Fatal(err)
		}
		ts.cols, err = rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			vals := make([]any, len(ts.cols))
			ptrs := make([]any, len(ts.cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			row := make(map[string]any, len(ts.cols))
			for i, c := range ts.cols {
				row[c] = vals[i]
			}
			ts.rows[rowKey(t, table, ts.pk, row)] = row
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		snap[table] = ts
	}
	return snap
}

// lostData reports every row of want that is no longer in the database or has
// a different value in a column that still exists. Tables in dropped are
// skipped.
func lostData(t *testing.T, conn *sql.DB, want dbSnapshot, dropped []string) []string {
	t.Helper()
	var problems []string
	got := takeSnapshot(t, conn)
	for _, table := range sortedTables(want) {
		wts := want[table]
		if slices.Contains(dropped, table) || len(wts.rows) == 0 {
			continue
		}
		gts, ok := got[table]
		if !ok {
			problems = append(problems, fmt.Sprintf("table %s with %d rows is gone", table, len(wts.rows)))
			continue
		}
		// Match by the old primary key, in case the migration changed it.
		index := make(map[string]map[string]any, len(gts.rows))
		for _, r := range gts.rows {
			index[rowKey(t, table, wts.pk, r)] = r
		}
		missing := 0
		for _, key := range slices.Sorted(maps.Keys(wts.rows)) {
			wr := wts.rows[key]
			gr, ok := index[key]
			if !ok {
				missing++
				problems = append(problems, fmt.Sprintf("table %s lost row %s", table, key))
				continue
			}
			for _, c := range wts.cols {
				gv, still := gr[c]
				if !still {
					continue
				}
				if valueString(gv) != valueString(wr[c]) {
					problems = append(problems, fmt.Sprintf("table %s row %s column %s = %s, want %s",
						table, key, c, valueString(gv), valueString(wr[c])))
				}
			}
		}
		if missing > 0 {
			problems = append(problems, fmt.Sprintf("table %s holds %d of %d rows", table, len(wts.rows)-missing, len(wts.rows)))
		}
	}
	return problems
}

// unseeded reports tables without rows and columns that are NULL in every
// row, so that new tables and columns cannot stay out of the test.
func unseeded(snap dbSnapshot) []string {
	var problems []string
	for _, table := range sortedTables(snap) {
		ts := snap[table]
		if len(ts.rows) == 0 {
			problems = append(problems, fmt.Sprintf("table %s has no rows; add some to upgradeSeeds in upgrade_test.go", table))
			continue
		}
		for _, c := range ts.cols {
			set := false
			for _, r := range ts.rows {
				if r[c] != nil {
					set = true
					break
				}
			}
			if !set {
				problems = append(problems, fmt.Sprintf("column %s.%s is NULL in every row; set it in upgradeSeeds in upgrade_test.go", table, c))
			}
		}
	}
	return problems
}

// The checks of the upgrade test must catch what they are there for.
func TestUpgradeChecksReportProblems(t *testing.T) {
	contains := func(problems []string, want string) bool {
		return slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, want) })
	}

	t.Run("migration without seed rows", func(t *testing.T) {
		migrations, _ := fs.Sub(embedMigrations, "migrations")
		provider, err := goose.NewProvider(goose.DialectSQLite3, openTempConn(t), migrations)
		if err != nil {
			t.Fatal(err)
		}
		seeds := maps.Clone(upgradeSeeds)
		delete(seeds, 20)
		seeds[9999] = []seedRow{{table: "members"}}
		problems := seedCoverageProblems(provider.ListSources(), seeds, map[int64][]string{9998: {"x"}})
		for _, want := range []string{
			"migration 00020_sync_restore_state.sql has no test data",
			"upgradeSeeds[9999] has no migration",
			"upgradeDroppedTables[9998] has no migration",
		} {
			if !contains(problems, want) {
				t.Errorf("problems %q do not report %q", problems, want)
			}
		}
		if p := seedCoverageProblems(provider.ListSources(), upgradeSeeds, upgradeDroppedTables); len(p) != 0 {
			t.Errorf("complete seeds reported: %q", p)
		}
	})

	t.Run("lost rows, changed values and dropped tables", func(t *testing.T) {
		conn, _ := openTemp(t)
		for _, q := range []string{
			`INSERT INTO members (id, number, first_name, last_name) VALUES ('m1', 1, 'Erika', 'Musterfrau'), ('m2', 2, 'Max', 'Mustermann')`,
			`INSERT INTO roles (id, name) VALUES ('r1', 'Vorstand')`,
			`INSERT INTO groups (id, name) VALUES ('g1', 'Jugend')`,
			`INSERT INTO sections (id, name, created_at) VALUES ('s1', 'Fußball', '2025-01-01T00:00:00.000Z')`,
		} {
			if _, err := conn.Exec(q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		before := takeSnapshot(t, conn)
		for _, q := range []string{
			`DELETE FROM members WHERE id = 'm2'`,
			`UPDATE roles SET name = 'Präsidium' WHERE id = 'r1'`,
			`DROP TABLE member_groups`,
			`DROP TABLE groups`,
			// A column a migration removes on purpose is not compared.
			`ALTER TABLE sections DROP COLUMN created_at`,
		} {
			if _, err := conn.Exec(q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		problems := lostData(t, conn, before, nil)
		for _, want := range []string{
			`table members lost row ["string:m2"]`,
			"table members holds 1 of 2 rows",
			"table roles row [\"string:r1\"] column name = string:Präsidium, want string:Vorstand",
			"table groups with 1 rows is gone",
		} {
			if !contains(problems, want) {
				t.Errorf("problems %q do not report %q", problems, want)
			}
		}
		if contains(problems, "sections") {
			t.Errorf("removed column reported: %q", problems)
		}
		if contains(lostData(t, conn, before, []string{"groups"}), "groups") {
			t.Error("table dropped on purpose reported")
		}
	})

	t.Run("tables and columns without data", func(t *testing.T) {
		conn, _ := openTemp(t)
		if _, err := conn.Exec(`INSERT INTO roles (id, name) VALUES ('r1', 'Vorstand')`); err != nil {
			t.Fatal(err)
		}
		problems := unseeded(takeSnapshot(t, conn))
		for _, want := range []string{"table members has no rows", "column roles.deleted_at is NULL in every row"} {
			if !contains(problems, want) {
				t.Errorf("problems %q do not report %q", problems, want)
			}
		}
		if contains(problems, "column roles.name") {
			t.Errorf("filled column reported: %q", problems)
		}
	})
}

// openTempConn opens an empty database without migrations.
func openTempConn(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func sortedTables(s dbSnapshot) []string {
	names := make([]string, 0, len(s))
	for n := range s {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}
