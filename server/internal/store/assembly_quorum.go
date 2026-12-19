package store

import (
	"context"
	"errors"
)

// Kinds of quorum of an assembly (column assemblies.quorum_kind).
const (
	// QuorumNone: the meeting has a quorum whoever is present.
	QuorumNone = "none"
	// QuorumPercent: at least Value percent of the members entitled to vote,
	// rounded up, must be present.
	QuorumPercent = "percent"
	// QuorumCount: at least Value members entitled to vote must be present.
	QuorumCount = "count"
)

// MaxQuorumCount is the largest valid quorum of kind count.
const MaxQuorumCount = 100000

// ErrInvalidQuorum is returned when a quorum to store is not Valid.
var ErrInvalidQuorum = errors.New("invalid quorum")

// Quorum is how many members entitled to vote must be present for an
// assembly to have a quorum. The app only computes with these values; it
// does not check them against the club's statutes.
type Quorum struct {
	Kind  string
	Value int
}

// Valid reports whether q is a quorum the store accepts: kind none with
// value 0, percent with 1 to 100, or count with 1 to MaxQuorumCount.
func (q Quorum) Valid() bool {
	switch q.Kind {
	case QuorumNone:
		return q.Value == 0
	case QuorumPercent:
		return q.Value >= 1 && q.Value <= 100
	case QuorumCount:
		return q.Value >= 1 && q.Value <= MaxQuorumCount
	}
	return false
}

// Required returns how many of total members entitled to vote must be
// present: a percentage is rounded up to the next whole member, a count is
// taken as it is (also when it exceeds total), and no quorum needs nobody.
func (q Quorum) Required(total int) int {
	switch q.Kind {
	case QuorumPercent:
		return (total*q.Value + 99) / 100
	case QuorumCount:
		return q.Value
	}
	return 0
}

// readQuorum returns the quorum of an assembly row from the raw column
// values. Rows also arrive through sync from other devices, so a pair that is
// not Valid reads as no quorum and never breaks reading the assemblies.
func readQuorum(kind, value any) Quorum {
	k, ok := kind.(string)
	n, ok2 := value.(int64)
	if !ok || !ok2 || n < 0 || n > MaxQuorumCount {
		return Quorum{Kind: QuorumNone}
	}
	q := Quorum{Kind: k, Value: int(n)}
	if !q.Valid() {
		return Quorum{Kind: QuorumNone}
	}
	return q
}

// PresentMembers returns the ids of the live members recorded present at
// the assembly on its day (event_attendance; occurrence date a.Day()).
func (s *Store) PresentMembers(ctx context.Context, a Assembly) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.member_id FROM event_attendance a
		JOIN members m ON m.id = a.member_id AND m.deleted_at IS NULL
		WHERE a.event_id = ? AND a.occurrence_date = ? AND a.status = ? AND a.deleted_at IS NULL`,
		a.Event.ID, a.Day().Format(DateLayout), AttendancePresent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	present := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		present[id] = true
	}
	return present, rows.Err()
}
