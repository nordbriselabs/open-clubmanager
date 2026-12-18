package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// ruleFixture creates the group "Jugend" with three members and the types
// "Trainerlizenz" (4 years) and "Erste Hilfe" (2 years).
type ruleFixture struct {
	s                *Store
	group            NamedEntity
	licence, aid     QualificationType
	anna, ben, carla Member
}

func newRuleFixture(t *testing.T) ruleFixture {
	t.Helper()
	ctx := context.Background()
	s, _ := newTestStore(t)
	f := ruleFixture{s: s}
	var err error
	if f.group, err = s.CreateNamed(ctx, Groups, "Jugend"); err != nil {
		t.Fatal(err)
	}
	if f.licence, err = s.CreateQualificationType(ctx, QualificationTypeInput{Name: "Trainerlizenz", ValidityMonths: ptr(48)}); err != nil {
		t.Fatal(err)
	}
	if f.aid, err = s.CreateQualificationType(ctx, QualificationTypeInput{Name: "Erste Hilfe", ValidityMonths: ptr(24)}); err != nil {
		t.Fatal(err)
	}
	groups := []string{f.group.ID}
	for i, m := range []*Member{&f.anna, &f.ben, &f.carla} {
		if *m, err = s.CreateMember(ctx, MemberInput{Number: i + 1, FirstName: "M", LastName: string(rune('A' + i)), GroupIDs: &groups}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f ruleFixture) qualify(t *testing.T, member Member, typ QualificationType, issued time.Time) {
	t.Helper()
	if _, err := f.s.CreateQualification(context.Background(), member.ID, QualificationInput{TypeID: typ.ID, IssuedDate: issued}); err != nil {
		t.Fatal(err)
	}
}

func (f ruleFixture) rule(t *testing.T, now time.Time, id string) QualificationRule {
	t.Helper()
	rules, err := f.s.QualificationRules(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("rule %s not listed: %+v", id, rules)
	return QualificationRule{}
}

func TestQualificationRuleEvaluation(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	f := newRuleFixture(t)
	id, err := f.s.CreateQualificationRule(ctx, f.group.ID, f.licence.ID)
	if err != nil {
		t.Fatal(err)
	}

	// No member of the group holds the licence.
	if r := f.rule(t, now, id); r.Status != RuleMissing || r.Holders != 0 || r.Group.Name != "Jugend" || r.Type.Name != "Trainerlizenz" {
		t.Errorf("no holder: %+v", r)
	}

	// Only an expired licence (issued 2021, valid until 2025).
	f.qualify(t, f.anna, f.licence, time.Date(2021, 1, 10, 0, 0, 0, 0, time.UTC))
	if r := f.rule(t, now, id); r.Status != RuleExpired || r.Holders != 0 {
		t.Errorf("expired only: %+v", r)
	}

	// A valid licence of another member of the group fulfils the rule.
	f.qualify(t, f.ben, f.licence, time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC))
	if r := f.rule(t, now, id); r.Status != RuleMet || r.Holders != 1 {
		t.Errorf("valid holder: %+v", r)
	}
	// A licence that expires today still counts.
	if r := f.rule(t, time.Date(2029, 3, 1, 23, 0, 0, 0, time.UTC), id); r.Status != RuleMet {
		t.Errorf("expires today: %+v", r)
	}
	if r := f.rule(t, time.Date(2029, 3, 2, 0, 0, 0, 0, time.UTC), id); r.Status != RuleExpired {
		t.Errorf("expired yesterday: %+v", r)
	}

	// A different qualification does not count.
	f.qualify(t, f.carla, f.aid, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if r := f.rule(t, now, id); r.Holders != 1 {
		t.Errorf("other type counted: %+v", r)
	}

	// Leaving the group, leaving the club and deletion end the coverage.
	if err := f.s.SetNamedMembers(ctx, Groups, f.group.ID, []string{f.anna.ID, f.carla.ID}); err != nil {
		t.Fatal(err)
	}
	if r := f.rule(t, now, id); r.Status != RuleExpired {
		t.Errorf("holder left the group: %+v", r)
	}
	groups := []string{f.group.ID}
	if _, err := f.s.UpdateMember(ctx, f.ben.ID, MemberInput{Number: 2, FirstName: "M", LastName: "B", GroupIDs: &groups,
		ExitDate: date("2026-05-31")}); err != nil {
		t.Fatal(err)
	}
	if r := f.rule(t, now, id); r.Status != RuleExpired || r.Holders != 0 {
		t.Errorf("holder left the club: %+v", r)
	}
	if err := f.s.DeleteMember(ctx, f.anna.ID); err != nil {
		t.Fatal(err)
	}
	if r := f.rule(t, now, id); r.Status != RuleMissing {
		t.Errorf("only holder deleted: %+v", r)
	}
}

func TestQualificationRulesOrder(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	f := newRuleFixture(t)
	other, err := f.s.CreateNamed(ctx, Groups, "Aktive")
	if err != nil {
		t.Fatal(err)
	}
	met, _ := f.s.CreateQualificationRule(ctx, f.group.ID, f.aid.ID)
	missing, _ := f.s.CreateQualificationRule(ctx, f.group.ID, f.licence.ID)
	empty, _ := f.s.CreateQualificationRule(ctx, other.ID, f.licence.ID)
	f.qualify(t, f.anna, f.aid, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	rules, err := f.s.QualificationRules(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	// Unmet rules first, then by group and type name.
	want := []string{empty, missing, met}
	if len(rules) != len(want) {
		t.Fatalf("got %d rules: %+v", len(rules), rules)
	}
	for i, id := range want {
		if rules[i].ID != id {
			t.Errorf("rule %d = %s/%s, want %s", i, rules[i].Group.Name, rules[i].Type.Name, id)
		}
	}
}

func TestQualificationRuleWrites(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	f := newRuleFixture(t)

	if _, err := f.s.CreateQualificationRule(ctx, "no-such-group", f.licence.ID); !errors.Is(err, ErrInvalidReference) {
		t.Errorf("unknown group: %v, want ErrInvalidReference", err)
	}
	if _, err := f.s.CreateQualificationRule(ctx, f.group.ID, "no-such-type"); !errors.Is(err, ErrInvalidReference) {
		t.Errorf("unknown type: %v, want ErrInvalidReference", err)
	}
	id, err := f.s.CreateQualificationRule(ctx, f.group.ID, f.licence.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateQualificationRule(ctx, f.group.ID, f.licence.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate rule: %v, want ErrConflict", err)
	}
	if err := f.s.DeleteQualificationRule(ctx, "no-such-rule"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete unknown: %v, want ErrNotFound", err)
	}
	if err := f.s.DeleteQualificationRule(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := f.s.DeleteQualificationRule(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice: %v, want ErrNotFound", err)
	}
	// A deleted rule no longer blocks a new one.
	if _, err := f.s.CreateQualificationRule(ctx, f.group.ID, f.licence.ID); err != nil {
		t.Errorf("re-create after delete: %v", err)
	}

	// Deleting the type or the group deletes their rules.
	if _, err := f.s.CreateQualificationRule(ctx, f.group.ID, f.aid.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.DeleteQualificationType(ctx, f.licence.ID); err != nil {
		t.Fatal(err)
	}
	if rules, _ := f.s.QualificationRules(ctx, now); len(rules) != 1 || rules[0].Type.ID != f.aid.ID {
		t.Errorf("after deleting the type: %+v", rules)
	}
	if err := f.s.DeleteNamed(ctx, Groups, f.group.ID); err != nil {
		t.Fatal(err)
	}
	if rules, _ := f.s.QualificationRules(ctx, now); len(rules) != 0 {
		t.Errorf("after deleting the group: %+v", rules)
	}
	var live int
	if err := f.s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_qualification_rules WHERE deleted_at IS NULL`).Scan(&live); err != nil || live != 0 {
		t.Errorf("live rules left: %d, %v", live, err)
	}
	// Rules for a deleted group or type cannot be created.
	if _, err := f.s.CreateQualificationRule(ctx, f.group.ID, f.aid.ID); !errors.Is(err, ErrInvalidReference) {
		t.Errorf("deleted group: %v, want ErrInvalidReference", err)
	}
}

// QualificationRule loads one rule with its status, like QualificationRules
// lists it, and reports deleted rules and rules of deleted types as missing.
func TestQualificationRuleByID(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	f := newRuleFixture(t)
	f.qualify(t, f.anna, f.licence, now.AddDate(-1, 0, 0))
	met, err := f.s.CreateQualificationRule(ctx, f.group.ID, f.licence.ID)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := f.s.CreateQualificationRule(ctx, f.group.ID, f.aid.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{met, missing} {
		got, err := f.s.QualificationRule(ctx, id, now)
		if err != nil {
			t.Fatal(err)
		}
		if want := f.rule(t, now, id); !reflect.DeepEqual(got, want) {
			t.Errorf("rule %s = %+v, want %+v", id, got, want)
		}
	}
	if got, _ := f.s.QualificationRule(ctx, met, now); got.Status != RuleMet || got.Holders != 1 || got.Group.Name != "Jugend" {
		t.Errorf("met rule: %+v", got)
	}

	if _, err := f.s.QualificationRule(ctx, "no-such-rule", now); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown rule: %v, want ErrNotFound", err)
	}
	if err := f.s.DeleteQualificationRule(ctx, missing); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.QualificationRule(ctx, missing, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted rule: %v, want ErrNotFound", err)
	}
	if err := f.s.DeleteQualificationType(ctx, f.licence.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.QualificationRule(ctx, met, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("rule of a deleted type: %v, want ErrNotFound", err)
	}
}

// Rules are synced in members.core: creating and deleting one goes to the outbox.
func TestQualificationRuleWritesAreSynced(t *testing.T) {
	ctx := context.Background()
	f := newRuleFixture(t)
	clearOutbox(t, f.s.db)
	id, err := f.s.CreateQualificationRule(ctx, f.group.ID, f.licence.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.DeleteQualificationRule(ctx, id); err != nil {
		t.Fatal(err)
	}
	ops := opsFor(readOutbox(t, f.s.db), "group_qualification_rules")
	if len(ops) != 2 || ops[0].scope != "members.core" || ops[1].op.Set["deleted_at"] == nil {
		t.Fatalf("outbox: %+v", ops)
	}
}
