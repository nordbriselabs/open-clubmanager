package engine

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

func ruleOp(id, hlcStr string) op.Op {
	return op.Op{T: "group_qualification_rules", PK: map[string]any{"id": id}, HLC: hlcStr,
		Set: map[string]any{"id": id, "group_id": "g1", "type_id": "t1", "created_at": "2026-01-01T00:00:00.000Z"}}
}

// The schema that adds group_qualification_rules has an upcaster: ops of the
// previous version pass unchanged, and an op of that version naming the new
// table cannot come from an app of that version and is refused.
func TestUpcastGroupQualificationRules(t *testing.T) {
	from := groupQualificationRulesSchema - 1
	if upcasters[from] == nil {
		t.Fatalf("no upcaster from schema %d", from)
	}
	ts := "0000019a1b2c-0001"
	old := []op.Op{memberOp("m1", ts, 1)}
	got, err := upcasters[from](old)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []op.Op{memberOp("m1", ts, 1)}) {
		t.Errorf("upcast changed ops of schema %d: %+v", from, got)
	}
	if _, err := upcasters[from]([]op.Op{ruleOp("r1", ts)}); err == nil || !strings.Contains(err.Error(), "group_qualification_rules") {
		t.Errorf("rule op of schema %d: %v", from, err)
	}
	// Ops of every older schema pass the whole chain unchanged, but a rule op
	// of any older schema is refused.
	for v := 1; v < groupQualificationRulesSchema; v++ {
		got, err := upcastOps(v, []op.Op{memberOp("m1", ts, 1)})
		if err != nil || !reflect.DeepEqual(got, []op.Op{memberOp("m1", ts, 1)}) {
			t.Errorf("member op of schema %d: %+v, %v", v, got, err)
		}
		if _, err := upcastOps(v, []op.Op{ruleOp("r1", ts)}); err == nil || !strings.Contains(err.Error(), "group_qualification_rules") {
			t.Errorf("rule op of schema %d: %v", v, err)
		}
	}
	// The same op is valid from the schema that adds the table on.
	if got, err := upcastOps(groupQualificationRulesSchema, []op.Op{ruleOp("r1", ts)}); err != nil || len(got) != 1 {
		t.Errorf("rule op of schema %d: %+v, %v", groupQualificationRulesSchema, got, err)
	}
}

// A segment of any older schema that names the new table is rejected.
func TestApplyOldSchemaSegmentWithRule(t *testing.T) {
	t.Parallel()
	ts := "0000019a1b2c-0001"
	for v := 1; v < groupQualificationRulesSchema; v++ {
		mem := transport.NewMemory()
		a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
		a.create()
		a.admit(w, acl.RoleBoard)
		a.admit(r, acl.RoleBoard)
		syncAll(a, w, r)

		mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
			w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: v, ops: []op.Op{ruleOp("r1", ts)}}))
		for range DefaultMaxAttempts + 1 {
			r.sync()
		}
		if st, _ := r.stream(w.dev.ID, db.ScopeMembersCore); st != StatusQuarantined {
			t.Errorf("schema %d: status %s, want %s", v, st, StatusQuarantined)
		}
		if n := r.count(`SELECT COUNT(*) FROM group_qualification_rules`); n != 0 {
			t.Errorf("schema %d: %d rules applied", v, n)
		}
	}
}

// A rule created on one device reaches the others, and so does its deletion.
func TestQualificationRuleSyncs(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)

	group, err := a.store.CreateNamed(ctx, store.Groups, "Jugend")
	if err != nil {
		t.Fatal(err)
	}
	typ, err := a.store.CreateQualificationType(ctx, store.QualificationTypeInput{Name: "Trainerlizenz"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := a.store.CreateQualificationRule(ctx, group.ID, typ.ID)
	if err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	if n := b.count(`SELECT COUNT(*) FROM group_qualification_rules WHERE id = ? AND group_id = ? AND type_id = ? AND deleted_at IS NULL`,
		id, group.ID, typ.ID); n != 1 {
		t.Fatalf("b has %d live rules", n)
	}
	if err := b.store.DeleteQualificationRule(ctx, id); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	if n := a.count(`SELECT COUNT(*) FROM group_qualification_rules WHERE deleted_at IS NULL`); n != 0 {
		t.Errorf("a has %d live rules after the deletion on b", n)
	}
}
