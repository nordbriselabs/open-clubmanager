package engine

import (
	"fmt"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// Compatibility of segments of every schema version (#385). The tests below
// write segments as an app of each older version would have written them,
// using only the tables, columns and values that version knew, and check
// that the current app applies them with the right result: the content is
// kept, and what the version did not know gets its default.
//
// Schema history (segment.SchemaVersion): 2 members.gender, 3
// tasks.linked_event_id, 4 group_qualification_rules, 5 assemblies with the
// event category assembly, 6 assemblies.voting_min_age, 7 quorum, 8
// assembly_resolutions, 9 purge ops, 10 tasks.linked_inventory_id, 11
// assembly_resolutions.election_role_id and election_member_id. Purge ops
// themselves are covered by purge_test.go; schema 9 segments here carry
// ordinary ops.

// compatOps returns the ops that an app of schema version v writes when a
// user enters the synthetic test data: everything that version supports. The
// HLCs ascend, as in every segment.
func compatOps(v int) []op.Op {
	n := 0
	next := func() string {
		n++
		return fmt.Sprintf("0000019a1b2c-%04x", n)
	}
	created := "2026-01-01T00:00:00.000Z"
	member := memberOp("m1", next(), 1)
	if v >= 2 {
		member.Set["gender"] = "female"
	}
	ops := []op.Op{
		member,
		{T: "groups", PK: map[string]any{"id": "g1"}, HLC: next(), Set: map[string]any{"id": "g1", "name": "Jugend", "created_at": created}},
		{T: "qualification_types", PK: map[string]any{"id": "q1"}, HLC: next(),
			Set: map[string]any{"id": "q1", "name": "Übungsleiter", "created_at": created}},
		eventOp("e1", next(), "meeting"),
	}
	task := op.Op{T: "tasks", PK: map[string]any{"id": "t1"}, HLC: next(),
		Set: map[string]any{"id": "t1", "title": "Zelt aufbauen", "status": "open", "recurrence": "none", "created_at": created}}
	if v >= 3 {
		task.Set["linked_event_id"] = "e1"
	}
	if v >= taskInventorySchema {
		// The item itself lives in the scope inventory; the link has no
		// foreign key and is applied without it.
		task.Set["linked_inventory_id"] = "i1"
	}
	ops = append(ops, task)
	if v >= groupQualificationRulesSchema {
		ops = append(ops, op.Op{T: "group_qualification_rules", PK: map[string]any{"id": "r1"}, HLC: next(),
			Set: map[string]any{"id": "r1", "group_id": "g1", "type_id": "q1", "created_at": created}})
	}
	if v >= assembliesSchema {
		ops = append(ops, eventOp("e2", next(), "assembly"))
		as := assemblyOp("e2", next())
		if v >= votingMinAgeSchema {
			as.Set["voting_min_age"] = int64(18)
		}
		if v >= quorumSchema {
			as.Set["quorum_kind"] = "count"
			as.Set["quorum_value"] = int64(7)
		}
		ops = append(ops, as, agendaOp("i1", "e2", next()))
	}
	if v >= resolutionsSchema {
		res := resolutionOp("res1", "i1", next())
		if v >= resolutionElectionSchema {
			// Role and member have no foreign key and are applied without
			// them.
			res.Set["election_role_id"], res.Set["election_member_id"] = "role1", "m1"
		}
		ops = append(ops, res)
	}
	return ops
}

// compatReader returns a club of three devices in which w writes and r reads.
func compatReader(t *testing.T) (mem *transport.Memory, w, r *node) {
	t.Helper()
	mem = transport.NewMemory()
	a := newNode(t, "a", mem)
	w, r = newNode(t, "w", mem), newNode(t, "r", mem)
	a.create()
	a.admit(w, acl.RoleBoard)
	a.admit(r, acl.RoleBoard)
	syncAll(a, w, r)
	return mem, w, r
}

// checkCompatState checks that r holds the data of compatOps(v), upgraded to
// the current schema: what version v did not know is missing or has its
// default.
func checkCompatState(t *testing.T, r *node, v int) {
	t.Helper()
	ifSince := func(since int, yes, no int) int {
		if v >= since {
			return yes
		}
		return no
	}
	checks := []struct {
		name  string
		query string
		want  int
	}{
		{"member", `SELECT COUNT(*) FROM members WHERE id = 'm1' AND number = 1 AND first_name = 'X' AND deleted_at IS NULL`, 1},
		{"member gender", `SELECT COUNT(*) FROM members WHERE id = 'm1' AND gender = 'female'`, ifSince(2, 1, 0)},
		{"member without gender", `SELECT COUNT(*) FROM members WHERE id = 'm1' AND gender IS NULL`, ifSince(2, 0, 1)},
		{"group", `SELECT COUNT(*) FROM groups WHERE id = 'g1' AND name = 'Jugend'`, 1},
		{"qualification type", `SELECT COUNT(*) FROM qualification_types WHERE id = 'q1' AND inspection_only = 0`, 1},
		{"meeting", `SELECT COUNT(*) FROM events WHERE id = 'e1' AND category = 'meeting'`, 1},
		{"task", `SELECT COUNT(*) FROM tasks WHERE id = 't1' AND title = 'Zelt aufbauen' AND status = 'open'`, 1},
		{"task link", `SELECT COUNT(*) FROM tasks WHERE id = 't1' AND linked_event_id = 'e1'`, ifSince(3, 1, 0)},
		{"task without link", `SELECT COUNT(*) FROM tasks WHERE id = 't1' AND linked_event_id IS NULL`, ifSince(3, 0, 1)},
		{"task item link", `SELECT COUNT(*) FROM tasks WHERE id = 't1' AND linked_inventory_id = 'i1'`, ifSince(taskInventorySchema, 1, 0)},
		{"task without item link", `SELECT COUNT(*) FROM tasks WHERE id = 't1' AND linked_inventory_id IS NULL`, ifSince(taskInventorySchema, 0, 1)},
		{"qualification rule", `SELECT COUNT(*) FROM group_qualification_rules WHERE id = 'r1' AND group_id = 'g1' AND type_id = 'q1'`,
			ifSince(groupQualificationRulesSchema, 1, 0)},
		{"assembly event", `SELECT COUNT(*) FROM events WHERE id = 'e2' AND category = 'assembly'`, ifSince(assembliesSchema, 1, 0)},
		{"assembly", `SELECT COUNT(*) FROM assemblies WHERE event_id = 'e2' AND notice_days = 14`, ifSince(assembliesSchema, 1, 0)},
		{"agenda item", `SELECT COUNT(*) FROM assembly_agenda_items WHERE id = 'i1' AND event_id = 'e2'`, ifSince(assembliesSchema, 1, 0)},
		{"minimum age", `SELECT COUNT(*) FROM assemblies WHERE event_id = 'e2' AND voting_min_age = 18`, ifSince(votingMinAgeSchema, 1, 0)},
		{"default minimum age", `SELECT COUNT(*) FROM assemblies WHERE event_id = 'e2' AND voting_min_age = 16`,
			ifSince(votingMinAgeSchema, 0, ifSince(assembliesSchema, 1, 0))},
		{"quorum", `SELECT COUNT(*) FROM assemblies WHERE event_id = 'e2' AND quorum_kind = 'count' AND quorum_value = 7`,
			ifSince(quorumSchema, 1, 0)},
		{"default quorum", `SELECT COUNT(*) FROM assemblies WHERE event_id = 'e2' AND quorum_kind = 'none' AND quorum_value = 0`,
			ifSince(quorumSchema, 0, ifSince(assembliesSchema, 1, 0))},
		{"resolution", `SELECT COUNT(*) FROM assembly_resolutions WHERE id = 'res1' AND agenda_item_id = 'i1' AND outcome = 'adopted' AND votes_yes = 20`,
			ifSince(resolutionsSchema, 1, 0)},
		{"election", `SELECT COUNT(*) FROM assembly_resolutions WHERE id = 'res1' AND election_role_id = 'role1' AND election_member_id = 'm1'`,
			ifSince(resolutionElectionSchema, 1, 0)},
		{"resolution without election", `SELECT COUNT(*) FROM assembly_resolutions WHERE id = 'res1' AND election_role_id IS NULL AND election_member_id IS NULL`,
			ifSince(resolutionElectionSchema, 0, ifSince(resolutionsSchema, 1, 0))},
	}
	for _, c := range checks {
		if got := r.count(c.query); got != c.want {
			t.Errorf("schema %d, %s: %d rows, want %d", v, c.name, got, c.want)
		}
	}
}

// streamDetail returns the status detail of w's stream on r, for messages.
func streamDetail(r, w *node) string {
	var detail string
	_ = r.conn.QueryRow(`SELECT COALESCE(detail, '') FROM sync_streams WHERE device_id = ? AND scope = ?`,
		w.dev.ID, db.ScopeMembersCore).Scan(&detail)
	return detail
}

// A segment of every schema version, from the first to the current one, is
// applied with all the data that version could write; what it did not know
// gets its default.
func TestApplySegmentOfEverySchemaVersion(t *testing.T) {
	t.Parallel()
	if segment.SchemaVersion != resolutionElectionSchema {
		t.Fatalf("SchemaVersion %d: add the new version to compatOps and checkCompatState", segment.SchemaVersion)
	}
	for v := 1; v <= segment.SchemaVersion; v++ {
		t.Run(fmt.Sprintf("schema %d", v), func(t *testing.T) {
			mem, w, r := compatReader(t)
			mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
				w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: v, ops: compatOps(v)}))
			r.sync()
			if st, seq := r.stream(w.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 1 {
				t.Fatalf("stream %s at seq %d (%s), want %s at 1", st, seq, streamDetail(r, w), StatusOK)
			}
			checkCompatState(t, r, v)
		})
	}
}

// An app updated through every version writes one stream whose segments
// carry rising schema versions. A device of the current version applies the
// whole stream, and each segment adds what its version introduced.
func TestApplyStreamThroughEverySchemaVersion(t *testing.T) {
	mem, w, r := compatReader(t)
	var prev *string
	for v := 1; v <= segment.SchemaVersion; v++ {
		// Each segment carries what changed in its version, with HLCs above
		// those of the segments before.
		hlcOf := func(i int) string { return fmt.Sprintf("%012x-%04x", int64(0x019a1b2c0000)+int64(v)<<16, i+1) }
		var ops []op.Op
		for _, o := range compatOps(v) {
			if v > 1 && !changedSince(o, compatOps(v-1)) {
				continue
			}
			o.HLC = hlcOf(len(ops))
			ops = append(ops, o)
		}
		if len(ops) == 0 {
			// A version without new data (purges): the app still writes
			// ordinary changes, here a comment on the member.
			ops = []op.Op{{T: "members", PK: map[string]any{"id": "m1"}, HLC: hlcOf(0),
				Set: map[string]any{"comment": fmt.Sprintf("schema %d", v)}}}
		}
		raw := w.craft(craft{scope: db.ScopeMembersCore, seq: uint64(v), prev: prev, schema: v, ops: ops})
		mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, uint64(v)), raw)
		f, err := segment.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		h := f.Hash()
		prev = &h
	}
	r.sync()
	if st, seq := r.stream(w.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != segment.SchemaVersion {
		t.Fatalf("stream %s at seq %d (%s), want %s at %d", st, seq, streamDetail(r, w), StatusOK, segment.SchemaVersion)
	}
	checkCompatState(t, r, segment.SchemaVersion)
	if n := r.count(`SELECT COUNT(*) FROM members WHERE id = 'm1' AND comment = ?`, fmt.Sprintf("schema %d", purgeSchema)); n != 1 {
		t.Errorf("change of the schema %d segment not applied", purgeSchema)
	}
}

// changedSince reports whether o differs from the op with the same table and
// primary key in before, or has none there.
func changedSince(o op.Op, before []op.Op) bool {
	for _, b := range before {
		if b.T != o.T || fmt.Sprint(b.PK) != fmt.Sprint(o.PK) {
			continue
		}
		return fmt.Sprint(b.Set) != fmt.Sprint(o.Set)
	}
	return true
}
