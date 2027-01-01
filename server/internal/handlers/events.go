package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/ical"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

const (
	maxEventRangeDays  = 400
	maxExportRangeDays = 1100
	// Default export range: from 30 days ago up to one year ahead.
	exportPastDays   = 30
	exportFutureDays = 365
)

func toAPIEvent(e store.Event) openapi.Event {
	out := openapi.Event{
		Id: e.ID, Title: e.Title, Description: e.Description, Location: e.Location,
		Category: openapi.EventCategory(e.Category), Start: e.Start, End: e.End, AllDay: e.AllDay,
		TimeZone: e.TimeZone, Recurrence: openapi.EventRecurrence(e.Recurrence),
		Exceptions: make([]openapi_types.Date, 0, len(e.Exceptions)),
		Groups:     toAPINamedList(e.Groups), Sections: toAPINamedList(e.Sections), Roles: toAPINamedList(e.Roles),
		CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt,
	}
	if e.RecurrenceUntil != nil {
		out.RecurrenceUntil = &openapi_types.Date{Time: *e.RecurrenceUntil}
	}
	for _, d := range e.Exceptions {
		if t, err := time.Parse(store.DateLayout, d); err == nil {
			out.Exceptions = append(out.Exceptions, openapi_types.Date{Time: t})
		}
	}
	return out
}

func toAPIOccurrence(o store.Occurrence) openapi.EventOccurrence {
	e := o.Event
	date, _ := time.Parse(store.DateLayout, o.Date)
	return openapi.EventOccurrence{
		EventId: e.ID, OccurrenceDate: openapi_types.Date{Time: date}, Title: e.Title, Description: e.Description,
		Location: e.Location, Category: openapi.EventCategory(e.Category), Start: o.Start, End: o.End,
		AllDay: e.AllDay, Recurring: e.Recurrence != store.RecurNone,
		Groups: toAPINamedList(e.Groups), Sections: toAPINamedList(e.Sections), Roles: toAPINamedList(e.Roles),
	}
}

// eventRequest creates or changes an event: a missing field keeps the value
// the event has, null clears an optional field, and an empty list removes the
// audiences of its kind.
type eventRequest struct {
	Title           optional[string]             `json:"title"`
	Description     optional[string]             `json:"description"`
	Location        optional[string]             `json:"location"`
	Category        optional[string]             `json:"category"`
	Start           optional[time.Time]          `json:"start"`
	End             optional[time.Time]          `json:"end"`
	AllDay          optional[bool]               `json:"allDay"`
	TimeZone        optional[string]             `json:"timeZone"`
	Recurrence      optional[string]             `json:"recurrence"`
	RecurrenceUntil optional[openapi_types.Date] `json:"recurrenceUntil"`
	GroupIDs        optional[[]string]           `json:"groupIds"`
	SectionIDs      optional[[]string]           `json:"sectionIds"`
	RoleIDs         optional[[]string]           `json:"roleIds"`
}

func decodeEvent(w http.ResponseWriter, r *http.Request) (eventRequest, bool) {
	var req eventRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		badRequest(w, "invalid request body")
		return req, false
	}
	return req, true
}

// newEvent returns the event the request creates. Title, category, start and
// end are required; any other field may be missing or null.
func (req eventRequest) newEvent() (store.EventInput, error) {
	req.Title.Set, req.Category.Set, req.Start.Set, req.End.Set = true, true, true, true
	req.AllDay.Set = req.AllDay.Value != nil
	req.TimeZone.Set = req.TimeZone.Value != nil && *req.TimeZone.Value != ""
	req.Recurrence.Set = req.Recurrence.Value != nil
	for _, ids := range []*optional[[]string]{&req.GroupIDs, &req.SectionIDs, &req.RoleIDs} {
		ids.Set = ids.Value != nil
	}
	in := store.EventInput{Recurrence: store.RecurNone, TimeZone: "UTC"}
	return in, req.apply(&in)
}

// setValue sets field to the value of a request, null as the zero value. A
// value that was not sent changes nothing.
func setValue[T any](field *T, sent optional[T]) {
	if !sent.Set {
		return
	}
	var zero T
	if *field = zero; sent.Value != nil {
		*field = *sent.Value
	}
}

// apply changes the fields of the request in the event and checks the result.
// A stored value of another device that would be refused here does not block
// changing the others: only the groups of fields the request touches are
// checked, and a value this version does not know may be sent back unchanged.
func (req eventRequest) apply(in *store.EventInput) error {
	stored := *in
	setText(&in.Title, req.Title)
	setValue(&in.Category, req.Category)
	setValue(&in.Start, req.Start)
	setValue(&in.End, req.End)
	setValue(&in.AllDay, req.AllDay)
	setValue(&in.TimeZone, req.TimeZone)
	setValue(&in.Recurrence, req.Recurrence)
	if req.Description.Set {
		in.Description = optionalTrimmed(req.Description.Value)
	}
	if req.Location.Set {
		in.Location = optionalTrimmed(req.Location.Value)
	}
	if req.RecurrenceUntil.Set {
		in.RecurrenceUntil = nil
		if v := req.RecurrenceUntil.Value; v != nil {
			in.RecurrenceUntil = &v.Time
		}
	}
	for _, l := range []struct {
		field string
		ids   *[]string
		sent  optional[[]string]
	}{{"groupIds", &in.GroupIDs, req.GroupIDs}, {"sectionIds", &in.SectionIDs, req.SectionIDs}, {"roleIds", &in.RoleIDs, req.RoleIDs}} {
		if l.sent.Set && l.sent.Value == nil {
			return settingsError(l.field + " must be a list")
		}
		setValue(l.ids, l.sent)
	}

	times := req.Start.Set || req.End.Set || req.AllDay.Set || req.TimeZone.Set
	series := req.Recurrence.Set || req.RecurrenceUntil.Set
	switch {
	case req.Description.Set && in.Description != nil && len(*in.Description) > 5000:
		return settingsError("description is too long")
	case req.Location.Set && in.Location != nil && len(*in.Location) > 200:
		return settingsError("location is too long")
	case req.Title.Set && (in.Title == "" || len(in.Title) > 200):
		return settingsError("title is required (at most 200 characters)")
	case req.Category.Set && (in.Category == "" || in.Category != stored.Category) && !store.ValidEventCategory(in.Category):
		return settingsError("category must be training, festival, meeting, competition, assembly or other")
	case in.Recurrence != stored.Recurrence && !store.ValidEventRecurrence(in.Recurrence):
		return settingsError("recurrence must be none, weekly, biweekly or monthly")
	case (req.Category.Set || req.Recurrence.Set) && in.Category == store.EventAssembly && in.Recurrence != store.RecurNone:
		return settingsError("an assembly does not recur (recurrence must be none)")
	case req.AllDay.Set && req.AllDay.Value == nil:
		return settingsError("allDay must be true or false")
	case times && (in.Start.IsZero() || in.End.Before(in.Start)):
		return settingsError("end must not be before start")
	case times && in.End.Sub(in.Start) > 366*24*time.Hour:
		return settingsError("an event lasts at most one year")
	case in.TimeZone != stored.TimeZone && !validTimeZone(in.TimeZone):
		return settingsError("timeZone must be an IANA time zone such as Europe/Berlin")
	// The end of an event that does not recur has no effect, so a stored one
	// does not matter.
	case (times || series) && in.RecurrenceUntil != nil && (req.RecurrenceUntil.Set || in.Recurrence != store.RecurNone) &&
		in.RecurrenceUntil.Before(store.EventDay(in.Start, in.TimeZone)):
		return settingsError("recurrenceUntil must not be before the start date")
	}
	return nil
}

// validTimeZone reports whether name can be loaded. An empty one would load as
// UTC.
func validTimeZone(name string) bool {
	_, err := time.LoadLocation(name)
	return err == nil && name != ""
}

func audienceFilter(group, section, role *string) store.AudienceFilter {
	var f store.AudienceFilter
	if group != nil {
		f.GroupID = *group
	}
	if section != nil {
		f.SectionID = *section
	}
	if role != nil {
		f.RoleID = *role
	}
	return f
}

// ListEvents: GET /api/v2/events.
func (a *API) ListEvents(w http.ResponseWriter, r *http.Request, params openapi.ListEventsParams) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, false, "events", db.ScopeMembersCore) {
		return
	}
	from, to := params.From.Time, params.To.Time
	if to.Before(from) || to.Sub(from) > maxEventRangeDays*24*time.Hour {
		badRequest(w, "to must be after from and at most 400 days later")
		return
	}
	events, err := st.ListEvents(r.Context())
	if err != nil {
		writeStoreError(w, err, "", "failed to list events")
		return
	}
	occ := store.Occurrences(events, from, to, audienceFilter(params.GroupId, params.SectionId, params.RoleId))
	out := make([]openapi.EventOccurrence, 0, len(occ))
	for _, o := range occ {
		out = append(out, toAPIOccurrence(o))
	}
	writeJSON(w, http.StatusOK, out)
}

// CreateEvent: POST /api/v2/events.
func (a *API) CreateEvent(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, true, "events", db.ScopeMembersCore) {
		return
	}
	req, ok := decodeEvent(w, r)
	if !ok {
		return
	}
	in, err := req.newEvent()
	if err != nil {
		writeSettingsError(w, err, "failed to create event")
		return
	}
	if !newAssemblyAccess(w, r, in.Category) {
		return
	}
	e, err := st.CreateEvent(r.Context(), in)
	if err != nil {
		writeStoreError(w, err, "", "failed to create event")
		return
	}
	st.Audit(r.Context(), "CREATE", "Event", e.ID, currentUserID(r))
	writeJSON(w, http.StatusCreated, toAPIEvent(e))
}

// GetEvent: GET /api/v2/events/{id}.
func (a *API) GetEvent(w http.ResponseWriter, r *http.Request, id string) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, false, "events", db.ScopeMembersCore) {
		return
	}
	e, err := st.GetEvent(r.Context(), id)
	if err != nil {
		writeStoreError(w, err, "event not found", "failed to load event")
		return
	}
	writeJSON(w, http.StatusOK, toAPIEvent(e))
}

// UpdateEvent: PUT /api/v2/events/{id} changes the fields of the request
// (eventRequest) and answers the stored event.
func (a *API) UpdateEvent(w http.ResponseWriter, r *http.Request, id string) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, true, "events", db.ScopeMembersCore) {
		return
	}
	req, ok := decodeEvent(w, r)
	if !ok {
		return
	}
	e, err := st.UpdateEvent(r.Context(), id, req.apply, mayEditAssemblies(r))
	if err != nil {
		writeAssemblyError(w, err, "event not found", "failed to update event")
		return
	}
	st.Audit(r.Context(), "UPDATE", "Event", id, currentUserID(r))
	writeJSON(w, http.StatusOK, toAPIEvent(e))
}

// DeleteEvent: DELETE /api/v2/events/{id}.
func (a *API) DeleteEvent(w http.ResponseWriter, r *http.Request, id string) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, true, "events", db.ScopeMembersCore) {
		return
	}
	if err := st.DeleteEvent(r.Context(), id, mayEditAssemblies(r)); err != nil {
		writeAssemblyError(w, err, "event not found", "failed to delete event")
		return
	}
	st.Audit(r.Context(), "DELETE", "Event", id, currentUserID(r))
	w.WriteHeader(http.StatusNoContent)
}

// AddEventException: POST /api/v2/events/{id}/exceptions.
func (a *API) AddEventException(w http.ResponseWriter, r *http.Request, id string) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, true, "events", db.ScopeMembersCore) {
		return
	}
	var req openapi.EventExceptionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&req); err != nil || req.Date.IsZero() {
		badRequest(w, "date (YYYY-MM-DD) is required")
		return
	}
	e, err := st.SetEventException(r.Context(), id, req.Date.Time, true, mayEditAssemblies(r))
	if err != nil {
		writeAssemblyError(w, err, "event not found", "failed to exclude occurrence")
		return
	}
	st.Audit(r.Context(), "UPDATE", "Event", id, currentUserID(r))
	writeJSON(w, http.StatusOK, toAPIEvent(e))
}

// RemoveEventException: DELETE /api/v2/events/{id}/exceptions/{date}.
func (a *API) RemoveEventException(w http.ResponseWriter, r *http.Request, id string, date openapi_types.Date) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, true, "events", db.ScopeMembersCore) {
		return
	}
	e, err := st.SetEventException(r.Context(), id, date.Time, false, mayEditAssemblies(r))
	if err != nil {
		writeAssemblyError(w, err, "event not found", "failed to restore occurrence")
		return
	}
	st.Audit(r.Context(), "UPDATE", "Event", id, currentUserID(r))
	writeJSON(w, http.StatusOK, toAPIEvent(e))
}

// ExportEventIcs: GET /api/v2/events/{id}/ics.
func (a *API) ExportEventIcs(w http.ResponseWriter, r *http.Request, id string, params openapi.ExportEventIcsParams) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, false, "events", db.ScopeMembersCore) {
		return
	}
	e, err := st.GetEvent(r.Context(), id)
	if err != nil {
		writeStoreError(w, err, "event not found", "failed to load event")
		return
	}
	var occ []store.Occurrence
	if params.Date != nil {
		o, found := store.OccurrenceOn(&e, params.Date.Time)
		if !found {
			writeJSON(w, http.StatusNotFound, openapi.ErrorResponse{Error: "the event has no occurrence on this date"})
			return
		}
		occ = []store.Occurrence{o}
	} else {
		from, to := defaultExportRange(time.Now())
		if e.Recurrence == store.RecurNone {
			from, to = e.Start.AddDate(0, 0, -1), e.End.AddDate(0, 0, 1)
		}
		occ = store.Occurrences([]store.Event{e}, from, to, store.AudienceFilter{})
	}
	writeICS(w, r, slug(e.Title), e.Title, occ)
}

// ExportCalendarIcs: GET /api/v2/calendar.ics.
func (a *API) ExportCalendarIcs(w http.ResponseWriter, r *http.Request, params openapi.ExportCalendarIcsParams) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, false, "events", db.ScopeMembersCore) {
		return
	}
	from, to := defaultExportRange(time.Now())
	if params.From != nil {
		from = params.From.Time
	}
	if params.To != nil {
		to = params.To.Time
	}
	if to.Before(from) || to.Sub(from) > maxExportRangeDays*24*time.Hour {
		badRequest(w, "to must be after from and at most three years later")
		return
	}
	events, err := st.ListEvents(r.Context())
	if err != nil {
		writeStoreError(w, err, "", "failed to list events")
		return
	}
	occ := store.Occurrences(events, from, to, audienceFilter(params.GroupId, params.SectionId, params.RoleId))
	writeICS(w, r, "calendar", "Open ClubManager", occ)
}

func defaultExportRange(now time.Time) (time.Time, time.Time) {
	return now.AddDate(0, 0, -exportPastDays), now.AddDate(0, 0, exportFutureDays)
}

// categoryNames are the CATEGORIES written to .ics files, by language.
var categoryNames = map[string]map[string]string{
	"de": {store.EventTraining: "Training", store.EventFestival: "Fest", store.EventMeeting: "Versammlung",
		store.EventCompetition: "Wettkampf", store.EventAssembly: "Mitgliederversammlung", store.EventOther: "Sonstiges"},
	"fr": {store.EventTraining: "Entraînement", store.EventFestival: "Fête", store.EventMeeting: "Assemblée",
		store.EventCompetition: "Compétition", store.EventAssembly: "Assemblée générale", store.EventOther: "Autre"},
	"en": {store.EventTraining: "Training", store.EventFestival: "Festival", store.EventMeeting: "Meeting",
		store.EventCompetition: "Competition", store.EventAssembly: "General meeting", store.EventOther: "Other"},
}

func writeICS(w http.ResponseWriter, r *http.Request, filename, name string, occ []store.Occurrence) {
	lang := "en"
	if al := strings.ToLower(r.Header.Get("Accept-Language")); len(al) >= 2 {
		if _, ok := categoryNames[al[:2]]; ok {
			lang = al[:2]
		}
	}
	events := make([]ical.Event, 0, len(occ))
	for _, o := range occ {
		e := o.Event
		ev := ical.Event{
			UID:     e.ID + "-" + strings.ReplaceAll(o.Date, "-", "") + "@open-clubmanager",
			Summary: e.Title, Start: o.Start, End: o.End, AllDay: e.AllDay,
			Categories: []string{categoryNames[lang][e.Category]},
		}
		if e.Description != nil {
			ev.Description = *e.Description
		}
		if e.Location != nil {
			ev.Location = *e.Location
		}
		events = append(events, ev)
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`.ics"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(ical.Calendar(name, events, time.Now())))
}

// slug turns a title into a safe ASCII file name.
func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case r == 'ä':
			b.WriteString("ae")
		case r == 'ö':
			b.WriteString("oe")
		case r == 'ü':
			b.WriteString("ue")
		case r == 'ß':
			b.WriteString("ss")
		default:
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" || len(out) > 60 {
		if len(out) > 60 {
			return strings.Trim(out[:60], "-")
		}
		return "event"
	}
	return out
}
