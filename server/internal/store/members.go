package store

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Member is a club member assembled from members (scope members.core),
// member_contacts (members.contact) and member_bank_details (members.bank).
type Member struct {
	ID        string
	Number    int
	FirstName string
	LastName  string
	Birthday  *time.Time
	// Gender is GenderFemale, GenderMale, GenderDiverse or nil (no statement).
	Gender    *string
	EntryDate *time.Time
	ExitDate  *time.Time
	Comment   *string
	Contact   MemberContact
	Bank      MemberBank
	Roles     []NamedEntity
	Groups    []NamedEntity
	Sections  []NamedEntity
	CreatedAt time.Time
	UpdatedAt time.Time

	// The nullable columns as stored, for VersionToken; contact data and bank
	// details apart.
	stored, storedContact, storedBank []sql.NullString
}

// MemberContact is the members.contact part of a member.
type MemberContact struct {
	Email       *string
	Phone       *string
	PhoneMobile *string
	Street      *string
	PostalCode  *string
	City        *string
	State       *string
}

// ContactColumns are the columns of member_contacts that hold a MemberContact.
var ContactColumns = []string{"email", "phone", "phone_mobile", "street", "postal_code", "city", "state"}

// addressColumns are the ContactColumns that a household can share.
var addressColumns = []string{"street", "postal_code", "city", "state"}

// Empty reports whether c holds no contact data.
func (c MemberContact) Empty() bool {
	for _, v := range []*string{c.Email, c.Phone, c.PhoneMobile, c.Street, c.PostalCode, c.City, c.State} {
		if v != nil && *v != "" {
			return false
		}
	}
	return true
}

// MemberBank is the members.bank part of a member.
type MemberBank struct {
	AccountHolder   *string
	IBAN            *string
	BIC             *string
	BankName        *string
	SEPAMandateDate *time.Time
}

// BankColumns are the columns of member_bank_details that hold a MemberBank.
var BankColumns = []string{"account_holder", "iban", "bic", "bank_name", "sepa_mandate_date"}

// Empty reports whether b holds no bank data.
func (b MemberBank) Empty() bool {
	for _, v := range []*string{b.AccountHolder, b.IBAN, b.BIC, b.BankName} {
		if v != nil && *v != "" {
			return false
		}
	}
	return b.SEPAMandateDate == nil
}

// MemberInput holds the writable fields of a member. A nil id slice leaves the
// corresponding links unchanged on update.
type MemberInput struct {
	// Expected is the state an update was made for: if the member has another
	// one now, the update fails with ErrMemberChanged. Nil updates any state;
	// the API always sets it. CreateMember ignores it.
	Expected *MemberVersion

	Number    int
	FirstName string
	LastName  string
	Birthday  *time.Time
	Gender    *string
	EntryDate *time.Time
	ExitDate  *time.Time
	Comment   *string
	Contact   MemberContact
	Bank      MemberBank
	// KeepContact lists the ContactColumns the input says nothing about: an
	// update keeps their stored values, whatever Contact holds. With all of them
	// the contact data is not touched at all. Without any column of the address
	// it is not shared with the household either. CreateMember ignores it.
	KeepContact []string
	// KeepBank lists the BankColumns the input says nothing about: an update
	// keeps their stored values, whatever Bank holds. With all of them the
	// bank details are not touched at all, not even to share them with the
	// household. CreateMember ignores it.
	KeepBank []string
	// ConfirmedIBANs lists the members whose own IBAN an update may replace with
	// the one of this member (IBANReplacementError). CreateMember ignores it.
	ConfirmedIBANs []string

	RoleIDs    *[]string
	GroupIDs   *[]string
	SectionIDs *[]string
}

// keepsAllBank reports whether an update with in leaves the bank details alone.
func (in MemberInput) keepsAllBank() bool { return containsAll(in.KeepBank, BankColumns) }

// keepsAllContact reports whether an update with in leaves the contact data alone.
func (in MemberInput) keepsAllContact() bool { return containsAll(in.KeepContact, ContactColumns) }

func containsAll(list, wanted []string) bool {
	return !slices.ContainsFunc(wanted, func(c string) bool { return !slices.Contains(list, c) })
}

// MemberSummary is the short form of a member used in lists and references.
type MemberSummary struct {
	ID        string
	Number    int
	FirstName string
	LastName  string
}

// MemberFilter selects a page of members.
type MemberFilter struct {
	// Search matches first name, last name and member number.
	Search string
	// SearchEmail lets Search match the e-mail as well. Only for a login that may
	// see contact data: the matches would confirm a guessed address.
	SearchEmail bool
	Limit       int
	Offset      int
}

const memberSelect = `
SELECT m.id, m.number, m.first_name, m.last_name, m.birthday, m.gender, m.entry_date, m.exit_date, m.comment,
       m.created_at, m.updated_at,
       c.email, c.phone, c.phone_mobile, c.street, c.postal_code, c.city, c.state,
       b.account_holder, b.iban, b.bic, b.bank_name, b.sepa_mandate_date
FROM members m
LEFT JOIN member_contacts c ON c.member_id = m.id AND c.deleted_at IS NULL
LEFT JOIN member_bank_details b ON b.member_id = m.id AND b.deleted_at IS NULL
WHERE m.deleted_at IS NULL`

type scanner interface {
	Scan(dest ...any) error
}

func scanMember(row scanner) (Member, error) {
	var m Member
	var birthday, gender, entryDate, exitDate, comment sql.NullString
	var createdAt, updatedAt string
	var email, phone, phoneMobile, street, postalCode, city, state sql.NullString
	var holder, iban, bic, bankName, mandate sql.NullString
	err := row.Scan(&m.ID, &m.Number, &m.FirstName, &m.LastName, &birthday, &gender, &entryDate, &exitDate, &comment,
		&createdAt, &updatedAt,
		&email, &phone, &phoneMobile, &street, &postalCode, &city, &state,
		&holder, &iban, &bic, &bankName, &mandate)
	if err != nil {
		return m, mapErr(err)
	}
	m.Birthday, m.EntryDate, m.ExitDate = nullTime(birthday), nullTime(entryDate), nullTime(exitDate)
	m.Comment, m.Gender = nullStr(comment), nullStr(gender)
	m.CreatedAt, m.UpdatedAt = parseTime(createdAt), parseTime(updatedAt)
	m.Contact = MemberContact{
		Email: nullStr(email), Phone: nullStr(phone), PhoneMobile: nullStr(phoneMobile),
		Street: nullStr(street), PostalCode: nullStr(postalCode), City: nullStr(city), State: nullStr(state),
	}
	m.Bank = MemberBank{
		AccountHolder: nullStr(holder), IBAN: nullStr(iban), BIC: nullStr(bic), BankName: nullStr(bankName),
		SEPAMandateDate: nullTime(mandate),
	}
	m.stored = []sql.NullString{birthday, gender, entryDate, exitDate, comment}
	m.storedContact = []sql.NullString{email, phone, phoneMobile, street, postalCode, city, state}
	m.storedBank = []sql.NullString{holder, iban, bic, bankName, mandate}
	m.Roles, m.Groups, m.Sections = []NamedEntity{}, []NamedEntity{}, []NamedEntity{}
	return m, nil
}

// ListMembers returns a page of live members ordered by name, and the total
// number of matches.
func (s *Store) ListMembers(ctx context.Context, f MemberFilter) ([]Member, int, error) {
	where := ""
	var args []any
	if f.Search != "" {
		like := "%" + f.Search + "%"
		where = ` AND (m.first_name LIKE ? OR m.last_name LIKE ? OR CAST(m.number AS TEXT) LIKE ?`
		args = []any{like, like, like}
		if f.SearchEmail {
			where += ` OR c.email LIKE ?`
			args = append(args, like)
		}
		where += `)`
	}

	var total int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+memberSelect+where+`)`, args...).Scan(&total)
	if err != nil {
		return nil, 0, err
	}

	query := memberSelect + where + ` ORDER BY m.last_name, m.first_name, m.number`
	if f.Limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		args = append(args, f.Limit, f.Offset)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	members := []Member{}
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		members = append(members, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := loadMemberLinks(ctx, s.db, members); err != nil {
		return nil, 0, err
	}
	return members, total, nil
}

// GetMember returns a live member with its links.
func (s *Store) GetMember(ctx context.Context, id string) (Member, error) {
	return loadMember(ctx, s.db, id)
}

// loadMemberLinks fills Roles, Groups and Sections of the given members.
func loadMemberLinks(ctx context.Context, q queryer, members []Member) error {
	if len(members) == 0 {
		return nil
	}
	index := make(map[string]int, len(members))
	ids := make([]string, len(members))
	for i, m := range members {
		index[m.ID] = i
		ids[i] = m.ID
	}
	for _, k := range []NamedKind{Roles, Groups, Sections} {
		// All links of a member are in one block, so they stay in order.
		for part := range slices.Chunk(ids, listBlock) {
			rows, err := q.QueryContext(ctx,
				`SELECT l.member_id, e.id, e.name FROM `+k.linkTable+` l
				 JOIN `+k.table+` e ON e.id = l.`+k.linkCol+` AND e.deleted_at IS NULL
				 WHERE l.deleted_at IS NULL AND l.member_id IN (`+placeholders(len(part))+`)
				 ORDER BY e.name`, stringArgs(part)...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var memberID string
				var e NamedEntity
				if err := rows.Scan(&memberID, &e.ID, &e.Name); err != nil {
					rows.Close()
					return err
				}
				m := &members[index[memberID]]
				switch k {
				case Roles:
					m.Roles = append(m.Roles, e)
				case Groups:
					m.Groups = append(m.Groups, e)
				case Sections:
					m.Sections = append(m.Sections, e)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
	}
	return nil
}

// CreateMember inserts a member with its contact data, bank details and links.
// It returns a *ValidationError when the input breaks a rule of
// ValidateMemberInput.
//
// readOnly lists the member scopes this device may not write
// (docs/sync-protocol.md §4). Without members.core no member is created;
// non-empty contact or bank data of a read-only scope is refused. Both fail
// with ErrReadOnlyScope before anything is written. An empty part of a
// read-only scope is left out.
func (s *Store) CreateMember(ctx context.Context, in MemberInput, readOnly ...db.Scope) (Member, error) {
	if err := prepareMemberInput(&in); err != nil {
		return Member{}, err
	}
	writable := func(sc db.Scope) bool { return !slices.Contains(readOnly, sc) }
	if !writable(db.ScopeMembersCore) ||
		(!writable(db.ScopeMembersContact) && !in.Contact.Empty()) ||
		(!writable(db.ScopeMembersBank) && !in.Bank.Empty()) {
		return Member{}, ErrReadOnlyScope
	}
	in.KeepContact, in.KeepBank = nil, nil
	id := db.NewID()
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := w.requireUnique("members", "number", in.Number, "id", id); err != nil {
			return err
		}
		now := db.Now()
		values := memberCore(in)
		values["id"], values["created_at"] = id, now
		if err := w.insert("members", values); err != nil {
			return err
		}
		return writeMemberParts(w, id, in, now, writable)
	})
	if err != nil {
		return Member{}, err
	}
	return s.GetMember(ctx, id)
}

// allScopes is the scope filter that lets every scope be written.
func allScopes(db.Scope) bool { return true }

// without is the scope filter writable without the scope excluded.
func without(excluded db.Scope, writable func(db.Scope) bool) func(db.Scope) bool {
	return func(sc db.Scope) bool { return sc != excluded && writable(sc) }
}

// UpdateMember replaces the writable fields of a live member. The number is
// only checked for uniqueness when it changes, so a member that is part of an
// open sync conflict can still be edited as long as its number stays. Like
// CreateMember it returns a *ValidationError for invalid input; unlike
// CreateMember it accepts an unknown gender that equals the stored one
// (validateMemberUpdate).
//
// readOnly lists the member scopes this device may not write
// (docs/sync-protocol.md §4).
// Their columns, rows and links are not written: input that matches the
// stored data of such a scope is ignored, input that differs from it fails
// with ErrReadOnlyScope before anything is written. Contact and bank columns
// the input says nothing about (MemberInput.KeepContact, KeepBank) count as
// matching.
//
// An empty date keeps a stored one that cannot be read (keepUnreadableDates).
//
// In a household that shares them, the others get the address if the input says
// anything about it, and the bank details this save changes
// (shareHouseholdData). When that would replace another IBAN that
// MemberInput.ConfirmedIBANs does not allow to replace, it fails with an
// *IBANReplacementError. That comes last, so nobody is asked about a save that
// cannot succeed. MemberInput.Expected keeps a save made for an older state
// from bringing that state back.
func (s *Store) UpdateMember(ctx context.Context, id string, in MemberInput, readOnly ...db.Scope) (Member, error) {
	NormalizeMemberInput(&in)
	writable := func(sc db.Scope) bool { return !slices.Contains(readOnly, sc) }
	err := s.inWriteTx(ctx, func(w *writer) error {
		if in.Expected != nil {
			changes := MemberParts{Contact: !in.keepsAllContact(), Bank: !in.keepsAllBank()}
			if err := checkMemberVersion(w, id, *in.Expected, changes); err != nil {
				return err
			}
		}
		if err := validateMemberUpdate(w, id, in); err != nil {
			return err
		}
		if err := checkReadOnlyMemberScopes(w, id, in, writable); err != nil {
			return err
		}
		if in.keepsAllContact() {
			writable = without(db.ScopeMembersContact, writable)
		}
		if in.keepsAllBank() {
			writable = without(db.ScopeMembersBank, writable)
		}
		// The household gets only bank details that this save changes. They have
		// to be known before they are written.
		var bank bankChange
		if writable(db.ScopeMembersBank) {
			var err error
			if bank, err = bankChanges(w, id, in); err != nil {
				return err
			}
		}
		if writable(db.ScopeMembersCore) {
			unchanged, err := w.holds("members", "number", in.Number, "id", id)
			if err != nil {
				return err
			}
			core, err := coreRow(w, id, in)
			if err != nil {
				return err
			}
			if err := affected(w.update("members", `id = ? AND deleted_at IS NULL`, []any{id}, core)); err != nil {
				return err
			}
			if !unchanged {
				if err := w.requireUnique("members", "number", in.Number, "id", id); err != nil {
					return err
				}
			}
		}
		now := db.Now()
		if err := writeMemberParts(w, id, in, now, writable); err != nil {
			return err
		}
		if containsAll(in.KeepContact, addressColumns) {
			writable = without(db.ScopeMembersContact, writable)
		}
		return shareHouseholdData(w, id, now, writable, bank)
	})
	if err != nil {
		return Member{}, err
	}
	return s.GetMember(ctx, id)
}

// checkReadOnlyMemberScopes returns ErrNotFound when the member is not live,
// and ErrReadOnlyScope when in would change data of a scope that is not
// writable. It writes nothing.
func checkReadOnlyMemberScopes(w *writer, id string, in MemberInput, writable func(db.Scope) bool) error {
	core, err := coreRow(w, id, in)
	if err != nil {
		return err
	}
	n, changed, err := w.wouldChange("members", `id = ? AND deleted_at IS NULL`, []any{id}, core)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if !writable(db.ScopeMembersCore) {
		if changed {
			return ErrReadOnlyScope
		}
		for _, l := range memberLinks(in) {
			if l.ids == nil {
				continue
			}
			differ, err := linksDiffer(w, l.kind, id, *l.ids)
			if err != nil {
				return err
			}
			if differ {
				return ErrReadOnlyScope
			}
		}
	}
	contact, err := contactRow(w, id, in)
	if err != nil {
		return err
	}
	bank, err := bankRow(w, id, in)
	if err != nil {
		return err
	}
	for _, p := range []struct {
		scope db.Scope
		table string
		keep  bool
		empty bool
		set   row
	}{
		{db.ScopeMembersContact, "member_contacts", in.keepsAllContact(), allNil(contact), contact},
		{db.ScopeMembersBank, "member_bank_details", in.keepsAllBank(), allNil(bank), bank},
	} {
		if p.keep || writable(p.scope) {
			continue
		}
		// An empty part would tombstone the live row, any other part would
		// create or change it.
		n, changed, err := w.wouldChange(p.table, `member_id = ? AND deleted_at IS NULL`, []any{id}, p.set)
		if err != nil {
			return err
		}
		if (p.empty && n > 0) || (!p.empty && (n == 0 || changed)) {
			return ErrReadOnlyScope
		}
	}
	return nil
}

// linksDiffer reports whether the live links of kind of member id differ from
// ids. Like loadMemberLinks it sees only links to live entities, so a live link
// to a deleted role (left by a sync race) does not count as a change.
func linksDiffer(w *writer, kind NamedKind, id string, ids []string) (bool, error) {
	rows, err := w.QueryContext(w.ctx,
		`SELECT l.`+kind.linkCol+` FROM `+kind.linkTable+` l
		 JOIN `+kind.table+` e ON e.id = l.`+kind.linkCol+` AND e.deleted_at IS NULL
		 WHERE l.member_id = ? AND l.deleted_at IS NULL`, id)
	if err != nil {
		return false, err
	}
	stored := map[string]bool{}
	for rows.Next() {
		var other string
		if err := rows.Scan(&other); err != nil {
			rows.Close()
			return false, err
		}
		stored[other] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	wanted := map[string]bool{}
	for _, other := range ids {
		wanted[other] = true
	}
	if len(wanted) != len(stored) {
		return true, nil
	}
	for other := range wanted {
		if !stored[other] {
			return true, nil
		}
	}
	return false, nil
}

// readableDate reports whether a stored value is a date the app can show
// (readTime).
func readableDate(v any) bool {
	text, ok := v.(string)
	if ok {
		_, ok = readTime(text)
	}
	return ok
}

// keepUnreadableDates puts the stored values of the date columns cols into set
// where they cannot be read and set has no date to replace them. The app shows
// such a date as empty, so an empty one in a save does not mean that somebody
// cleared it.
func keepUnreadableDates(set, stored row, cols ...string) {
	for _, c := range cols {
		if stored[c] != nil && !readableDate(stored[c]) && !readableDate(set[c]) {
			set[c] = stored[c]
		}
	}
}

// coreRow returns the members columns of member id after saving in.
func coreRow(w *writer, id string, in MemberInput) (row, error) {
	dates := []string{"birthday", "entry_date", "exit_date"}
	stored, err := liveColumns(w, "members", id, dates...)
	if err != nil {
		return nil, err
	}
	set := memberCore(in)
	keepUnreadableDates(set, stored, dates...)
	return set, nil
}

// memberCore returns the members.core columns of in.
func memberCore(in MemberInput) row {
	return row{
		"number": in.Number, "first_name": in.FirstName, "last_name": in.LastName,
		"birthday": timeArg(in.Birthday), "gender": strArg(in.Gender),
		"entry_date": timeArg(in.EntryDate), "exit_date": timeArg(in.ExitDate), "comment": strArg(in.Comment),
	}
}

// contactRow returns the member_contacts columns of member id after saving in:
// the values of in.Contact, and the stored ones for the columns of
// in.KeepContact.
func contactRow(w *writer, id string, in MemberInput) (row, error) {
	set := row{
		"email": strArg(in.Contact.Email), "phone": strArg(in.Contact.Phone), "phone_mobile": strArg(in.Contact.PhoneMobile),
		"street": strArg(in.Contact.Street), "postal_code": strArg(in.Contact.PostalCode), "city": strArg(in.Contact.City),
		"state": strArg(in.Contact.State),
	}
	stored, err := liveColumns(w, "member_contacts", id, ContactColumns...)
	if err != nil {
		return nil, err
	}
	for _, c := range in.KeepContact {
		set[c] = stored[c]
	}
	return set, nil
}

// bankRow returns the member_bank_details columns of member id after saving in:
// the values of in.Bank, and the stored ones for the columns of in.KeepBank and
// for an unreadable mandate date (keepUnreadableDates).
func bankRow(w *writer, id string, in MemberInput) (row, error) {
	set := bankColumns(in.Bank)
	stored, err := liveColumns(w, "member_bank_details", id, BankColumns...)
	if err != nil {
		return nil, err
	}
	for _, c := range in.KeepBank {
		set[c] = stored[c]
	}
	keepUnreadableDates(set, stored, "sepa_mandate_date")
	return set, nil
}

// bankColumns returns the member_bank_details columns of b.
func bankColumns(b MemberBank) row {
	return row{
		"account_holder": strArg(b.AccountHolder), "iban": strArg(b.IBAN), "bic": strArg(b.BIC),
		"bank_name": strArg(b.BankName), "sepa_mandate_date": timeArg(b.SEPAMandateDate),
	}
}

// canonicalBank returns stored bank details the way a save through the API
// writes them, so that another notation (spaces in the IBAN, a date without a
// time, "" instead of NULL) does not look like another value.
func canonicalBank(details row) row {
	text := func(col string) sql.NullString {
		s, ok := details[col].(string)
		return sql.NullString{String: s, Valid: ok}
	}
	in := MemberInput{Bank: MemberBank{
		AccountHolder: nullStr(text("account_holder")), IBAN: nullStr(text("iban")), BIC: nullStr(text("bic")),
		BankName: nullStr(text("bank_name")), SEPAMandateDate: nullTime(text("sepa_mandate_date")),
	}}
	NormalizeMemberInput(&in)
	return bankColumns(in.Bank)
}

// bankChange is what a save changes in the bank details of a member. The zero
// value changes nothing.
type bankChange struct {
	columns   []string // the BankColumns that change
	oldIBAN   any      // before the save (canonicalBank), nil for none
	confirmed []string // MemberInput.ConfirmedIBANs
}

// bankChanges returns what saving in changes in the bank details of member id;
// another notation is no change (canonicalBank). A missing row counts as empty
// details.
func bankChanges(w *writer, id string, in MemberInput) (bankChange, error) {
	set, err := bankRow(w, id, in)
	if err != nil {
		return bankChange{}, err
	}
	stored, err := liveColumns(w, "member_bank_details", id, BankColumns...)
	if err != nil {
		return bankChange{}, err
	}
	set, stored = canonicalBank(set), canonicalBank(stored)
	change := bankChange{oldIBAN: stored["iban"], confirmed: in.ConfirmedIBANs}
	for _, c := range BankColumns {
		if set[c] != stored[c] {
			change.columns = append(change.columns, c)
		}
	}
	return change, nil
}

// memberLink is one kind of link of a member input; nil ids leave the links
// unchanged.
type memberLink struct {
	kind NamedKind
	ids  *[]string
}

func memberLinks(in MemberInput) []memberLink {
	return []memberLink{{Roles, in.RoleIDs}, {Groups, in.GroupIDs}, {Sections, in.SectionIDs}}
}

// writeMemberParts stores the contact/bank rows and links of a member, as far
// as their scope is writable. An empty contact or bank part tombstones an
// existing row instead of keeping a row full of NULLs, so scopes without data
// stay empty.
func writeMemberParts(w *writer, id string, in MemberInput, now string, writable func(db.Scope) bool) error {
	tombstone := row{"deleted_at": now}
	live := []any{id}

	contact, err := contactRow(w, id, in)
	if err != nil {
		return err
	}
	switch {
	case !writable(db.ScopeMembersContact):
	case allNil(contact):
		if _, err := w.update("member_contacts", `member_id = ? AND deleted_at IS NULL`, live, tombstone); err != nil {
			return err
		}
	default:
		email := contact["email"]
		unchanged, err := w.holds("member_contacts", "email", email, "member_id", id)
		if err != nil {
			return err
		}
		if !unchanged {
			if err := w.requireUnique("member_contacts", "email", email, "member_id", id); err != nil {
				return err
			}
		}
		contact["deleted_at"] = nil
		if err := w.upsert("member_contacts", row{"member_id": id}, contact); err != nil {
			return err
		}
	}

	if writable(db.ScopeMembersBank) {
		set, err := bankRow(w, id, in)
		if err != nil {
			return err
		}
		if err := copyBank(w, id, set, now); err != nil {
			return err
		}
	}

	if !writable(db.ScopeMembersCore) {
		return nil
	}
	for _, l := range memberLinks(in) {
		if l.ids == nil {
			continue
		}
		if err := setLinks(w, l.kind.linkTable, "member_id", id, l.kind.linkCol, *l.ids, now); err != nil {
			return err
		}
	}
	return nil
}

// DeleteMember tombstones a member together with everything that belongs to
// it: contact data, bank details, links, household membership, guardians,
// fees, the fee model assignment and inventory loans. A household the member paid for loses its payer.
func (s *Store) DeleteMember(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		return affected(tombstoneMember(w, id))
	})
}

// tombstoneMember tombstones the live rows of a member and of everything that
// belongs to it (see DeleteMember) and returns the number of member rows it
// tombstoned (0 if the member was already deleted or does not exist).
func tombstoneMember(w *writer, id string) (int, error) {
	tombstone := row{"deleted_at": db.Now()}
	n, err := w.update("members", `id = ? AND deleted_at IS NULL`, []any{id}, tombstone)
	if err != nil || n == 0 {
		return n, err
	}
	for _, table := range []string{"member_contacts", "member_bank_details", "member_roles", "member_groups",
		"member_sections", "member_honors", "member_membership", "member_qualifications", "household_members",
		"member_guardians", "event_attendance", "member_fees", "fee_charges", "member_fee_models", "inventory_loans", "member_sepa_mandates"} {
		if _, err := w.update(table, `member_id = ? AND deleted_at IS NULL`, []any{id}, tombstone); err != nil {
			return n, err
		}
	}
	if _, err := w.update("member_guardians", `guardian_member_id = ? AND deleted_at IS NULL`, []any{id}, tombstone); err != nil {
		return n, err
	}
	_, err = w.update("households", `payer_member_id = ? AND deleted_at IS NULL`, []any{id}, row{"payer_member_id": nil})
	return n, err
}
