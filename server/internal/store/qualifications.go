package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"sort"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Qualification statuses.
const (
	QualValid    = "valid"
	QualExpiring = "expiring"
	QualExpired  = "expired"
)

// MaxValidityMonths is the longest validity of a qualification type; the
// shortest is one month.
const MaxValidityMonths = 1200

// ErrExpiryDateRequired is returned for a new qualification without an expiry
// date if the stored validity of its type cannot be used to calculate one.
var ErrExpiryDateRequired = errors.New("the stored validity of the qualification type is invalid, so an expiry date is required")

// QualificationType is a kind of qualification (trainer licence, first aid, ...).
type QualificationType struct {
	ID   string
	Name string
	// ValidityMonths is 1 to MaxValidityMonths, nil means unlimited unless
	// ValidityInvalid is set.
	ValidityMonths *int
	// ValidityInvalid: another device stored a validity that is no whole number
	// of 1 to MaxValidityMonths. ValidityMonths is then nil.
	ValidityInvalid bool
	InspectionOnly  bool
	// StoredNotes is the number of notes an inspection-only type still has
	// (QualificationNotes). Only ListQualificationTypes sets it.
	StoredNotes int
}

// QualificationTypeInput is the writable part of a type.
type QualificationTypeInput struct {
	Name           string
	ValidityMonths *int
	InspectionOnly bool
	// KeepInvalidValidity is set for a change of a type with ValidityInvalid.
	// The stored validity stays as it is until the change unsets this;
	// ValidityMonths then replaces it, nil with unlimited.
	KeepInvalidValidity bool
	// Notes says what an update does with the notes of the type. It is needed
	// if the type has some and becomes inspection-only (ErrNotesUndecided).
	Notes NotesDecision
	// NotesVersion is the version of the notes NotesRemove removes, as returned
	// by QualificationNotes. Others are never removed (ErrNotesChanged).
	NotesVersion string
}

// Qualification is a qualification held by a member.
type Qualification struct {
	ID         string
	Member     MemberRef
	Type       QualificationType
	IssuedDate time.Time
	ExpiryDate *time.Time
	Note       *string
	// Status is QualValid, QualExpiring or QualExpired relative to the query.
	Status string
}

// QualificationInput is the writable part of a member qualification.
type QualificationInput struct {
	TypeID     string
	IssuedDate time.Time
	// ExpiryDate defaults to IssuedDate plus the validity of the type. It is
	// required if that validity is invalid (ErrExpiryDateRequired).
	ExpiryDate *time.Time
	Note       *string
}

const qualTypeSelect = `SELECT id, name, validity_months, inspection_only FROM qualification_types WHERE deleted_at IS NULL`

// ListQualificationTypes returns all live types ordered by name.
func (s *Store) ListQualificationTypes(ctx context.Context) ([]QualificationType, error) {
	rows, err := s.db.QueryContext(ctx, qualTypeSelect+` ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []QualificationType{}
	for rows.Next() {
		t, err := scanQualType(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, s.countStoredNotes(ctx, result)
}

func scanQualType(r scanner) (QualificationType, error) {
	var t QualificationType
	var months, inspection any
	if err := r.Scan(&t.ID, &t.Name, &months, &inspection); err != nil {
		return t, mapErr(err)
	}
	t.setStored(months, inspection)
	return t, nil
}

// setStored sets the fields from the columns validity_months and
// inspection_only. Rows also arrive through sync from other devices, so a value
// of another type must not break reading the types, and a validity that would
// be refused here is only reported. A type whose inspection_only cannot be read
// keeps no notes, to be safe.
func (t *QualificationType) setStored(months, inspection any) {
	if n, ok := months.(int64); ok && n >= 1 && n <= MaxValidityMonths {
		v := int(n)
		t.ValidityMonths = &v
	} else {
		t.ValidityInvalid = months != nil
	}
	n, ok := inspection.(int64)
	t.InspectionOnly = !ok || n != 0
}

func (s *Store) getQualType(ctx context.Context, id string) (QualificationType, error) {
	return scanQualType(s.db.QueryRowContext(ctx, qualTypeSelect+` AND id = ?`, id))
}

func qualTypeColumns(in QualificationTypeInput) row {
	inspection := 0
	if in.InspectionOnly {
		inspection = 1
	}
	return row{"name": in.Name, "validity_months": intArg(in.ValidityMonths), "inspection_only": inspection}
}

// CreateQualificationType inserts a type; names are unique.
func (s *Store) CreateQualificationType(ctx context.Context, in QualificationTypeInput) (QualificationType, error) {
	id := db.NewID()
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := w.requireUnique("qualification_types", "name", in.Name, "id", id); err != nil {
			return err
		}
		values := qualTypeColumns(in)
		values["id"], values["created_at"] = id, db.Now()
		return w.insert("qualification_types", values)
	})
	if err != nil {
		return QualificationType{}, err
	}
	return s.getQualType(ctx, id)
}

// UpdateQualificationType changes a live type. change gets the stored fields,
// read in the transaction that writes them, so a field it leaves alone keeps
// its value; it must not use the store. If it returns an error, nothing is
// saved. The name is only checked for uniqueness if it changes, so a type that
// shares its name with one from another device stays editable. An invalid
// validity stays unless change replaces it, see KeepInvalidValidity. Notes of a
// type that becomes inspection-only need a decision, see Notes.
func (s *Store) UpdateQualificationType(ctx context.Context, id string, change func(in *QualificationTypeInput) error) (QualificationType, error) {
	err := s.inWriteTx(ctx, func(w *writer) error {
		t, err := scanQualType(w.QueryRowContext(ctx, qualTypeSelect+` AND id = ?`, id))
		if err != nil {
			return err
		}
		stored := QualificationTypeInput{Name: t.Name, ValidityMonths: t.ValidityMonths, InspectionOnly: t.InspectionOnly,
			KeepInvalidValidity: t.ValidityInvalid}
		in := stored
		if err := change(&in); err != nil {
			return err
		}
		if in.Name != stored.Name {
			if err := w.requireUnique("qualification_types", "name", in.Name, "id", id); err != nil {
				return err
			}
		}
		// Only what change changed: an unreadable value is not written back.
		before, set := qualTypeColumns(stored), qualTypeColumns(in)
		if stored.KeepInvalidValidity && !in.KeepInvalidValidity {
			delete(before, "validity_months") // nil there does not mean unlimited
		}
		maps.DeleteFunc(set, func(col string, v any) bool {
			old, known := before[col]
			return known && v == old
		})
		if err := affected(w.update("qualification_types", `id = ? AND deleted_at IS NULL`, []any{id}, set)); err != nil {
			return err
		}
		return w.decideNotes(id, stored, in)
	})
	if err != nil {
		return QualificationType{}, err
	}
	return s.getQualType(ctx, id)
}

// DeleteQualificationType tombstones a type together with the qualifications
// of it and the group rules that require it.
func (s *Store) DeleteQualificationType(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		tombstone := row{"deleted_at": db.Now()}
		if err := affected(w.update("qualification_types", `id = ? AND deleted_at IS NULL`, []any{id}, tombstone)); err != nil {
			return err
		}
		if _, err := w.update("member_qualifications", `type_id = ? AND deleted_at IS NULL`, []any{id}, tombstone); err != nil {
			return err
		}
		_, err := w.update("group_qualification_rules", `type_id = ? AND deleted_at IS NULL`, []any{id}, tombstone)
		return err
	})
}

// CreateQualification records a qualification of a live member. Inspection-only
// types never keep a note. The type is read in the transaction that writes, so
// a change of it that is saved before counts.
func (s *Store) CreateQualification(ctx context.Context, memberID string, in QualificationInput) (string, error) {
	id := db.NewID()
	err := s.inWriteTx(ctx, func(w *writer) error {
		typ, err := scanQualType(w.QueryRowContext(ctx, qualTypeSelect+` AND id = ?`, in.TypeID))
		if err == ErrNotFound {
			return ErrInvalidReference
		}
		if err != nil {
			return err
		}
		expiry := in.ExpiryDate
		if expiry == nil && typ.ValidityInvalid {
			return ErrExpiryDateRequired
		}
		if expiry == nil && typ.ValidityMonths != nil {
			e := in.IssuedDate.AddDate(0, *typ.ValidityMonths, 0)
			expiry = &e
		}
		note := in.Note
		if typ.InspectionOnly {
			note = nil
		}
		if err := requireLiveMember(ctx, w.Tx, memberID); err != nil {
			return err
		}
		return w.insert("member_qualifications", row{
			"id": id, "member_id": memberID, "type_id": in.TypeID, "issued_date": db.FormatTime(in.IssuedDate),
			"expiry_date": timeArg(expiry), "note": strArg(note), "created_at": db.Now(),
		})
	})
	return id, err
}

// DeleteQualification tombstones a member qualification.
func (s *Store) DeleteQualification(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		return affected(w.update("member_qualifications", `id = ? AND deleted_at IS NULL`, []any{id}, row{"deleted_at": db.Now()}))
	})
}

// Qualifications returns the current qualification per member and type (the
// one valid longest) of current members, with its status as of now: expiring
// when it ends within warnDays. Expired and expiring ones come first.
func (s *Store) Qualifications(ctx context.Context, now time.Time, warnDays int) ([]Qualification, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT q.id, q.issued_date, q.expiry_date, q.note,
		m.id, m.number, m.first_name, m.last_name, t.id, t.name, t.validity_months, t.inspection_only
		FROM member_qualifications q
		JOIN members m ON m.id = q.member_id AND m.deleted_at IS NULL AND (m.exit_date IS NULL OR m.exit_date > ?)
		JOIN qualification_types t ON t.id = q.type_id AND t.deleted_at IS NULL
		WHERE q.deleted_at IS NULL`, db.FormatTime(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []Qualification
	for rows.Next() {
		var q Qualification
		var issued string
		var expiry, note sql.NullString
		var months, inspection any
		if err := rows.Scan(&q.ID, &issued, &expiry, &note, &q.Member.ID, &q.Member.Number, &q.Member.FirstName,
			&q.Member.LastName, &q.Type.ID, &q.Type.Name, &months, &inspection); err != nil {
			return nil, err
		}
		q.Type.setStored(months, inspection)
		q.IssuedDate, q.ExpiryDate, q.Note = parseTime(issued), nullTime(expiry), nullStr(note)
		all = append(all, q)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return currentQualifications(all, now, warnDays), nil
}

// currentQualifications keeps the latest qualification per member and type and
// sets the status.
func currentQualifications(all []Qualification, now time.Time, warnDays int) []Qualification {
	type key struct{ member, typ string }
	best := map[key]Qualification{}
	for _, q := range all {
		k := key{q.Member.ID, q.Type.ID}
		if cur, ok := best[k]; !ok || endsLater(q, cur) {
			best[k] = q
		}
	}
	today := dateOnly(now)
	result := make([]Qualification, 0, len(best))
	for _, q := range best {
		q.Status = QualValid
		if q.ExpiryDate != nil {
			exp := dateOnly(*q.ExpiryDate)
			switch {
			case exp.Before(today):
				q.Status = QualExpired
			case !exp.After(today.AddDate(0, 0, warnDays)):
				q.Status = QualExpiring
			}
		}
		result = append(result, q)
	}
	rank := map[string]int{QualExpired: 0, QualExpiring: 1, QualValid: 2}
	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if rank[a.Status] != rank[b.Status] {
			return rank[a.Status] < rank[b.Status]
		}
		// Entries without an expiry date come last within their status.
		if (a.ExpiryDate == nil) != (b.ExpiryDate == nil) {
			return b.ExpiryDate == nil
		}
		if a.ExpiryDate != nil && !a.ExpiryDate.Equal(*b.ExpiryDate) {
			return a.ExpiryDate.Before(*b.ExpiryDate)
		}
		if a.Member.Number != b.Member.Number {
			return a.Member.Number < b.Member.Number
		}
		if a.Type.Name != b.Type.Name {
			return a.Type.Name < b.Type.Name
		}
		return a.ID < b.ID
	})
	return result
}

// endsLater reports whether a is valid longer than b (no expiry is longest).
func endsLater(a, b Qualification) bool {
	switch {
	case a.ExpiryDate == nil && b.ExpiryDate == nil:
		return a.IssuedDate.After(b.IssuedDate)
	case a.ExpiryDate == nil:
		return true
	case b.ExpiryDate == nil:
		return false
	}
	return a.ExpiryDate.After(*b.ExpiryDate)
}
