package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// ErrMemberInOtherHousehold is returned when a member that already belongs to
// another household is added to a household.
var ErrMemberInOtherHousehold = errors.New("member belongs to another household")

// ErrHouseholdChanged is returned when a household no longer has the state an
// update was made for. Nothing is written then.
var ErrHouseholdChanged = errors.New("household was changed in the meantime")

// IBANReplacementError is returned when a save would replace the IBAN of other
// members of a household with another one, and not all of them are confirmed.
// Nothing is written then. Only somebody with the right to bank details may
// learn who they are.
type IBANReplacementError struct {
	// Members are all members whose IBAN would be replaced, also the confirmed
	// ones, ordered by name.
	Members []MemberRef
}

func (e *IBANReplacementError) Error() string {
	return fmt.Sprintf("the IBANs of %d other members would be replaced", len(e.Members))
}

// Household is a family whose members share a main payer and, optionally,
// the address and bank details.
type Household struct {
	ID           string
	Name         string
	Payer        *MemberRef
	ShareAddress bool
	ShareBank    bool
	Members      []HouseholdMember
	// The payer as stored, for VersionToken: Payer is nil when the stored one is
	// not a live member of the household.
	storedPayer sql.NullString
}

// VersionToken identifies the state of the household. It changes when anything
// an update of the household writes changes, and only then: not with the names
// or data of its members. It does not depend on bank details.
func (h Household) VersionToken() string {
	v := newVersionHash()
	v.add("household")
	v.add(h.ID)
	v.add(h.Name)
	v.values(h.storedPayer)
	v.add(strconv.FormatBool(h.ShareAddress))
	v.add(strconv.FormatBool(h.ShareBank))
	v.ids(h.memberIDs())
	return v.token()
}

func (h Household) memberIDs() []string {
	ids := make([]string, len(h.Members))
	for i, m := range h.Members {
		ids[i] = m.ID
	}
	return ids
}

// HouseholdMember is a member of a household.
type HouseholdMember struct {
	MemberRef
	Birthday *time.Time
	ExitDate *time.Time
}

// HouseholdInput is the writable part of a household.
type HouseholdInput struct {
	Name         string
	PayerID      *string
	ShareAddress bool
	ShareBank    bool
	MemberIDs    []string
	// Expected is the VersionToken of the state an update was made for. Creating
	// a household ignores it.
	Expected string
	// ConfirmedIBANs lists the members whose own IBAN the save may replace with
	// the one of the payer (IBANReplacementError).
	ConfirmedIBANs []string
}

// Active reports whether the member has not left the club as of now.
func (m HouseholdMember) Active(now time.Time) bool {
	return m.ExitDate == nil || dateOnly(*m.ExitDate).After(dateOnly(now))
}

// PayerMissing reports whether active members remain without an active main
// payer, e.g. after the payer left the club.
func (h Household) PayerMissing(now time.Time) bool {
	payerActive, others := false, 0
	for _, m := range h.Members {
		if !m.Active(now) {
			continue
		}
		if h.Payer != nil && m.ID == h.Payer.ID {
			payerActive = true
		} else {
			others++
		}
	}
	return !payerActive && others > 0
}

// ListHouseholds returns all live households ordered by name.
func (s *Store) ListHouseholds(ctx context.Context) ([]Household, error) {
	return queryHouseholds(ctx, s.db, "")
}

// GetHousehold returns a live household.
func (s *Store) GetHousehold(ctx context.Context, id string) (Household, error) {
	return loadHousehold(ctx, s.db, id)
}

// loadHousehold returns ErrNotFound when the household is not live.
func loadHousehold(ctx context.Context, q queryer, id string) (Household, error) {
	list, err := queryHouseholds(ctx, q, id)
	if err != nil {
		return Household{}, err
	}
	if len(list) == 0 {
		return Household{}, ErrNotFound
	}
	return list[0], nil
}

// queryHouseholds returns the live household id, or all of them without id.
func queryHouseholds(ctx context.Context, q queryer, id string) ([]Household, error) {
	query := `SELECT h.id, h.name, h.payer_member_id, h.share_address, h.share_bank FROM households h WHERE h.deleted_at IS NULL`
	var args []any
	if id != "" {
		query += ` AND h.id = ?`
		args = append(args, id)
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY h.name, h.id`, args...)
	if err != nil {
		return nil, err
	}
	result := []Household{}
	index := map[string]int{}
	for rows.Next() {
		var h Household
		var addr, bank int
		if err := rows.Scan(&h.ID, &h.Name, &h.storedPayer, &addr, &bank); err != nil {
			rows.Close()
			return nil, err
		}
		h.ShareAddress, h.ShareBank, h.Members = addr != 0, bank != 0, []HouseholdMember{}
		index[h.ID] = len(result)
		result = append(result, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(result) == 0 {
		return result, err
	}

	query = `SELECT hm.household_id, m.id, m.number, m.first_name, m.last_name, m.birthday, m.exit_date
		FROM household_members hm
		JOIN members m ON m.id = hm.member_id AND m.deleted_at IS NULL
		JOIN households h ON h.id = hm.household_id AND h.deleted_at IS NULL
		WHERE hm.deleted_at IS NULL`
	if id != "" {
		query += ` AND hm.household_id = ?`
	}
	rows, err = q.QueryContext(ctx, query+` ORDER BY m.last_name, m.first_name, m.number`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hid string
		var m HouseholdMember
		var birthday, exit sql.NullString
		if err := rows.Scan(&hid, &m.ID, &m.Number, &m.FirstName, &m.LastName, &birthday, &exit); err != nil {
			return nil, err
		}
		m.Birthday, m.ExitDate = nullTime(birthday), nullTime(exit)
		i, ok := index[hid]
		if !ok {
			continue // created since the first query
		}
		h := &result[i]
		h.Members = append(h.Members, m)
		if h.storedPayer.Valid && h.storedPayer.String == m.ID {
			ref := m.MemberRef
			h.Payer = &ref
		}
	}
	return result, rows.Err()
}

// CreateHousehold inserts a household with its members. With ShareBank the
// members take over the bank details of the payer; if readOnly lists
// members.bank, that fails with ErrReadOnlyScope and nothing is written. When
// that would replace another IBAN that in.ConfirmedIBANs does not allow to
// replace, it fails with an *IBANReplacementError. That comes last, so nobody
// is asked about a save that cannot succeed.
func (s *Store) CreateHousehold(ctx context.Context, in HouseholdInput, readOnly ...db.Scope) (Household, error) {
	id := db.NewID()
	takers := bankTakers(Household{}, in)
	if takers != nil && slices.Contains(readOnly, db.ScopeMembersBank) {
		return Household{}, ErrReadOnlyScope
	}
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := w.insert("households", householdColumns(in, row{"id": id, "created_at": db.Now()})); err != nil {
			return err
		}
		return writeHouseholdMembers(w, id, in, takers)
	})
	if err != nil {
		return Household{}, err
	}
	return s.GetHousehold(ctx, id)
}

// UpdateHousehold replaces the fields and members of a live household. It fails
// with ErrHouseholdChanged when the household is no longer in the state
// in.Expected: what somebody else changed since would be taken back, and
// bankTakers would take the difference for a change made on purpose.
//
// It copies bank details only as far as bankTakers says so, and refuses that
// like CreateHousehold, with ErrReadOnlyScope or an *IBANReplacementError.
func (s *Store) UpdateHousehold(ctx context.Context, id string, in HouseholdInput, readOnly ...db.Scope) (Household, error) {
	err := s.inWriteTx(ctx, func(w *writer) error {
		stored, err := loadHousehold(ctx, w.Tx, id)
		if err != nil {
			return err
		}
		if in.Expected != stored.VersionToken() {
			return ErrHouseholdChanged
		}
		takers := bankTakers(stored, in)
		if takers != nil && slices.Contains(readOnly, db.ScopeMembersBank) {
			return ErrReadOnlyScope
		}
		if err := affected(w.update("households", `id = ? AND deleted_at IS NULL`, []any{id}, householdColumns(in, row{}))); err != nil {
			return err
		}
		return writeHouseholdMembers(w, id, in, takers)
	})
	if err != nil {
		return Household{}, err
	}
	return s.GetHousehold(ctx, id)
}

func householdColumns(in HouseholdInput, values row) row {
	bool2int := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	values["name"], values["payer_member_id"] = in.Name, strArg(in.PayerID)
	values["share_address"], values["share_bank"] = bool2int(in.ShareAddress), bool2int(in.ShareBank)
	return values
}

// bankTakers returns the members that take over the bank details of the payer
// when a household changes from stored to in: all others when the household
// starts to share them or gets another payer, only the new ones when members
// are added. Nil means that the change is not about bank details, so it needs
// no right to them. An empty list means that it is, but that there is nobody
// to copy from (no payer) or to.
func bankTakers(stored Household, in HouseholdInput) []string {
	if !in.ShareBank {
		return nil
	}
	payer, storedPayer := "", ""
	if in.PayerID != nil {
		payer = *in.PayerID
	}
	if stored.Payer != nil {
		storedPayer = stored.Payer.ID
	}
	all := !stored.ShareBank || storedPayer != payer
	members := stored.memberIDs()
	takers := []string{}
	for _, m := range in.MemberIDs {
		if m != payer && (all || !slices.Contains(members, m)) {
			takers = append(takers, m)
		}
	}
	switch {
	case !all && len(takers) == 0:
		return nil
	case payer == "":
		return []string{}
	}
	return takers
}

// writeHouseholdMembers makes the members of the household exactly
// in.MemberIDs, aligns the shared address with that of the payer (or the first
// member when there is no payer) and copies the payer's bank details to
// bankTakers.
func writeHouseholdMembers(w *writer, id string, in HouseholdInput, bankTakers []string) error {
	if in.PayerID != nil && !slices.Contains(in.MemberIDs, *in.PayerID) {
		return ErrInvalidReference
	}
	for _, m := range in.MemberIDs {
		if err := requireLiveMember(w.ctx, w.Tx, m); err != nil {
			return err
		}
		var other string
		err := w.QueryRowContext(w.ctx, `SELECT hm.household_id FROM household_members hm
			JOIN households h ON h.id = hm.household_id AND h.deleted_at IS NULL
			WHERE hm.member_id = ? AND hm.deleted_at IS NULL AND hm.household_id != ?`, m, id).Scan(&other)
		switch {
		case err == nil:
			return ErrMemberInOtherHousehold
		case err != sql.ErrNoRows:
			return err
		}
	}

	now := db.Now()
	where, args := `household_id = ? AND deleted_at IS NULL`, []any{id}
	if len(in.MemberIDs) > 0 {
		where += ` AND member_id NOT IN (` + placeholders(len(in.MemberIDs)) + `)`
		args = append(args, stringArgs(in.MemberIDs)...)
	}
	if _, err := w.update("household_members", where, args, row{"deleted_at": now}); err != nil {
		return err
	}
	for _, m := range in.MemberIDs {
		if err := w.upsert("household_members", row{"member_id": m}, row{"household_id": id, "deleted_at": nil}); err != nil {
			return err
		}
	}

	if len(in.MemberIDs) == 0 {
		return nil
	}
	source := in.MemberIDs[0]
	if in.PayerID != nil {
		source = *in.PayerID
	}
	if err := shareHouseholdData(w, source, now, allScopes, bankChange{}); err != nil {
		return err
	}
	if in.PayerID == nil {
		return nil
	}
	return copyPayerBank(w, *in.PayerID, bankTakers, in.ConfirmedIBANs, now)
}

// copyPayerBank gives the bank details of payer to takers (takeOverBank). It
// replaces another IBAN only when confirmed allows it (confirmIBANs). Saving a
// household must not erase bank details: without an IBAN there is no account to
// take over. A readable mandate date of the payer belongs to their account, so
// it goes along.
func copyPayerBank(w *writer, payer string, takers, confirmed []string, now string) error {
	details, err := liveColumns(w, "member_bank_details", payer, BankColumns...)
	if err != nil {
		return err
	}
	iban := canonicalBank(details)["iban"]
	if iban == nil {
		return nil
	}
	if err := confirmIBANs(w, takers, confirmed, iban); err != nil {
		return err
	}
	for _, t := range takers {
		own, err := liveColumns(w, "member_bank_details", t, BankColumns...)
		if err != nil {
			return err
		}
		if err := copyBank(w, t, takeOverBank(details, own, true), now); err != nil {
			return err
		}
	}
	return nil
}

// takeOverBank returns the bank details of a member with the stored ones own
// after taking over the account in details from another member. A member who
// already has the account keeps what only they have about it.
//
// The mandate date in details only counts when it can be read and withDate says
// that it belongs to that account. Otherwise a member who gets another IBAN has
// none afterwards: their own was given for the account they had, and a direct
// debit run must not charge the new one with it. A date in own that cannot be
// read is only replaced by a readable one (keepUnreadableDates); it keeps the
// member out of a run as well.
func takeOverBank(details, own row, withDate bool) row {
	const date = "sepa_mandate_date"
	set := maps.Clone(details)
	if !withDate || !readableDate(set[date]) {
		set[date] = nil
	}
	if iban := canonicalBank(details)["iban"]; canonicalBank(own)["iban"] == iban {
		keep := BankColumns
		if iban == nil {
			// Both have no account: the IBAN does not change, so the date stays.
			keep = []string{date}
		}
		for _, c := range keep {
			if set[c] == nil || set[c] == "" {
				set[c] = own[c]
			}
		}
	}
	keepUnreadableDates(set, own, date)
	return set
}

// DeleteHousehold tombstones a household and its memberships; the members
// themselves stay.
func (s *Store) DeleteHousehold(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		tombstone := row{"deleted_at": db.Now()}
		if err := affected(w.update("households", `id = ? AND deleted_at IS NULL`, []any{id}, tombstone)); err != nil {
			return err
		}
		_, err := w.update("household_members", `household_id = ? AND deleted_at IS NULL`, []any{id}, tombstone)
		return err
	})
}

// HouseholdPayer returns the main payer of the household of a member, or nil
// when the member belongs to no household or the household has no payer.
// Direct debits and payment matching charge the payer instead of the member.
func (s *Store) HouseholdPayer(ctx context.Context, memberID string) (*MemberRef, error) {
	var p MemberRef
	err := s.db.QueryRowContext(ctx, `SELECT p.id, p.number, p.first_name, p.last_name
		FROM household_members hm
		JOIN households h ON h.id = hm.household_id AND h.deleted_at IS NULL
		JOIN members p ON p.id = h.payer_member_id AND p.deleted_at IS NULL
		WHERE hm.member_id = ? AND hm.deleted_at IS NULL`, memberID).Scan(&p.ID, &p.Number, &p.FirstName, &p.LastName)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// shareHouseholdData copies the address and/or bank details of source to the
// other members of its household, as far as the household shares them and
// their scope is writable. change is what changed in the bank details of
// source: without any column, none are copied. A new or cleared IBAN takes
// all details to everybody (takeOverBank), the mandate date only if it changed
// as well: otherwise it is that of the previous account. An IBAN that is
// neither the old nor the new one is only replaced when change confirms it
// (confirmIBANs). With the same IBAN only the changed details go to the members
// who have it too, because they belong to that account; without an IBAN there
// is none.
func shareHouseholdData(w *writer, source, now string, writable func(db.Scope) bool, change bankChange) error {
	var hid string
	var addr, bank int
	err := w.QueryRowContext(w.ctx, `SELECT h.id, h.share_address, h.share_bank FROM household_members hm
		JOIN households h ON h.id = hm.household_id AND h.deleted_at IS NULL
		WHERE hm.member_id = ? AND hm.deleted_at IS NULL`, source).Scan(&hid, &addr, &bank)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if !writable(db.ScopeMembersContact) {
		addr = 0
	}
	if len(change.columns) == 0 || !writable(db.ScopeMembersBank) {
		bank = 0
	}
	if addr == 0 && bank == 0 {
		return nil
	}
	others, err := w.QueryContext(w.ctx, `SELECT hm.member_id FROM household_members hm
		JOIN members m ON m.id = hm.member_id AND m.deleted_at IS NULL
		WHERE hm.household_id = ? AND hm.deleted_at IS NULL AND hm.member_id != ?`, hid, source)
	if err != nil {
		return err
	}
	var targets []string
	for others.Next() {
		var id string
		if err := others.Scan(&id); err != nil {
			others.Close()
			return err
		}
		targets = append(targets, id)
	}
	others.Close()
	if err := others.Err(); err != nil {
		return err
	}
	sort.Strings(targets)

	if addr != 0 {
		address, err := liveColumns(w, "member_contacts", source, "street", "postal_code", "city", "state")
		if err != nil {
			return err
		}
		for _, t := range targets {
			if err := copyAddress(w, t, address); err != nil {
				return err
			}
		}
	}
	if bank != 0 {
		details, err := liveColumns(w, "member_bank_details", source, BankColumns...)
		if err != nil {
			return err
		}
		iban := canonicalBank(details)["iban"]
		newIBAN := slices.Contains(change.columns, "iban")
		newDate := slices.Contains(change.columns, "sepa_mandate_date")
		if newIBAN {
			if err := confirmIBANs(w, targets, change.confirmed, change.oldIBAN, iban); err != nil {
				return err
			}
		}
		for _, t := range targets {
			own, err := liveColumns(w, "member_bank_details", t, BankColumns...)
			if err != nil {
				return err
			}
			var set row
			switch {
			case newIBAN:
				set = takeOverBank(details, own, newDate)
			case iban != nil && canonicalBank(own)["iban"] == iban:
				set = maps.Clone(own)
				for _, c := range change.columns {
					set[c] = details[c]
				}
				keepUnreadableDates(set, own, "sepa_mandate_date")
			default:
				continue
			}
			if err := copyBank(w, t, set, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// confirmIBANs returns an *IBANReplacementError when one of members has an IBAN
// that is none of expected (canonicalBank) and is not confirmed. It has to run
// in the transaction that replaces the IBANs, before it does.
func confirmIBANs(w *writer, members, confirmed []string, expected ...any) error {
	var replaced []MemberRef
	missing := false
	for _, id := range members {
		own, err := liveColumns(w, "member_bank_details", id, "iban")
		if err != nil {
			return err
		}
		iban := canonicalBank(own)["iban"]
		if iban == nil || slices.Contains(expected, iban) {
			continue
		}
		m := MemberRef{ID: id}
		if err := w.QueryRowContext(w.ctx, `SELECT number, first_name, last_name FROM members WHERE id = ?`, id).
			Scan(&m.Number, &m.FirstName, &m.LastName); err != nil {
			return err
		}
		replaced = append(replaced, m)
		missing = missing || !slices.Contains(confirmed, id)
	}
	if !missing {
		return nil
	}
	slices.SortFunc(replaced, func(a, b MemberRef) int {
		return cmp.Or(cmp.Compare(a.LastName, b.LastName), cmp.Compare(a.FirstName, b.FirstName), cmp.Compare(a.Number, b.Number))
	})
	return &IBANReplacementError{Members: replaced}
}

// liveColumns reads the given columns of the live row of a member in members or
// in a member_id keyed table; all values are nil when there is no live row.
func liveColumns(w *writer, table, memberID string, cols ...string) (row, error) {
	key := `member_id`
	if table == "members" {
		key = `id`
	}
	return liveRow(w, table, key, memberID, cols...)
}

// liveRow reads the given columns of the live row of table whose column key
// equals id; all values are nil when there is no live row.
func liveRow(w *writer, table, key, id string, cols ...string) (row, error) {
	dest := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range dest {
		ptrs[i] = &dest[i]
	}
	query := `SELECT `
	for i, c := range cols {
		if i > 0 {
			query += `, `
		}
		query += c
	}
	err := w.QueryRowContext(w.ctx, query+` FROM `+table+` WHERE `+key+` = ? AND deleted_at IS NULL`, id).Scan(ptrs...)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	values := row{}
	for i, c := range cols {
		values[c] = nil
		if dest[i].Valid {
			values[c] = dest[i].String
		}
	}
	return values, nil
}

func allNil(values row) bool {
	for _, v := range values {
		if v != nil && v != "" {
			return false
		}
	}
	return true
}

// copyAddress sets the address of a member. A missing contact row is only
// created when there is an address to store, without reviving old values of a
// tombstoned row.
func copyAddress(w *writer, memberID string, address row) error {
	n, err := w.update("member_contacts", `member_id = ? AND deleted_at IS NULL`, []any{memberID}, address)
	if err != nil || n > 0 || allNil(address) {
		return err
	}
	set := row{"email": nil, "phone": nil, "phone_mobile": nil, "deleted_at": nil}
	for k, v := range address {
		set[k] = v
	}
	return w.upsert("member_contacts", row{"member_id": memberID}, set)
}

// copyBank replaces the bank details of a member; empty details remove them.
func copyBank(w *writer, memberID string, details row, now string) error {
	if allNil(details) {
		_, err := w.update("member_bank_details", `member_id = ? AND deleted_at IS NULL`, []any{memberID}, row{"deleted_at": now})
		return err
	}
	set := row{"deleted_at": nil}
	for k, v := range details {
		set[k] = v
	}
	return w.upsert("member_bank_details", row{"member_id": memberID}, set)
}
