package store

import (
	"testing"
	"time"
)

func noticeAssembly(t *testing.T, start time.Time, tz string, days int) Assembly {
	t.Helper()
	return Assembly{Event: Event{ID: "a", Title: "JHV", Category: EventAssembly, Start: start, End: start.Add(2 * time.Hour),
		TimeZone: tz, Recurrence: RecurNone}, NoticeDays: days}
}

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// The period of notice counts calendar days in the time zone of the event:
// the invitation keeps it when it goes out on the deadline, a day later it
// is too short.
func TestAssemblyNotice(t *testing.T) {
	berlin := mustZone(t, "Europe/Berlin")
	a := noticeAssembly(t, time.Date(2027, 3, 20, 19, 0, 0, 0, berlin), "Europe/Berlin", 14)
	for _, c := range []struct {
		name  string
		now   time.Time
		left  int
		short bool
	}{
		{"weeks before", time.Date(2027, 2, 1, 9, 0, 0, 0, berlin), 47, false},
		{"on the deadline", time.Date(2027, 3, 6, 23, 59, 0, 0, berlin), 14, false},
		{"a day late", time.Date(2027, 3, 7, 0, 0, 30, 0, berlin), 13, true},
		{"on the meeting day", time.Date(2027, 3, 20, 20, 0, 0, 0, berlin), 0, true},
		{"after the meeting", time.Date(2027, 3, 21, 8, 0, 0, 0, berlin), -1, false},
		// 23:30 UTC is already the next day in Berlin.
		{"local date, not UTC", time.Date(2027, 3, 6, 23, 30, 0, 0, time.UTC), 13, true},
	} {
		got := a.Notice(c.now)
		if got.Deadline != "2027-03-06" || got.DaysLeft != c.left || got.Short != c.short {
			t.Errorf("%s: %+v, want deadline 2027-03-06, %d days left, short %v", c.name, got, c.left, c.short)
		}
	}

	// Without a period of notice nothing is ever too short.
	a.NoticeDays = 0
	if got := a.Notice(time.Date(2027, 3, 20, 8, 0, 0, 0, berlin)); got.Short || got.Deadline != "2027-03-20" {
		t.Errorf("no notice on the meeting day: %+v", got)
	}
}

// A switch to or from summer time between today and the meeting changes
// the length of a day, never the number of calendar days.
func TestAssemblyNoticeAcrossDaylightSaving(t *testing.T) {
	berlin := mustZone(t, "Europe/Berlin")

	// Summer time starts on 28 March 2027: from 19 March 20:00 CET to
	// 2 April 19:00 CEST are only 13 days and 22 hours, but 14 calendar days.
	spring := noticeAssembly(t, time.Date(2027, 4, 2, 19, 0, 0, 0, berlin), "Europe/Berlin", 14)
	if got := spring.Notice(time.Date(2027, 3, 19, 20, 0, 0, 0, berlin)); got.DaysLeft != 14 || got.Short || got.Deadline != "2027-03-19" {
		t.Errorf("spring, on the deadline: %+v", got)
	}
	if got := spring.Notice(time.Date(2027, 3, 20, 0, 0, 30, 0, berlin)); got.DaysLeft != 13 || !got.Short {
		t.Errorf("spring, a day late: %+v", got)
	}

	// Summer time ends on 31 October 2027. A meeting at 00:30 CET is on the
	// previous day in UTC; from 29 October 23:50 CEST it is 6 days and less
	// than 2 hours, but 7 calendar days.
	autumn := noticeAssembly(t, time.Date(2027, 11, 5, 0, 30, 0, 0, berlin), "Europe/Berlin", 7)
	if got := autumn.Notice(time.Date(2027, 10, 29, 23, 50, 0, 0, berlin)); got.DaysLeft != 7 || got.Short || got.Deadline != "2027-10-29" {
		t.Errorf("autumn, on the deadline: %+v", got)
	}
	if got := autumn.Notice(time.Date(2027, 10, 30, 0, 10, 0, 0, berlin)); got.DaysLeft != 6 || !got.Short {
		t.Errorf("autumn, a day late: %+v", got)
	}

	// The deadline itself may lie on the other side of the switch.
	across := noticeAssembly(t, time.Date(2027, 3, 29, 0, 15, 0, 0, berlin), "Europe/Berlin", 1)
	if got := across.Notice(time.Date(2027, 3, 28, 1, 0, 0, 0, berlin)); got.Deadline != "2027-03-28" || got.DaysLeft != 1 || got.Short {
		t.Errorf("deadline on the switch day: %+v", got)
	}
}

// An all-day meeting counts by its date; an unknown time zone falls back to
// UTC like the calendar does.
func TestAssemblyNoticeAllDayAndUnknownZone(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	a := noticeAssembly(t, time.Date(2027, 6, 12, 0, 0, 0, 0, ny), "America/New_York", 10)
	a.Event.AllDay = true
	// 1 June 23:00 in New York is already 2 June in UTC.
	if got := a.Notice(time.Date(2027, 6, 2, 3, 0, 0, 0, time.UTC)); got.Deadline != "2027-06-02" || got.DaysLeft != 11 || got.Short {
		t.Errorf("all-day: %+v", got)
	}

	b := noticeAssembly(t, time.Date(2027, 6, 12, 10, 0, 0, 0, time.UTC), "Mars/Olympus", 10)
	if got := b.Notice(time.Date(2027, 6, 3, 10, 0, 0, 0, time.UTC)); got.Deadline != "2027-06-02" || got.DaysLeft != 9 || !got.Short {
		t.Errorf("unknown zone: %+v", got)
	}
}
