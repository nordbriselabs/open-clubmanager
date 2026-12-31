package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

const eventsPath = "/api/v2/events"

// eventAPI serves one event, id, and two of every audience it can have.
type eventAPI struct {
	*memberBankAPI
	id, path                string
	groups, sections, roles [2]string
}

// newEventAPI creates a weekly event with a value in every field.
func newEventAPI(t *testing.T) *eventAPI {
	t.Helper()
	b := &eventAPI{memberBankAPI: newMemberBankAPI(t, true)}
	create := func(path string, body jsonObject) string {
		t.Helper()
		return b.must(openapi.ADMIN, http.MethodPost, path, body)["id"].(string)
	}
	for i, name := range []string{"Juniors", "Seniors"} {
		b.groups[i] = create("/api/v2/groups", jsonObject{"name": name})
		b.sections[i] = create("/api/v2/sections", jsonObject{"name": name})
		b.roles[i] = create("/api/v2/roles", jsonObject{"name": name})
	}
	b.id = create(eventsPath, b.full())
	b.path = eventsPath + "/" + b.id
	b.clearOutbox()
	return b
}

// full is a request with a value in every field.
func (b *eventAPI) full() jsonObject {
	return jsonObject{"title": "Practice", "description": "Bring shoes", "location": "Gym", "category": "training",
		"start": "2026-10-13T16:00:30Z", "end": "2026-10-13T17:30:00Z", "allDay": false, "timeZone": "Europe/Berlin",
		"recurrence": "weekly", "recurrenceUntil": "2026-11-03",
		"groupIds": []string{b.groups[0]}, "sectionIds": []string{b.sections[0]}, "roleIds": []string{b.roles[0]}}
}

// put sends an update that has to succeed and to record changes. The time of
// a deletion is recorded as true.
func (b *eventAPI) put(body jsonObject, changes ...map[string]any) {
	b.t.Helper()
	b.clearOutbox()
	b.recorded(body, b.send(openapi.ADMIN, http.MethodPut, b.path, body), changes...)
}

func (b *eventAPI) recorded(body jsonObject, rec *httptest.ResponseRecorder, changes ...map[string]any) {
	b.t.Helper()
	if rec.Code != http.StatusOK {
		b.t.Errorf("%v: %d %s, want 200", body, rec.Code, rec.Body)
	}
	got := b.changes()
	for _, set := range got {
		if set["deleted_at"] != nil {
			set["deleted_at"] = true
		}
	}
	if len(got) != len(changes) || (len(got) > 0 && !reflect.DeepEqual(got, changes)) {
		b.t.Errorf("%v: recorded changes = %v, want %v", body, got, changes)
	}
}

// refused sends an update that has to answer with status and text and to save
// nothing.
func (b *eventAPI) refused(role openapi.AppRole, body jsonObject, status int, text string) {
	b.t.Helper()
	b.clearOutbox()
	before := b.storedRow("events", b.id)
	if rec := b.send(role, http.MethodPut, b.path, body); rec.Code != status || !strings.Contains(rec.Body.String(), text) {
		b.t.Errorf("%v: %d %s, want %d with %q", body, rec.Code, rec.Body, status, text)
	}
	if after := b.storedRow("events", b.id); after != before {
		b.t.Errorf("%v: row is %s, want %s", body, after, before)
	}
	b.wantChanges(fmt.Sprint(body))
}

func (b *eventAPI) audience(kind, id string) jsonObject {
	return jsonObject{"event_id": b.id, "kind": kind, "target_id": id}
}

// Every field, and every group of fields that belong together, is accepted on
// its own and is the only one that changes and that is recorded for the sync.
// An update without any field changes nothing, not even the audiences.
func TestEventUpdateOfASingleField(t *testing.T) {
	b := newEventAPI(t)
	b.emptyUpdateChangesNothing("every field set", "events", eventsPath, b.id)
	removed := jsonObject{"deleted_at": true}
	for _, tc := range []struct {
		body     jsonObject
		recorded []map[string]any
	}{
		{jsonObject{"title": " Match "}, []map[string]any{{"title": "Match"}}},
		{jsonObject{"description": "Bring water"}, []map[string]any{{"description": "Bring water"}}},
		{jsonObject{"description": nil}, []map[string]any{{"description": nil}}},
		{jsonObject{"description": " "}, []map[string]any{{"description": nil}}},
		{jsonObject{"location": "Beach"}, []map[string]any{{"location": "Beach"}}},
		{jsonObject{"location": nil}, []map[string]any{{"location": nil}}},
		{jsonObject{"category": "meeting"}, []map[string]any{{"category": "meeting"}}},
		{jsonObject{"start": "2026-10-13T15:00:00Z"}, []map[string]any{{"starts_at": "2026-10-13T15:00:00.000Z"}}},
		{jsonObject{"end": "2026-10-13T18:00:00Z"}, []map[string]any{{"ends_at": "2026-10-13T18:00:00.000Z"}}},
		{jsonObject{"allDay": true}, []map[string]any{{"all_day": 1.0}}},
		{jsonObject{"timeZone": "UTC"}, []map[string]any{{"time_zone": "UTC"}}},
		{jsonObject{"start": "2026-10-12T22:00:00Z", "end": "2026-10-13T22:00:00Z", "allDay": true, "timeZone": "Europe/Vienna"},
			[]map[string]any{{"starts_at": "2026-10-12T22:00:00.000Z", "ends_at": "2026-10-13T22:00:00.000Z", "all_day": 1.0, "time_zone": "Europe/Vienna"}}},
		{jsonObject{"recurrence": "monthly"}, []map[string]any{{"recurrence": "monthly"}}},
		{jsonObject{"recurrence": "none"}, []map[string]any{{"recurrence": "none", "recurrence_until": nil}}},
		{jsonObject{"recurrenceUntil": "2026-12-01"}, []map[string]any{{"recurrence_until": "2026-12-01"}}},
		{jsonObject{"recurrenceUntil": nil}, []map[string]any{{"recurrence_until": nil}}},
		{jsonObject{"recurrence": "biweekly", "recurrenceUntil": nil}, []map[string]any{{"recurrence": "biweekly", "recurrence_until": nil}}},
		{jsonObject{"groupIds": []string{b.groups[1]}}, []map[string]any{removed, b.audience("group", b.groups[1])}},
		{jsonObject{"groupIds": []string{}}, []map[string]any{removed}},
		{jsonObject{"sectionIds": []string{b.sections[0], b.sections[1]}}, []map[string]any{b.audience("section", b.sections[1])}},
		{jsonObject{"sectionIds": []string{}}, []map[string]any{removed}},
		{jsonObject{"roleIds": []string{b.roles[1]}}, []map[string]any{removed, b.audience("role", b.roles[1])}},
		{jsonObject{"roleIds": []string{}}, []map[string]any{removed}},
	} {
		b.must(openapi.ADMIN, http.MethodPut, b.path, b.full())
		b.put(tc.body, tc.recorded...)
		b.emptyUpdateChangesNothing(fmt.Sprint(tc.body), "events", eventsPath, b.id)
	}

	// Sent as it is, nothing changes either.
	b.must(openapi.ADMIN, http.MethodPut, b.path, b.full())
	b.put(b.full())
}

// An update that is refused saves nothing. null clears no mandatory field.
func TestEventUpdateRefusesInvalidValues(t *testing.T) {
	b := newEventAPI(t)
	for _, tc := range []struct {
		field string
		value any
		text  string
	}{
		{"title", nil, "title is required"},
		{"title", " ", "title is required"},
		{"location", strings.Repeat("x", 201), "location is too long"},
		{"category", nil, "category must be"},
		{"category", "party", "category must be"},
		{"category", "assembly", "does not recur"},
		{"start", nil, "end must not be before start"},
		{"start", "2026-10-13T18:00:00Z", "end must not be before start"},
		{"end", nil, "end must not be before start"},
		{"end", "2026-10-13T16:00:00Z", "end must not be before start"},
		{"end", "2028-10-13T16:00:00Z", "at most one year"},
		{"allDay", nil, "allDay must be"},
		{"timeZone", nil, "timeZone must be"},
		{"timeZone", "", "timeZone must be"},
		{"timeZone", "Mars/Olympus", "timeZone must be"},
		{"recurrence", nil, "recurrence must be"},
		{"recurrence", "yearly", "recurrence must be"},
		{"recurrenceUntil", "2026-10-12", "recurrenceUntil must not be before"},
		{"recurrenceUntil", "03.11.2026", "invalid request body"},
		{"groupIds", nil, "groupIds must be"},
		{"groupIds", []string{"unknown"}, "referenced record"},
		{"sectionIds", nil, "sectionIds must be"},
		{"sectionIds", []string{b.groups[0]}, "referenced record"},
		{"roleIds", nil, "roleIds must be"},
		{"roleIds", []string{"unknown"}, "referenced record"},
	} {
		body := jsonObject{"description": "Bring water", tc.field: tc.value}
		if tc.field != "sectionIds" {
			body["sectionIds"] = []string{}
		}
		b.refused(openapi.ADMIN, body, http.StatusBadRequest, tc.text)
	}
	// The end of the series belongs to the start, too.
	b.refused(openapi.ADMIN, jsonObject{"start": "2026-11-10T16:00:00Z", "end": "2026-11-10T17:00:00Z"},
		http.StatusBadRequest, "recurrenceUntil must not be before")
	if rec := b.send(openapi.ADMIN, http.MethodPut, eventsPath+"/unknown", jsonObject{}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown event: %d %s, want 404", rec.Code, rec.Body)
	}
}

// Whoever may not edit general meetings changes no event that is one or would
// become one, also when the request does not name the category.
func TestEventUpdateNeedsAssemblyRight(t *testing.T) {
	const other = openapi.TREASURER
	b := newEventAPI(t)
	b.must(openapi.ADMIN, http.MethodPut, b.path, jsonObject{"recurrence": "none"})
	b.refused(other, jsonObject{"category": "assembly"}, http.StatusForbidden, "FORBIDDEN")
	b.must(other, http.MethodPut, b.path, jsonObject{"title": "Match"})

	b.must(openapi.ADMIN, http.MethodPut, b.path, jsonObject{"category": "assembly"})
	var details int
	if err := b.conn.QueryRow(`SELECT COUNT(*) FROM assemblies WHERE event_id = ? AND deleted_at IS NULL`, b.id).Scan(&details); err != nil || details != 1 {
		t.Errorf("%d rows of details, %v, want 1", details, err)
	}
	b.emptyUpdateChangesNothing("general meeting", "events", eventsPath, b.id)
	b.put(jsonObject{"title": "Annual meeting"}, jsonObject{"title": "Annual meeting"})
	for _, body := range []jsonObject{{"title": "Match"}, {"category": "meeting"}, {"groupIds": []string{}}, {}} {
		b.refused(other, body, http.StatusForbidden, "FORBIDDEN")
	}
	b.refused(openapi.ADMIN, jsonObject{"recurrence": "weekly"}, http.StatusBadRequest, "does not recur")
}

// What another device changes during a request stays, and the result is checked
// with it.
func TestEventUpdateKeepsConcurrentChanges(t *testing.T) {
	b := newEventAPI(t)
	during := func(change string, body jsonObject, changes ...map[string]any) {
		t.Helper()
		b.clearOutbox()
		b.recorded(body, b.putDuring(change, b.path, body), changes...)
	}
	during(`UPDATE events SET location = 'Beach', category = 'party', recurrence = 'monthly'`,
		jsonObject{"title": "Match"}, jsonObject{"title": "Match"})
	got := b.must(openapi.ADMIN, http.MethodGet, b.path, nil)
	if got["location"] != "Beach" || got["category"] != "party" || got["recurrence"] != "monthly" {
		t.Errorf("event = %v, want the changes of the other device", got)
	}
	during(`UPDATE event_audiences SET deleted_at = '2026-10-01T00:00:00.000Z' WHERE kind = 'group'`,
		jsonObject{"sectionIds": []string{}}, jsonObject{"deleted_at": true})
	if got := b.must(openapi.ADMIN, http.MethodGet, b.path, nil); len(got["groups"].([]any)) != 0 || len(got["roles"].([]any)) != 1 {
		t.Errorf("event = %v, want no group and one role", got)
	}

	b.clearOutbox()
	if rec := b.putDuring(`UPDATE events SET starts_at = '2026-10-13T17:00:00.000Z'`, b.path,
		jsonObject{"end": "2026-10-13T16:30:00Z"}); rec.Code != http.StatusBadRequest {
		t.Errorf("end before the new start: %d %s, want 400", rec.Code, rec.Body)
	}
	b.wantChanges("end before the new start")
}

// Values of another device that this version cannot read or would refuse stay
// until somebody enters new ones, and the other fields stay editable.
func TestEventUpdateKeepsForeignValues(t *testing.T) {
	b := newEventAPI(t)
	b.exec(`UPDATE events SET title = '', category = 'party', starts_at = 'soon', ends_at = '2026-10-13', time_zone = 'Mars/Olympus',
		recurrence = 'yearly', recurrence_until = 'later'`)
	b.exec(`INSERT INTO event_audiences (event_id, kind, target_id) VALUES (?, 'group', 'not here yet'), (?, 'team', 'first')`, b.id, b.id)
	b.emptyUpdateChangesNothing("foreign values", "events", eventsPath, b.id)
	b.put(jsonObject{"location": "Beach"}, jsonObject{"location": "Beach"})
	b.put(jsonObject{"roleIds": []string{}}, jsonObject{"deleted_at": true})
	b.put(jsonObject{"recurrenceUntil": nil})

	// The stored value may come back with a field it belongs to.
	b.put(jsonObject{"category": "party", "recurrence": "yearly", "recurrenceUntil": "2026-12-01"}, jsonObject{"recurrence_until": "2026-12-01"})
	b.refused(openapi.ADMIN, jsonObject{"end": "2026-10-13T17:00:00Z"}, http.StatusBadRequest, "end must not be before start")
	times := jsonObject{"start": "2026-10-13T16:00:00Z", "end": "2026-10-13T17:00:00Z", "allDay": false, "timeZone": "Mars/Olympus"}
	b.put(times, jsonObject{"starts_at": "2026-10-13T16:00:00.000Z", "ends_at": "2026-10-13T17:00:00.000Z"})
	b.put(jsonObject{"category": "other", "recurrence": "none"}, jsonObject{"category": "other", "recurrence": "none", "recurrence_until": nil})

	// Two devices can make an event a general meeting and a series.
	b.exec(`UPDATE events SET category = 'assembly', recurrence = 'weekly'`)
	b.put(jsonObject{"location": "Hall"}, jsonObject{"location": "Hall"})
	b.put(jsonObject{"recurrence": "none"}, jsonObject{"recurrence": "none"})

	// Another device can have set an end for an event that does not recur.
	b.exec(`UPDATE events SET recurrence_until = '2020-01-01'`)
	b.put(jsonObject{"start": "2026-10-13T15:00:00Z"}, jsonObject{"starts_at": "2026-10-13T15:00:00.000Z"})
	b.exec(`UPDATE events SET category = 'other'`)
	b.refused(openapi.ADMIN, jsonObject{"recurrence": "weekly"}, http.StatusBadRequest, "recurrenceUntil must not be before")
	b.put(jsonObject{"recurrence": "weekly", "recurrenceUntil": nil}, jsonObject{"recurrence": "weekly", "recurrence_until": nil})
}

// A new event needs title, category, start and end; everything else has a
// default, also sent as null.
func TestCreateEventDefaults(t *testing.T) {
	b := newEventAPI(t)
	body := func(more jsonObject) jsonObject {
		out := jsonObject{"title": "Party", "category": "festival", "start": "2026-10-13T16:00:00Z", "end": "2026-10-13T17:30:00Z"}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	for _, more := range []jsonObject{{}, {"description": nil, "location": nil, "allDay": nil, "timeZone": nil, "recurrence": nil,
		"recurrenceUntil": nil, "groupIds": nil, "sectionIds": nil, "roleIds": nil}, {"timeZone": ""}} {
		got := b.must(openapi.ADMIN, http.MethodPost, eventsPath, body(more))
		if got["allDay"] != false || got["timeZone"] != "UTC" || got["recurrence"] != "none" || len(got["groups"].([]any)) != 0 {
			t.Errorf("%v: %v, want the defaults", more, got)
		}
	}
	for _, field := range []string{"title", "category", "start", "end"} {
		missing := body(nil)
		delete(missing, field)
		if rec := b.send(openapi.ADMIN, http.MethodPost, eventsPath, missing); rec.Code != http.StatusBadRequest {
			t.Errorf("without %s: %d %s, want 400", field, rec.Code, rec.Body)
		}
	}
}
