package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"
)

// Notes of qualifications whose type stores only the inspection date. They were
// written before the type was changed, here or on another device. Only a person
// removes them, never a sync.

var (
	// ErrNotesUndecided is returned when a type with notes would become
	// inspection-only without a NotesDecision. Nothing is written then.
	ErrNotesUndecided = errors.New("the qualification type has notes nobody decided about")
	// ErrNotesChanged is returned when the notes to remove are not the ones that
	// were shown, or their type allows notes again. Nothing is written then.
	ErrNotesChanged = errors.New("the notes of the qualification type were changed in the meantime")
)

// NotesDecision says what happens to the stored notes of a type.
type NotesDecision string

// Decisions about notes. NotesUndecided is refused if it would leave notes of a
// type that becomes inspection-only.
const (
	NotesUndecided NotesDecision = ""
	NotesKeep      NotesDecision = "keep"
	NotesRemove    NotesDecision = "remove"
)

// QualificationNote is the note of a live qualification. Its member may have
// left the club or be deleted.
type QualificationNote struct {
	QualificationID string
	Member          MemberRef
	// IssuedDate is nil if the stored date cannot be read.
	IssuedDate *time.Time
	Note       string
}

// hasNote selects the live qualifications with a note.
const hasNote = `deleted_at IS NULL AND note IS NOT NULL AND note <> ''`

// QualificationNotes returns every note of a live type ordered by member and
// date, also those Qualifications leaves out: of replaced qualifications and of
// former members. version identifies exactly these notes
// (QualificationTypeInput.NotesVersion). Who has it can check a guessed note
// against it, so it goes only to logins that may read the notes.
func (s *Store) QualificationNotes(ctx context.Context, typeID string) (notes []QualificationNote, version string, err error) {
	if _, err := s.getQualType(ctx, typeID); err != nil {
		return nil, "", err
	}
	return qualificationNotes(ctx, s.db, typeID)
}

func qualificationNotes(ctx context.Context, q queryer, typeID string) ([]QualificationNote, string, error) {
	rows, err := q.QueryContext(ctx, `SELECT q.id, q.issued_date, q.note, q.member_id, m.number, m.first_name, m.last_name
		FROM (SELECT * FROM member_qualifications WHERE type_id = ? AND `+hasNote+`) q
		LEFT JOIN members m ON m.id = q.member_id
		ORDER BY m.last_name, m.first_name, q.member_id, q.issued_date, q.id`, typeID)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	notes := []QualificationNote{}
	for rows.Next() {
		var n QualificationNote
		var issued, first, last sql.NullString
		var number any // another device can store text
		if err := rows.Scan(&n.QualificationID, &issued, &n.Note, &n.Member.ID, &number, &first, &last); err != nil {
			return nil, "", err
		}
		if v, ok := number.(int64); ok {
			n.Member.Number = int(v)
		}
		n.Member.FirstName, n.Member.LastName = first.String, last.String
		n.IssuedDate = nullTime(issued)
		notes = append(notes, n)
	}
	return notes, notesVersion(typeID, notes), rows.Err()
}

// notesVersion identifies the notes of a type: the text of each and the
// qualification it belongs to. Their order does not count.
func notesVersion(typeID string, notes []QualificationNote) string {
	text := make(map[string]string, len(notes))
	ids := make([]string, 0, len(notes))
	for _, n := range notes {
		text[n.QualificationID] = n.Note
		ids = append(ids, n.QualificationID)
	}
	sort.Strings(ids)
	h := newVersionHash()
	h.add(typeID)
	for _, id := range ids {
		h.add(id)
		h.add(text[id])
	}
	return h.token()
}

// countStoredNotes sets StoredNotes of the inspection-only types.
func (s *Store) countStoredNotes(ctx context.Context, types []QualificationType) error {
	rows, err := s.db.QueryContext(ctx, `SELECT type_id, COUNT(*) FROM member_qualifications WHERE `+hasNote+` GROUP BY type_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return err
		}
		counts[id] = n
	}
	for i := range types {
		if types[i].InspectionOnly {
			types[i].StoredNotes = counts[types[i].ID]
		}
	}
	return rows.Err()
}

// decideNotes carries out the decision of in about the notes of a type, which
// is stored with the type: as stored before, as in after the change.
func (w *writer) decideNotes(typeID string, stored, in QualificationTypeInput) error {
	becomesInspectionOnly := in.InspectionOnly && !stored.InspectionOnly
	if in.Notes != NotesRemove && !(in.Notes == NotesUndecided && becomesInspectionOnly) {
		return nil
	}
	notes, version, err := qualificationNotes(w.ctx, w.Tx, typeID)
	if err != nil {
		return err
	}
	if in.Notes == NotesUndecided {
		if len(notes) > 0 {
			return ErrNotesUndecided
		}
		return nil
	}
	if !in.InspectionOnly || version != in.NotesVersion {
		return ErrNotesChanged
	}
	_, err = w.update("member_qualifications", `type_id = ? AND `+hasNote, []any{typeID}, row{"note": nil})
	return err
}
