package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func resolutionInput(text string, yes, no, abstain int, outcome string) ResolutionInput {
	return ResolutionInput{Text: text, VotesYes: yes, VotesNo: no, VotesAbstain: abstain, Outcome: outcome}
}

// The suggestion follows the simple majority of the votes cast: abstentions
// do not count, a tie is rejected.
func TestSuggestOutcome(t *testing.T) {
	for _, c := range []struct {
		yes, no int
		want    string
	}{
		{10, 3, OutcomeAdopted},
		{1, 0, OutcomeAdopted},
		{3, 3, OutcomeRejected},
		{0, 0, OutcomeRejected},
		{2, 5, OutcomeRejected},
	} {
		if got := SuggestOutcome(c.yes, c.no); got != c.want {
			t.Errorf("SuggestOutcome(%d, %d) = %s, want %s", c.yes, c.no, got, c.want)
		}
	}
}

// Resolutions are written per agenda item, synced (outbox), listed in the
// order of the agenda and keep the outcome the user chose, even against the
// suggestion.
func TestResolutions(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Jahreshauptversammlung"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "Entlastung"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "Beitragsordnung"})
	if err != nil {
		t.Fatal(err)
	}

	r2, err := s.CreateResolution(ctx, ev.ID, second.ID, resolutionInput("Beitrag 60 Euro", 20, 4, 2, OutcomeAdopted))
	if err != nil {
		t.Fatal(err)
	}
	r1, err := s.CreateResolution(ctx, ev.ID, first.ID, resolutionInput(" Der Vorstand wird entlastet. ", 3, 3, 1, OutcomeAdopted))
	if err != nil {
		t.Fatal(err)
	}
	if r1.AgendaItemID != first.ID || r1.Text != "Der Vorstand wird entlastet." || r1.VotesYes != 3 || r1.VotesNo != 3 ||
		r1.VotesAbstain != 1 || r1.Outcome != OutcomeAdopted || r1.Votes() != 7 {
		t.Errorf("created = %+v", r1)
	}
	if tables := outboxTables(t, conn); tables["assembly_resolutions"] != 2 {
		t.Errorf("outbox = %v, want two assembly_resolutions ops", tables)
	}

	list, err := s.ListResolutions(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != r1.ID || list[1].ID != r2.ID {
		t.Fatalf("list = %+v, want agenda order", list)
	}

	got, err := s.UpdateResolution(ctx, ev.ID, r1.ID, resolutionInput("Entlastung", 2, 5, 0, OutcomeRejected))
	if err != nil || got.VotesYes != 2 || got.VotesNo != 5 || got.VotesAbstain != 0 || got.Outcome != OutcomeRejected || got.Text != "Entlastung" {
		t.Errorf("updated = %+v, %v", got, err)
	}

	if err := s.DeleteResolution(ctx, ev.ID, r2.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteResolution(ctx, ev.ID, r2.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice: %v", err)
	}
	if _, err := s.UpdateResolution(ctx, ev.ID, r2.ID, resolutionInput("x", 0, 0, 0, OutcomeRejected)); !errors.Is(err, ErrNotFound) {
		t.Errorf("update deleted: %v", err)
	}
	if list, _ := s.ListResolutions(ctx, ev.ID); len(list) != 1 || list[0].ID != r1.ID {
		t.Errorf("list after delete = %+v", list)
	}
}

// The store refuses invalid input and writes nothing then.
func TestResolutionValidation(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, err := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "Satzung"})
	if err != nil {
		t.Fatal(err)
	}
	ok, err := s.CreateResolution(ctx, ev.ID, item.ID, resolutionInput("Satzung geändert", 1, 0, 0, OutcomeAdopted))
	if err != nil {
		t.Fatal(err)
	}
	before := outboxTables(t, conn)["assembly_resolutions"]
	for name, in := range map[string]ResolutionInput{
		"no text":          resolutionInput("  ", 1, 0, 0, OutcomeAdopted),
		"negative yes":     resolutionInput("x", -1, 0, 0, OutcomeAdopted),
		"negative no":      resolutionInput("x", 0, -1, 0, OutcomeAdopted),
		"negative abstain": resolutionInput("x", 0, 0, -1, OutcomeAdopted),
		"too many":         resolutionInput("x", MaxVotes+1, 0, 0, OutcomeAdopted),
		"unknown outcome":  resolutionInput("x", 1, 0, 0, "postponed"),
		"no outcome":       resolutionInput("x", 1, 0, 0, ""),
	} {
		if _, err := s.CreateResolution(ctx, ev.ID, item.ID, in); !errors.Is(err, ErrInvalidResolution) {
			t.Errorf("create %s: %v", name, err)
		}
		if _, err := s.UpdateResolution(ctx, ev.ID, ok.ID, in); !errors.Is(err, ErrInvalidResolution) {
			t.Errorf("update %s: %v", name, err)
		}
	}
	if after := outboxTables(t, conn)["assembly_resolutions"]; after != before {
		t.Errorf("refused writes made %d ops", after-before)
	}
	if got, _ := s.ListResolutions(ctx, ev.ID); len(got) != 1 || got[0].VotesYes != 1 {
		t.Errorf("resolutions after refused writes: %+v", got)
	}
}

// A resolution belongs to a live agenda item of the named assembly.
func TestResolutionOfOtherAssembly(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	a, _ := s.CreateEvent(ctx, assemblyInput("A"))
	b, _ := s.CreateEvent(ctx, assemblyInput("B"))
	itemA, err := s.CreateAgendaItem(ctx, a.ID, AgendaItemInput{Title: "TOP A"})
	if err != nil {
		t.Fatal(err)
	}
	in := resolutionInput("x", 1, 0, 0, OutcomeAdopted)
	if _, err := s.CreateResolution(ctx, b.ID, itemA.ID, in); !errors.Is(err, ErrNotFound) {
		t.Errorf("create under other assembly: %v", err)
	}
	if _, err := s.CreateResolution(ctx, a.ID, "missing", in); !errors.Is(err, ErrNotFound) {
		t.Errorf("create under unknown item: %v", err)
	}
	r, err := s.CreateResolution(ctx, a.ID, itemA.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateResolution(ctx, b.ID, r.ID, in); !errors.Is(err, ErrNotFound) {
		t.Errorf("update via other assembly: %v", err)
	}
	if err := s.DeleteResolution(ctx, b.ID, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete via other assembly: %v", err)
	}
	if list, _ := s.ListResolutions(ctx, b.ID); len(list) != 0 {
		t.Errorf("B lists %+v", list)
	}

	meeting, _ := s.CreateEvent(ctx, EventInput{Title: "Sitzung", Category: EventMeeting, Start: a.Start, End: a.End,
		TimeZone: "UTC", Recurrence: RecurNone})
	if _, err := s.ListResolutions(ctx, meeting.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("list of a meeting: %v", err)
	}
}

// Deleting an agenda item or the assembly event tombstones its resolutions.
func TestResolutionsFollowAgenda(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, _ := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	keep, _ := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "Bleibt"})
	drop, _ := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "Fällt weg"})
	in := resolutionInput("x", 1, 0, 0, OutcomeAdopted)
	if _, err := s.CreateResolution(ctx, ev.ID, keep.ID, in); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateResolution(ctx, ev.ID, drop.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgendaItem(ctx, ev.ID, drop.ID); err != nil {
		t.Fatal(err)
	}
	live := func() int {
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM assembly_resolutions WHERE deleted_at IS NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := live(); n != 1 {
		t.Errorf("%d live resolutions after deleting an item, want 1", n)
	}
	if err := s.DeleteEvent(ctx, ev.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := live(); n != 0 {
		t.Errorf("%d live resolutions after deleting the event, want 0", n)
	}
}

// Resolutions arrive through sync without the store's checks; reading
// tolerates invalid values and hides resolutions of deleted agenda items.
func TestResolutionsFromSync(t *testing.T) {
	s, conn := newTestStore(t)
	ctx := context.Background()
	ev, _ := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	item, _ := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "TOP"})
	r, err := s.CreateResolution(ctx, ev.ID, item.ID, resolutionInput("x", 1, 0, 0, OutcomeAdopted))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE assembly_resolutions SET votes_yes = -4, votes_no = 'viele', votes_abstain = 2.5, outcome = 'vertagt' WHERE id = ?`, r.ID); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListResolutions(ctx, ev.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if got := list[0]; got.VotesYes != 0 || got.VotesNo != 0 || got.VotesAbstain != 0 || got.Outcome != OutcomeRejected {
		t.Errorf("invalid values read as %+v", got)
	}

	if _, err := conn.Exec(`UPDATE assembly_agenda_items SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, item.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListResolutions(ctx, ev.ID); len(list) != 0 {
		t.Errorf("resolution of a deleted item listed: %+v", list)
	}
	if _, err := s.UpdateResolution(ctx, ev.ID, r.ID, resolutionInput("x", 1, 0, 0, OutcomeAdopted)); !errors.Is(err, ErrNotFound) {
		t.Errorf("update under deleted item: %v", err)
	}
}

// Present counts the live members recorded present at the assembly on its
// day; excused members, deleted members and other days do not count.
func TestAssemblyPresentCount(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	ev, _ := s.CreateEvent(ctx, assemblyInput("Versammlung"))
	a, err := s.GetAssembly(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.AssemblyPresentCount(ctx, a); err != nil || n != 0 {
		t.Errorf("without attendance: %d, %v", n, err)
	}
	var ids []string
	for i, name := range []string{"Ida", "Ole", "Pia", "Tom"} {
		m, err := s.CreateMember(ctx, MemberInput{Number: i + 1, FirstName: name, LastName: "Kite"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	present, excused := AttendancePresent, AttendanceExcused
	if err := s.SetAttendance(ctx, ev.ID, a.Day(), []AttendanceEntry{
		{MemberID: ids[0], Status: &present}, {MemberID: ids[1], Status: &present},
		{MemberID: ids[2], Status: &excused}, {MemberID: ids[3], Status: &present},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteMember(ctx, ids[3]); err != nil {
		t.Fatal(err)
	}
	if n, err := s.AssemblyPresentCount(ctx, a); err != nil || n != 2 {
		t.Errorf("present = %d, %v; want 2", n, err)
	}
	other := a
	other.Event.Start = a.Event.Start.Add(24 * time.Hour)
	if n, err := s.AssemblyPresentCount(ctx, other); err != nil || n != 0 {
		t.Errorf("present on another day = %d, %v", n, err)
	}
}
