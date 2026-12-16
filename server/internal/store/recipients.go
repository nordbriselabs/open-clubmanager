package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// Member status values of RecipientFilter.
const (
	// StatusActive selects members without an exit date or with one after today.
	StatusActive = "active"
	// StatusFormer selects members whose exit date is today or earlier.
	StatusFormer = "former"
	// StatusAll selects every live member.
	StatusAll = "all"
)

// RecipientFilter selects the members to write to. Within one list of ids a
// member matches any of them; the lists, the status and FeeOpen combine with
// AND. Empty lists do not filter.
type RecipientFilter struct {
	GroupIDs   []string
	SectionIDs []string
	RoleIDs    []string
	// Status is StatusActive (also when empty), StatusFormer or StatusAll.
	Status string
	// FeeOpen keeps only members with at least one unpaid fee (scope finance).
	FeeOpen bool
	// Now is the reference day for Status; zero means time.Now().
	Now time.Time
}

// Recipient is a member selected for a letter or an e-mail: the core data
// and the contact fields needed to write to them (scope members.contact).
type Recipient struct {
	MemberSummary
	// Email is nil when the member has no (or only a blank) e-mail address.
	Email      *string
	Street     *string
	PostalCode *string
	City       *string
}

// MailRecipients returns the live members matching f, ordered by name. It
// only reads; nothing is sent or logged.
func (s *Store) MailRecipients(ctx context.Context, f RecipientFilter) ([]Recipient, error) {
	query := `
SELECT m.id, m.number, m.first_name, m.last_name, m.exit_date, c.email, c.street, c.postal_code, c.city
FROM members m
LEFT JOIN member_contacts c ON c.member_id = m.id AND c.deleted_at IS NULL
WHERE m.deleted_at IS NULL`
	var args []any
	for _, part := range []struct {
		kind NamedKind
		ids  []string
	}{{Groups, f.GroupIDs}, {Sections, f.SectionIDs}, {Roles, f.RoleIDs}} {
		if len(part.ids) == 0 {
			continue
		}
		k := part.kind
		query += ` AND EXISTS (SELECT 1 FROM ` + k.linkTable + ` l
			JOIN ` + k.table + ` e ON e.id = l.` + k.linkCol + ` AND e.deleted_at IS NULL
			WHERE l.member_id = m.id AND l.deleted_at IS NULL AND l.` + k.linkCol + ` IN (` + placeholders(len(part.ids)) + `))`
		args = append(args, stringArgs(part.ids)...)
	}
	if f.FeeOpen {
		query += ` AND EXISTS (SELECT 1 FROM member_fees fee
			WHERE fee.member_id = m.id AND fee.deleted_at IS NULL AND fee.paid_date IS NULL)`
	}
	query += ` ORDER BY m.last_name, m.first_name, m.number`

	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	today := dateOnly(now)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Recipient{}
	for rows.Next() {
		var r Recipient
		var exit, email, street, postalCode, city sql.NullString
		if err := rows.Scan(&r.ID, &r.Number, &r.FirstName, &r.LastName, &exit, &email, &street, &postalCode, &city); err != nil {
			return nil, err
		}
		active := true
		if t := nullTime(exit); t != nil {
			active = dateOnly(*t).After(today)
		}
		switch f.Status {
		case StatusAll:
		case StatusFormer:
			if active {
				continue
			}
		default:
			if !active {
				continue
			}
		}
		if e := strings.TrimSpace(email.String); email.Valid && e != "" {
			r.Email = &e
		}
		r.Street, r.PostalCode, r.City = nullStr(street), nullStr(postalCode), nullStr(city)
		out = append(out, r)
	}
	return out, rows.Err()
}
