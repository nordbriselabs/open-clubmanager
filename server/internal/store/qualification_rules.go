package store

import (
	"context"
	"database/sql"
	"sort"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Statuses of a qualification rule.
const (
	// RuleMet: at least one current member of the group holds a qualification
	// of the type that has not expired.
	RuleMet = "met"
	// RuleExpired: members of the group hold the qualification, but all of
	// them only an expired one.
	RuleExpired = "expired"
	// RuleMissing: no current member of the group holds the qualification.
	RuleMissing = "missing"
)

// QualificationRule requires at least one member of a group with a valid
// qualification of a type.
type QualificationRule struct {
	ID    string
	Group NamedEntity
	Type  QualificationType
	// Status is RuleMet, RuleExpired or RuleMissing as of the query.
	Status string
	// Holders counts the current members of the group whose qualification of
	// the type has not expired.
	Holders int
}

// QualificationRules returns the live rules of live groups and types with
// their status as of now: unmet rules first, then by group and type name.
func (s *Store) QualificationRules(ctx context.Context, now time.Time) ([]QualificationRule, error) {
	return s.qualificationRules(ctx, now, "")
}

// QualificationRule returns one live rule of a live group and type with its
// status as of now, or ErrNotFound.
func (s *Store) QualificationRule(ctx context.Context, id string, now time.Time) (QualificationRule, error) {
	rules, err := s.qualificationRules(ctx, now, id)
	if err != nil {
		return QualificationRule{}, err
	}
	if len(rules) == 0 {
		return QualificationRule{}, ErrNotFound
	}
	return rules[0], nil
}

// qualificationRules evaluates all rules, or only the rule id if it is set.
func (s *Store) qualificationRules(ctx context.Context, now time.Time, id string) ([]QualificationRule, error) {
	rules, err := s.listQualificationRules(ctx, id)
	if err != nil || len(rules) == 0 {
		return rules, err
	}
	members, err := s.groupMembers(ctx)
	if err != nil {
		return nil, err
	}
	quals, err := s.Qualifications(ctx, now, 0)
	if err != nil {
		return nil, err
	}
	return evaluateQualificationRules(rules, members, quals), nil
}

func (s *Store) listQualificationRules(ctx context.Context, id string) ([]QualificationRule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, g.id, g.name, t.id, t.name, t.validity_months, t.inspection_only
		FROM group_qualification_rules r
		JOIN groups g ON g.id = r.group_id AND g.deleted_at IS NULL
		JOIN qualification_types t ON t.id = r.type_id AND t.deleted_at IS NULL
		WHERE r.deleted_at IS NULL AND (? = '' OR r.id = ?)`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []QualificationRule{}
	for rows.Next() {
		var r QualificationRule
		var months sql.NullInt64
		var inspection int
		if err := rows.Scan(&r.ID, &r.Group.ID, &r.Group.Name, &r.Type.ID, &r.Type.Name, &months, &inspection); err != nil {
			return nil, err
		}
		if months.Valid {
			v := int(months.Int64)
			r.Type.ValidityMonths = &v
		}
		r.Type.InspectionOnly = inspection != 0
		result = append(result, r)
	}
	return result, rows.Err()
}

// groupMembers maps each group id to the ids of its live members.
func (s *Store) groupMembers(ctx context.Context) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT l.group_id, l.member_id FROM member_groups l
		JOIN members m ON m.id = l.member_id AND m.deleted_at IS NULL
		WHERE l.deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string][]string{}
	for rows.Next() {
		var group, member string
		if err := rows.Scan(&group, &member); err != nil {
			return nil, err
		}
		result[group] = append(result[group], member)
	}
	return result, rows.Err()
}

// evaluateQualificationRules sets status and holders of each rule from the
// members per group and the current qualifications (one per member and type,
// of current members only, see Qualifications).
func evaluateQualificationRules(rules []QualificationRule, members map[string][]string, quals []Qualification) []QualificationRule {
	type key struct{ member, typ string }
	status := make(map[key]string, len(quals))
	for _, q := range quals {
		status[key{q.Member.ID, q.Type.ID}] = q.Status
	}
	for i := range rules {
		r := &rules[i]
		expired := false
		r.Holders = 0
		for _, m := range members[r.Group.ID] {
			switch status[key{m, r.Type.ID}] {
			case QualValid, QualExpiring:
				r.Holders++
			case QualExpired:
				expired = true
			}
		}
		switch {
		case r.Holders > 0:
			r.Status = RuleMet
		case expired:
			r.Status = RuleExpired
		default:
			r.Status = RuleMissing
		}
	}
	sort.SliceStable(rules, func(i, j int) bool {
		a, b := rules[i], rules[j]
		if (a.Status == RuleMet) != (b.Status == RuleMet) {
			return b.Status == RuleMet
		}
		if a.Group.Name != b.Group.Name {
			return a.Group.Name < b.Group.Name
		}
		if a.Type.Name != b.Type.Name {
			return a.Type.Name < b.Type.Name
		}
		return a.ID < b.ID
	})
	return rules
}

// CreateQualificationRule adds a rule for a live group and a live type. A
// group has at most one live rule per type.
func (s *Store) CreateQualificationRule(ctx context.Context, groupID, typeID string) (string, error) {
	id := db.NewID()
	err := s.inWriteTx(ctx, func(w *writer) error {
		for _, ref := range []struct{ table, id string }{{"groups", groupID}, {"qualification_types", typeID}} {
			live, err := w.exists(`SELECT 1 FROM `+ref.table+` WHERE id = ? AND deleted_at IS NULL`, ref.id)
			if err != nil {
				return err
			}
			if !live {
				return ErrInvalidReference
			}
		}
		dup, err := w.exists(`SELECT 1 FROM group_qualification_rules
			WHERE group_id = ? AND type_id = ? AND deleted_at IS NULL`, groupID, typeID)
		if err != nil {
			return err
		}
		if dup {
			return ErrConflict
		}
		return w.insert("group_qualification_rules", row{
			"id": id, "group_id": groupID, "type_id": typeID, "created_at": db.Now(),
		})
	})
	return id, err
}

// DeleteQualificationRule tombstones a rule.
func (s *Store) DeleteQualificationRule(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		return affected(w.update("group_qualification_rules", `id = ? AND deleted_at IS NULL`, []any{id}, row{"deleted_at": db.Now()}))
	})
}

// exists reports whether the query returns a row.
func (w *writer) exists(query string, args ...any) (bool, error) {
	var one int
	err := w.QueryRowContext(w.ctx, query, args...).Scan(&one)
	switch {
	case err == sql.ErrNoRows:
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}
