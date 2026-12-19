package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// A new assembly has no quorum, also in its insert op. UpdateAssembly sets
// kind and value together and leaves the other details alone.
func TestAssemblyQuorum(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.GetAssembly(ctx, ev.ID)
	if err != nil || a.Quorum != (Quorum{Kind: QuorumNone}) {
		t.Fatalf("new assembly = %+v, %v", a, err)
	}
	var kind sql.NullString
	var value sql.NullInt64
	if err := conn.QueryRow(`SELECT json_extract(op, '$.set.quorum_kind'), json_extract(op, '$.set.quorum_value')
		FROM sync_outbox WHERE json_extract(op, '$.t') = 'assemblies'`).Scan(&kind, &value); err != nil {
		t.Fatal(err)
	}
	if kind.String != QuorumNone || !value.Valid || value.Int64 != 0 {
		t.Errorf("insert op carries quorum %v/%v", kind, value)
	}

	q := Quorum{Kind: QuorumPercent, Value: 50}
	if a, err = s.UpdateAssembly(ctx, ev.ID, AssemblyUpdate{Quorum: &q}); err != nil {
		t.Fatal(err)
	}
	if a.Quorum != q || a.NoticeDays != DefaultNoticeDays || a.VotingMinAge != DefaultVotingMinAge {
		t.Errorf("after setting the quorum: %+v", a)
	}
	age := 18
	if a, err = s.UpdateAssembly(ctx, ev.ID, AssemblyUpdate{VotingMinAge: &age}); err != nil || a.Quorum != q {
		t.Errorf("after setting the age: %+v, %v", a, err)
	}
	list, err := s.ListAssemblies(ctx)
	if err != nil || len(list) != 1 || list[0].Quorum != q {
		t.Errorf("list = %+v, %v", list, err)
	}

	// An invalid quorum is refused and changes nothing, not even the other
	// details of the same update.
	days := 30
	for _, bad := range []Quorum{{Kind: "half", Value: 50}, {Kind: QuorumPercent, Value: 0}, {Kind: QuorumPercent, Value: 101},
		{Kind: QuorumCount, Value: 0}, {Kind: QuorumCount, Value: MaxQuorumCount + 1}, {Kind: QuorumNone, Value: 3}} {
		if _, err := s.UpdateAssembly(ctx, ev.ID, AssemblyUpdate{NoticeDays: &days, Quorum: &bad}); !errors.Is(err, ErrInvalidQuorum) {
			t.Errorf("UpdateAssembly(%+v) = %v, want ErrInvalidQuorum", bad, err)
		}
	}
	if a, err := s.GetAssembly(ctx, ev.ID); err != nil || a.Quorum != q || a.NoticeDays != DefaultNoticeDays {
		t.Errorf("after refused updates: %+v, %v", a, err)
	}
	if _, err := s.UpdateAssembly(ctx, "missing", AssemblyUpdate{Quorum: &q}); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateAssembly(missing) = %v, want ErrNotFound", err)
	}
}

// Valid quorums and the number of present members entitled to vote they
// need: a percentage is rounded up.
func TestQuorumRequired(t *testing.T) {
	cases := []struct {
		q           Quorum
		total, want int
	}{
		{Quorum{Kind: QuorumNone}, 120, 0},
		{Quorum{Kind: QuorumPercent, Value: 50}, 10, 5},
		// 4.5 rounds up to 5.
		{Quorum{Kind: QuorumPercent, Value: 50}, 9, 5},
		// 0.99 rounds up to 1, 1.02 up to 2.
		{Quorum{Kind: QuorumPercent, Value: 33}, 3, 1},
		{Quorum{Kind: QuorumPercent, Value: 34}, 3, 2},
		// Exactly 30: nothing to round.
		{Quorum{Kind: QuorumPercent, Value: 25}, 120, 30},
		{Quorum{Kind: QuorumPercent, Value: 25}, 121, 31},
		{Quorum{Kind: QuorumPercent, Value: 1}, 1, 1},
		{Quorum{Kind: QuorumPercent, Value: 1}, 250, 3},
		{Quorum{Kind: QuorumPercent, Value: 100}, 7, 7},
		{Quorum{Kind: QuorumPercent, Value: 100}, 0, 0},
		{Quorum{Kind: QuorumPercent, Value: 50}, 0, 0},
		{Quorum{Kind: QuorumCount, Value: 15}, 0, 15},
		{Quorum{Kind: QuorumCount, Value: 15}, 400, 15},
		{Quorum{Kind: QuorumCount, Value: MaxQuorumCount}, 3, MaxQuorumCount},
	}
	for _, c := range cases {
		if !c.q.Valid() {
			t.Errorf("%+v is not valid", c.q)
		}
		if got := c.q.Required(c.total); got != c.want {
			t.Errorf("%+v of %d: required %d, want %d", c.q, c.total, got, c.want)
		}
	}
	for _, bad := range []Quorum{{}, {Kind: "half"}, {Kind: QuorumNone, Value: 1}, {Kind: QuorumNone, Value: -1},
		{Kind: QuorumPercent}, {Kind: QuorumPercent, Value: -5}, {Kind: QuorumPercent, Value: 101},
		{Kind: QuorumCount}, {Kind: QuorumCount, Value: -1}, {Kind: QuorumCount, Value: MaxQuorumCount + 1}} {
		if bad.Valid() {
			t.Errorf("%+v is valid", bad)
		}
	}
}

// A quorum written by a sync apply from another device skips the store's
// checks. An invalid pair reads as no quorum, and reading still works.
func TestAssemblyQuorumFromSync(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	none := Quorum{Kind: QuorumNone}
	cases := []struct {
		kind, value any
		want        Quorum
	}{
		{"percent", 50, Quorum{Kind: QuorumPercent, Value: 50}},
		{"count", 12, Quorum{Kind: QuorumCount, Value: 12}},
		{"none", 0, none},
		{"none", 12, none},
		{"percent", 0, none},
		{"percent", 150, none},
		{"count", -3, none},
		{"count", int64(1) << 40, none},
		{"count", 2.5, none},
		// The INTEGER column stores numeric text as an integer.
		{"count", "12", Quorum{Kind: QuorumCount, Value: 12}},
		{"count", "zwölf", none},
		{"PERCENT", 50, none},
		{"unknown", 50, none},
		{42, 50, none},
		{[]byte("percent"), 50, none},
	}
	for _, c := range cases {
		if _, err := conn.Exec(`UPDATE assemblies SET quorum_kind = ?, quorum_value = ? WHERE event_id = ?`, c.kind, c.value, ev.ID); err != nil {
			t.Fatal(err)
		}
		a, err := s.GetAssembly(ctx, ev.ID)
		if err != nil || a.Quorum != c.want {
			t.Errorf("get with %v/%v: %+v, %v; want %+v", c.kind, c.value, a.Quorum, err, c.want)
		}
		list, err := s.ListAssemblies(ctx)
		if err != nil || len(list) != 1 || list[0].Quorum != c.want {
			t.Errorf("list with %v/%v: %+v, %v", c.kind, c.value, list, err)
		}
	}
}

// PresentMembers returns the live members recorded present on the day of the
// assembly, not those excused, cleared, deleted or recorded on another day.
func TestAssemblyPresentMembers(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for i, name := range []string{"Anna", "Bert", "Cleo", "Dora", "Emil"} {
		m, err := s.CreateMember(ctx, MemberInput{Number: i + 1, FirstName: name, LastName: "Test"})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = m.ID
	}
	a, err := s.GetAssembly(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.PresentMembers(ctx, a)
	if err != nil || len(got) != 0 {
		t.Fatalf("before recording: %v, %v", got, err)
	}
	present, excused := AttendancePresent, AttendanceExcused
	if err := s.SetAttendance(ctx, ev.ID, a.Day(), []AttendanceEntry{
		{MemberID: ids["Anna"], Status: &present}, {MemberID: ids["Bert"], Status: &excused},
		{MemberID: ids["Cleo"], Status: &present}, {MemberID: ids["Dora"], Status: &present},
		{MemberID: ids["Emil"], Status: &present},
	}); err != nil {
		t.Fatal(err)
	}
	// Cleared again, and a member deleted after being recorded.
	if err := s.SetAttendance(ctx, ev.ID, a.Day(), []AttendanceEntry{{MemberID: ids["Cleo"], Status: nil}}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE members SET deleted_at = '2026-03-01T00:00:00.000Z' WHERE id = ?`, ids["Dora"]); err != nil {
		t.Fatal(err)
	}
	// A record on another day (e.g. from before the meeting was moved) does
	// not count.
	if _, err := conn.Exec(`INSERT INTO event_attendance (event_id, occurrence_date, member_id, status) VALUES (?, '2026-03-21', ?, 'present')`,
		ev.ID, ids["Bert"]); err != nil {
		t.Fatal(err)
	}
	got, err = s.PresentMembers(ctx, a)
	if err != nil || len(got) != 2 || !got[ids["Anna"]] || !got[ids["Emil"]] {
		t.Errorf("present = %v, %v; want Anna and Emil", got, err)
	}
}
