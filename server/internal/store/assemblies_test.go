package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func assemblyInput(title string) EventInput {
	start := time.Date(2026, 3, 20, 18, 0, 0, 0, time.UTC)
	return EventInput{Title: title, Category: EventAssembly, Start: start, End: start.Add(2 * time.Hour),
		TimeZone: "Europe/Berlin", Recurrence: RecurNone}
}

// setAgendaItem changes an agenda item to in.
func setAgendaItem(in AgendaItemInput) func(*AgendaItemInput) error {
	return func(stored *AgendaItemInput) error {
		*stored = in
		return nil
	}
}

func agendaTitles(a Assembly) []string {
	out := make([]string, len(a.Agenda))
	for i, it := range a.Agenda {
		out[i] = it.Title
	}
	return out
}

func outboxTables(t *testing.T, conn *sql.DB) map[string]int {
	t.Helper()
	rows, err := conn.Query(`SELECT json_extract(op, '$.t') FROM sync_outbox`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var tbl string
		if err := rows.Scan(&tbl); err != nil {
			t.Fatal(err)
		}
		out[tbl]++
	}
	return out
}

func TestEventAssemblyCategory(t *testing.T) {
	if !ValidEventCategory(EventAssembly) {
		t.Error("assembly is not a valid category")
	}
	if ValidEventCategory("vote") {
		t.Error("an unknown category is valid")
	}
}

// Creating an event of category assembly creates its assembly with the
// default period of notice; the rows are synced (outbox) and listed.
func TestCreateAssemblyEvent(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Jahreshauptversammlung"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateEvent(ctx, EventInput{Title: "Training", Category: EventTraining, Start: ev.Start, End: ev.End,
		TimeZone: "UTC", Recurrence: RecurWeekly}); err != nil {
		t.Fatal(err)
	}
	a, err := s.GetAssembly(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Event.ID != ev.ID || a.Event.Title != "Jahreshauptversammlung" || a.NoticeDays != DefaultNoticeDays || len(a.Agenda) != 0 {
		t.Errorf("assembly = %+v", a)
	}
	if tables := outboxTables(t, conn); tables["assemblies"] != 1 {
		t.Errorf("outbox = %v, want one assemblies op", tables)
	}
	var noticeInOp sql.NullInt64
	if err := conn.QueryRow(`SELECT json_extract(op, '$.set.notice_days') FROM sync_outbox WHERE json_extract(op, '$.t') = 'assemblies'`).Scan(&noticeInOp); err != nil {
		t.Fatal(err)
	}
	if noticeInOp.Int64 != DefaultNoticeDays {
		t.Errorf("insert op carries notice_days %v, want %d", noticeInOp, DefaultNoticeDays)
	}

	list, err := s.ListAssemblies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Event.ID != ev.ID {
		t.Errorf("list = %+v, want only the assembly", list)
	}
}

// An event of another category is no assembly, and an unknown event is not
// found either.
func TestGetAssemblyOfOtherEvent(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	in := assemblyInput("Sitzung")
	in.Category = EventMeeting
	ev, err := s.CreateEvent(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{ev.ID, "missing"} {
		if _, err := s.GetAssembly(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("GetAssembly(%s) = %v, want ErrNotFound", id, err)
		}
		if _, err := s.CreateAgendaItem(ctx, id, AgendaItemInput{Title: "x"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("CreateAgendaItem(%s) = %v, want ErrNotFound", id, err)
		}
		if _, err := s.SetAssemblyNoticeDays(ctx, id, 7); !errors.Is(err, ErrNotFound) {
			t.Errorf("SetAssemblyNoticeDays(%s) = %v, want ErrNotFound", id, err)
		}
	}
}

// Agenda items are added at the end, edited, reordered and deleted
// (tombstoned).
func TestAgendaItems(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, title := range []string{"Begrüßung", "Bericht", "Wahlen"} {
		it, err := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, it.ID)
	}
	a, err := s.GetAssembly(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(agendaTitles(a), ","); got != "Begrüßung,Bericht,Wahlen" {
		t.Errorf("agenda = %s", got)
	}

	desc := "Kassenbericht und Entlastung"
	it, err := s.UpdateAgendaItem(ctx, ev.ID, ids[1], setAgendaItem(AgendaItemInput{Title: "Berichte", Description: &desc}))
	if err != nil {
		t.Fatal(err)
	}
	if it.Title != "Berichte" || it.Description == nil || *it.Description != desc || it.Position != 2 {
		t.Errorf("updated = %+v", it)
	}
	// An unchanged save writes nothing.
	before := outboxTables(t, conn)["assembly_agenda_items"]
	if _, err := s.UpdateAgendaItem(ctx, ev.ID, ids[1], setAgendaItem(AgendaItemInput{Title: "Berichte", Description: &desc})); err != nil {
		t.Fatal(err)
	}
	if after := outboxTables(t, conn)["assembly_agenda_items"]; after != before {
		t.Errorf("unchanged save wrote %d ops", after-before)
	}

	a, err = s.ReorderAgenda(ctx, ev.ID, []string{ids[2], ids[0], ids[1]})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(agendaTitles(a), ","); got != "Wahlen,Begrüßung,Berichte" {
		t.Errorf("after reorder = %s", got)
	}
	for i, item := range a.Agenda {
		if item.Position != i+1 {
			t.Errorf("%s at position %d, want %d", item.Title, item.Position, i+1)
		}
	}

	if err := s.DeleteAgendaItem(ctx, ev.ID, ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgendaItem(ctx, ev.ID, ids[0]); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice = %v, want ErrNotFound", err)
	}
	if _, err := s.UpdateAgendaItem(ctx, ev.ID, ids[0], setAgendaItem(AgendaItemInput{Title: "x"})); !errors.Is(err, ErrNotFound) {
		t.Errorf("update deleted = %v, want ErrNotFound", err)
	}
	var tomb sql.NullString
	if err := conn.QueryRow(`SELECT deleted_at FROM assembly_agenda_items WHERE id = ?`, ids[0]).Scan(&tomb); err != nil || !tomb.Valid {
		t.Errorf("deleted item is not tombstoned: %v %v", tomb, err)
	}
	// New items go after the last one, also after a reorder and a delete.
	last, err := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "Verschiedenes"})
	if err != nil {
		t.Fatal(err)
	}
	a, err = s.GetAssembly(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(agendaTitles(a), ","); got != "Wahlen,Berichte,Verschiedenes" || a.Agenda[2].ID != last.ID {
		t.Errorf("after delete and add = %s", got)
	}
}

// An item of another assembly is not found through this one.
func TestAgendaItemOfOtherAssembly(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	one, err := s.CreateEvent(ctx, assemblyInput("Eins"))
	if err != nil {
		t.Fatal(err)
	}
	two, err := s.CreateEvent(ctx, assemblyInput("Zwei"))
	if err != nil {
		t.Fatal(err)
	}
	it, err := s.CreateAgendaItem(ctx, one.ID, AgendaItemInput{Title: "Begrüßung"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateAgendaItem(ctx, two.ID, it.ID, setAgendaItem(AgendaItemInput{Title: "x"})); !errors.Is(err, ErrNotFound) {
		t.Errorf("update through other assembly = %v", err)
	}
	if err := s.DeleteAgendaItem(ctx, two.ID, it.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete through other assembly = %v", err)
	}
	if _, err := s.ReorderAgenda(ctx, two.ID, []string{it.ID}); !errors.Is(err, ErrAgendaChanged) {
		t.Errorf("reorder with other assembly's item = %v", err)
	}
}

// A reorder must name every live item exactly once; otherwise nothing is
// written.
func TestReorderAgendaRejectsStaleLists(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "A"})
	b, _ := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "B"})
	before := outboxTables(t, conn)["assembly_agenda_items"]
	for name, ids := range map[string][]string{
		"missing item":   {b.ID},
		"duplicate":      {b.ID, b.ID},
		"unknown item":   {b.ID, a.ID, "nope"},
		"empty":          {},
		"duplicate full": {b.ID, a.ID, a.ID},
	} {
		if _, err := s.ReorderAgenda(ctx, ev.ID, ids); !errors.Is(err, ErrAgendaChanged) {
			t.Errorf("%s: %v, want ErrAgendaChanged", name, err)
		}
	}
	if after := outboxTables(t, conn)["assembly_agenda_items"]; after != before {
		t.Errorf("rejected reorders wrote %d ops", after-before)
	}
	// The same order again writes nothing.
	if _, err := s.ReorderAgenda(ctx, ev.ID, []string{a.ID, b.ID}); err != nil {
		t.Fatal(err)
	}
	if after := outboxTables(t, conn)["assembly_agenda_items"]; after != before {
		t.Errorf("unchanged order wrote %d ops", after-before)
	}
}

func TestAssemblyNoticeDays(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.SetAssemblyNoticeDays(ctx, ev.ID, 30)
	if err != nil {
		t.Fatal(err)
	}
	if a.NoticeDays != 30 {
		t.Errorf("notice days = %d", a.NoticeDays)
	}
}

// A new assembly has the default minimum voting age, also in its insert op.
// UpdateAssembly changes only the given details.
func TestAssemblyVotingMinAge(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.GetAssembly(ctx, ev.ID)
	if err != nil || a.VotingMinAge != DefaultVotingMinAge || DefaultVotingMinAge != 16 {
		t.Fatalf("new assembly = %+v, %v", a, err)
	}
	var ageInOp sql.NullInt64
	if err := conn.QueryRow(`SELECT json_extract(op, '$.set.voting_min_age') FROM sync_outbox WHERE json_extract(op, '$.t') = 'assemblies'`).Scan(&ageInOp); err != nil {
		t.Fatal(err)
	}
	if ageInOp.Int64 != DefaultVotingMinAge {
		t.Errorf("insert op carries voting_min_age %v, want %d", ageInOp, DefaultVotingMinAge)
	}

	age, days := 18, 21
	if a, err = s.UpdateAssembly(ctx, ev.ID, AssemblyUpdate{VotingMinAge: &age}); err != nil {
		t.Fatal(err)
	}
	if a.VotingMinAge != 18 || a.NoticeDays != DefaultNoticeDays {
		t.Errorf("after setting the age: %+v", a)
	}
	if a, err = s.UpdateAssembly(ctx, ev.ID, AssemblyUpdate{NoticeDays: &days}); err != nil {
		t.Fatal(err)
	}
	if a.VotingMinAge != 18 || a.NoticeDays != 21 {
		t.Errorf("after setting the notice: %+v", a)
	}
	list, err := s.ListAssemblies(ctx)
	if err != nil || len(list) != 1 || list[0].VotingMinAge != 18 {
		t.Errorf("list = %+v, %v", list, err)
	}

	in := assemblyInput("Sitzung")
	in.Category = EventMeeting
	meeting, err := s.CreateEvent(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{meeting.ID, "missing"} {
		if _, err := s.UpdateAssembly(ctx, id, AssemblyUpdate{VotingMinAge: &age}); !errors.Is(err, ErrNotFound) {
			t.Errorf("UpdateAssembly(%s) = %v, want ErrNotFound", id, err)
		}
	}
}

// The day of an assembly is the local date of its start in the event's time
// zone, also when that differs from the date in UTC.
func TestAssemblyDay(t *testing.T) {
	cases := []struct {
		start time.Time
		zone  string
		want  string
	}{
		{time.Date(2026, 3, 20, 18, 0, 0, 0, time.UTC), "Europe/Berlin", "2026-03-20"},
		// 23:30 UTC on 20 March is already 21 March in Berlin.
		{time.Date(2026, 3, 20, 23, 30, 0, 0, time.UTC), "Europe/Berlin", "2026-03-21"},
		// 03:00 UTC on 21 March is still 20 March in New York.
		{time.Date(2026, 3, 21, 3, 0, 0, 0, time.UTC), "America/New_York", "2026-03-20"},
		{time.Date(2026, 3, 20, 23, 30, 0, 0, time.UTC), "not/a-zone", "2026-03-20"},
	}
	for _, c := range cases {
		a := Assembly{Event: Event{Start: c.start, TimeZone: c.zone}}
		got := a.Day()
		if got.Format(DateLayout) != c.want || got.Location() != time.UTC || got.Hour() != 0 {
			t.Errorf("%v in %s: day %v, want %s", c.start, c.zone, got, c.want)
		}
		// The period of notice counts back from the same day.
		a.NoticeDays = DefaultNoticeDays
		if n := a.Notice(c.start); n.Deadline != got.AddDate(0, 0, -DefaultNoticeDays).Format(DateLayout) || n.DaysLeft != 0 {
			t.Errorf("%v in %s: notice %+v does not match day %s", c.start, c.zone, n, c.want)
		}
	}
}

// Deleting the event tombstones its assembly and agenda; changing the
// category keeps them, so switching back shows the agenda again.
func TestAssemblyFollowsEvent(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	in := assemblyInput("Versammlung")
	ev, err := s.CreateEvent(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "Begrüßung"}); err != nil {
		t.Fatal(err)
	}

	in.Category = EventMeeting
	if _, err := s.UpdateEvent(ctx, ev.ID, setEvent(in), true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAssembly(ctx, ev.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("meeting is still an assembly: %v", err)
	}
	if list, _ := s.ListAssemblies(ctx); len(list) != 0 {
		t.Errorf("list = %+v", list)
	}
	in.Category = EventAssembly
	if _, err := s.UpdateEvent(ctx, ev.ID, setEvent(in), true); err != nil {
		t.Fatal(err)
	}
	a, err := s.GetAssembly(ctx, ev.ID)
	if err != nil || len(a.Agenda) != 1 {
		t.Errorf("agenda after switching back: %+v, %v", a, err)
	}

	if err := s.DeleteEvent(ctx, ev.ID, true); err != nil {
		t.Fatal(err)
	}
	var live int
	if err := conn.QueryRow(`SELECT (SELECT COUNT(*) FROM assemblies WHERE deleted_at IS NULL)
		+ (SELECT COUNT(*) FROM assembly_agenda_items WHERE deleted_at IS NULL)`).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != 0 {
		t.Errorf("%d live assembly rows after deleting the event", live)
	}
	if _, err := s.GetAssembly(ctx, ev.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted event: %v", err)
	}
}

// An assembly whose row has not arrived yet (or was tombstoned elsewhere)
// still reads with the default period of notice, and writing to it brings
// the row back.
func TestAssemblyWithoutRow(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE assemblies SET notice_days = 30, deleted_at = '2026-01-01T00:00:00.000Z'`); err != nil {
		t.Fatal(err)
	}
	a, err := s.GetAssembly(ctx, ev.ID)
	if err != nil || a.NoticeDays != DefaultNoticeDays {
		t.Fatalf("tombstoned row: %+v, %v", a, err)
	}
	if _, err := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "Begrüßung"}); err != nil {
		t.Fatal(err)
	}
	var deleted sql.NullString
	if err := conn.QueryRow(`SELECT deleted_at FROM assemblies WHERE event_id = ?`, ev.ID).Scan(&deleted); err != nil || deleted.Valid {
		t.Errorf("assembly row not revived: %v %v", deleted, err)
	}
}

// Details written by a sync apply from another device skip the store's
// checks. A value out of range or not an integer reads as the default, and
// listing and reading the assemblies still work.
func TestAssemblyDetailsFromSync(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		days, age         any
		wantDays, wantAge int
	}{
		{30, 18, 30, 18},
		{0, 0, 0, 0},
		{365, 100, 365, 100},
		{366, 101, DefaultNoticeDays, DefaultVotingMinAge},
		{-1, -5, DefaultNoticeDays, DefaultVotingMinAge},
		{"vierzehn", "x", DefaultNoticeDays, DefaultVotingMinAge},
		{14.5, 17.5, DefaultNoticeDays, DefaultVotingMinAge},
		{int64(1) << 40, int64(1) << 40, DefaultNoticeDays, DefaultVotingMinAge},
		{[]byte{0x01}, []byte{0x02}, DefaultNoticeDays, DefaultVotingMinAge},
	}
	for _, c := range cases {
		if _, err := conn.Exec(`UPDATE assemblies SET notice_days = ?, voting_min_age = ? WHERE event_id = ?`, c.days, c.age, ev.ID); err != nil {
			t.Fatal(err)
		}
		a, err := s.GetAssembly(ctx, ev.ID)
		if err != nil || a.NoticeDays != c.wantDays || a.VotingMinAge != c.wantAge {
			t.Errorf("get with %v/%v: %d/%d, %v; want %d/%d", c.days, c.age, a.NoticeDays, a.VotingMinAge, err, c.wantDays, c.wantAge)
		}
		list, err := s.ListAssemblies(ctx)
		if err != nil || len(list) != 1 || list[0].NoticeDays != c.wantDays || list[0].VotingMinAge != c.wantAge {
			t.Errorf("list with %v/%v: %+v, %v", c.days, c.age, list, err)
		}
	}
}

// Reading tolerates an assembly that became recurring through concurrent
// changes on two devices; its agenda belongs to the series.
func TestRecurringAssemblyStaysReadable(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE events SET recurrence = 'weekly' WHERE id = ?`, ev.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAssembly(ctx, ev.ID); err != nil {
		t.Errorf("recurring assembly: %v", err)
	}
}

// Without the right to edit assemblies, no write to an event that is (or
// would become) an assembly reaches the database or the outbox. The stored
// category is read inside the write transaction, so an event that became an
// assembly through sync after the handler looked at it is refused too.
func TestEventWritesNeedAssemblyRight(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	in := assemblyInput("Vorstandstreffen")
	in.Category = EventMeeting
	ev, err := s.CreateEvent(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	// A sync apply turns the meeting into an assembly.
	if _, err := conn.Exec(`UPDATE events SET category = 'assembly' WHERE id = ?`, ev.ID); err != nil {
		t.Fatal(err)
	}
	countOutbox := func() int {
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_outbox`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := countOutbox()

	renamed := in
	renamed.Title = "Umbenannt"
	if _, err := s.UpdateEvent(ctx, ev.ID, setEvent(renamed), false); !errors.Is(err, ErrAssemblyForbidden) {
		t.Errorf("update: %v, want ErrAssemblyForbidden", err)
	}
	if err := s.DeleteEvent(ctx, ev.ID, false); !errors.Is(err, ErrAssemblyForbidden) {
		t.Errorf("delete: %v, want ErrAssemblyForbidden", err)
	}
	day := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
	for _, excluded := range []bool{true, false} {
		if _, err := s.SetEventException(ctx, ev.ID, day, excluded, false); !errors.Is(err, ErrAssemblyForbidden) {
			t.Errorf("exception %v: %v, want ErrAssemblyForbidden", excluded, err)
		}
	}
	if n := countOutbox(); n != before {
		t.Errorf("outbox grew from %d to %d without the right", before, n)
	}
	got, err := s.GetEvent(ctx, ev.ID)
	if err != nil || got.Title != "Vorstandstreffen" || len(got.Exceptions) != 0 {
		t.Errorf("event changed without the right: %+v, %v", got, err)
	}

	// Making a stored non-assembly an assembly needs the right as well.
	other, err := s.CreateEvent(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	before = countOutbox()
	if _, err := s.UpdateEvent(ctx, other.ID, setEvent(assemblyInput("Versammlung")), false); !errors.Is(err, ErrAssemblyForbidden) {
		t.Errorf("update to assembly: %v, want ErrAssemblyForbidden", err)
	}
	if n := countOutbox(); n != before {
		t.Errorf("outbox grew from %d to %d without the right", before, n)
	}

	// With the right, all of it works; ordinary events need no right.
	if _, err := s.UpdateEvent(ctx, ev.ID, setEvent(renamed), true); err != nil {
		t.Errorf("update with the right: %v", err)
	}
	if _, err := s.SetEventException(ctx, ev.ID, day, true, true); err != nil {
		t.Errorf("exception with the right: %v", err)
	}
	if err := s.DeleteEvent(ctx, ev.ID, true); err != nil {
		t.Errorf("delete with the right: %v", err)
	}
	if err := s.DeleteEvent(ctx, other.ID, false); err != nil {
		t.Errorf("delete of a meeting: %v", err)
	}
	if err := s.DeleteEvent(ctx, "missing", false); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete of a missing event: %v, want ErrNotFound", err)
	}
}
