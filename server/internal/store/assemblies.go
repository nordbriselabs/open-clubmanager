package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// EventAssembly is the category of a general meeting (Mitgliederversammlung).
// Its details and agenda are in the tables assemblies and
// assembly_agenda_items (docs/data-model.md).
const EventAssembly = "assembly"

// DefaultNoticeDays is the period of notice of a new assembly, in days.
const DefaultNoticeDays = 14

// ErrAgendaChanged is returned when a reorder does not name every live agenda
// item of the assembly exactly once, for example because an item was added or
// deleted in the meantime (also on another device).
var ErrAgendaChanged = errors.New("agenda changed")

// ErrAssemblyForbidden is returned when a write would change an event that
// is, or would become, an assembly and the caller may not edit assemblies.
var ErrAssemblyForbidden = errors.New("assembly may not be changed")

// checkAssemblyRight refuses, inside the write transaction, a write to the
// live event id when it is stored as an assembly or newCategory makes it one
// and mayEditAssemblies is false. Reading the stored category in the same
// transaction as the write closes the gap in which a sync apply could turn
// the event into an assembly. An unknown event passes; the write then
// reports ErrNotFound.
func checkAssemblyRight(w *writer, id, newCategory string, mayEditAssemblies bool) error {
	if mayEditAssemblies {
		return nil
	}
	if newCategory == EventAssembly {
		return ErrAssemblyForbidden
	}
	var category string
	err := w.QueryRowContext(w.ctx, `SELECT category FROM events WHERE id = ? AND deleted_at IS NULL`, id).Scan(&category)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if category == EventAssembly {
		return ErrAssemblyForbidden
	}
	return nil
}

// AgendaItem is one item of an assembly's agenda.
type AgendaItem struct {
	ID          string
	Position    int
	Title       string
	Description *string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// AgendaItemInput is the writable part of an agenda item.
type AgendaItemInput struct {
	Title       string
	Description *string
}

// Assembly is an event of category assembly with its details and agenda.
type Assembly struct {
	Event      Event
	NoticeDays int
	// Agenda is ordered by position, then id.
	Agenda []AgendaItem
}

// Notice is the state of an assembly's period of notice on one day.
type Notice struct {
	// Deadline is the last local date (DateLayout) on which the invitation
	// keeps the period of notice: the meeting day minus NoticeDays.
	Deadline string
	// DaysLeft counts the calendar days from today to the meeting day;
	// negative once the meeting day has passed.
	DaysLeft int
	// Short reports that fewer than NoticeDays days are left until the
	// meeting day, so the period of notice can no longer be kept. A past
	// meeting is never short.
	Short bool
}

// Notice returns the state of the period of notice at now. Days are calendar
// days in the time zone of the event (an unknown zone counts as UTC), so a
// switch to or from summer time changes nothing.
func (a Assembly) Notice(now time.Time) Notice {
	loc := eventLocation(&a.Event)
	start, today := a.Event.Start.In(loc), now.In(loc)
	meeting := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	left := daysBetween(today, start)
	return Notice{
		Deadline: meeting.AddDate(0, 0, -a.NoticeDays).Format(DateLayout),
		DaysLeft: left,
		Short:    left >= 0 && left < a.NoticeDays,
	}
}

// ListAssemblies returns every live event of category assembly, ordered by
// start, with details and agenda.
func (s *Store) ListAssemblies(ctx context.Context) ([]Assembly, error) {
	events, err := s.ListEvents(ctx)
	if err != nil {
		return nil, err
	}
	result := []Assembly{}
	index := map[string]int{}
	for _, e := range events {
		if e.Category != EventAssembly {
			continue
		}
		index[e.ID] = len(result)
		result = append(result, Assembly{Event: e, NoticeDays: DefaultNoticeDays, Agenda: []AgendaItem{}})
	}
	if len(result) == 0 {
		return result, nil
	}
	if err := s.loadAssemblyDetails(ctx, "", result, index); err != nil {
		return nil, err
	}
	return result, nil
}

// GetAssembly returns the live event of category assembly with its details
// and agenda, or ErrNotFound.
func (s *Store) GetAssembly(ctx context.Context, eventID string) (Assembly, error) {
	e, err := s.GetEvent(ctx, eventID)
	if err != nil {
		return Assembly{}, err
	}
	if e.Category != EventAssembly {
		return Assembly{}, ErrNotFound
	}
	list := []Assembly{{Event: e, NoticeDays: DefaultNoticeDays, Agenda: []AgendaItem{}}}
	if err := s.loadAssemblyDetails(ctx, eventID, list, map[string]int{eventID: 0}); err != nil {
		return Assembly{}, err
	}
	return list[0], nil
}

// loadAssemblyDetails fills period of notice and agenda of the assemblies in
// list (index maps event id to position), for one event or, with eventID
// empty, for all. An assembly without live row keeps the defaults.
func (s *Store) loadAssemblyDetails(ctx context.Context, eventID string, list []Assembly, index map[string]int) error {
	filter, args := "", []any(nil)
	if eventID != "" {
		filter, args = ` AND event_id = ?`, []any{eventID}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT event_id, notice_days FROM assemblies WHERE deleted_at IS NULL`+filter, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var days int
		if err := rows.Scan(&id, &days); err != nil {
			rows.Close()
			return err
		}
		if i, ok := index[id]; ok {
			list[i].NoticeDays = days
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rows, err = s.db.QueryContext(ctx, `SELECT event_id, id, position, title, description, created_at, updated_at
		FROM assembly_agenda_items WHERE deleted_at IS NULL`+filter+` ORDER BY position, id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		it, err := scanAgendaItem(rows, &id)
		if err != nil {
			return err
		}
		if i, ok := index[id]; ok {
			list[i].Agenda = append(list[i].Agenda, it)
		}
	}
	return rows.Err()
}

func scanAgendaItem(sc interface{ Scan(...any) error }, eventID *string) (AgendaItem, error) {
	var it AgendaItem
	var desc sql.NullString
	var created, updated string
	if err := sc.Scan(eventID, &it.ID, &it.Position, &it.Title, &desc, &created, &updated); err != nil {
		return AgendaItem{}, err
	}
	it.Description = nullStr(desc)
	it.CreatedAt, it.UpdatedAt = parseTime(created), parseTime(updated)
	return it, nil
}

func (s *Store) getAgendaItem(ctx context.Context, eventID, id string) (AgendaItem, error) {
	var ev string
	it, err := scanAgendaItem(s.db.QueryRowContext(ctx, `SELECT event_id, id, position, title, description, created_at, updated_at
		FROM assembly_agenda_items WHERE id = ? AND event_id = ? AND deleted_at IS NULL`, id, eventID), &ev)
	return it, mapErr(err)
}

// ensureAssembly makes sure the live event eventID of category assembly has
// a live assemblies row: it is inserted with the default period of notice or
// revived when tombstoned. Other events give ErrNotFound.
func ensureAssembly(w *writer, eventID string) error {
	if err := liveAssembly(w, eventID); err != nil {
		return err
	}
	n, err := w.update("assemblies", `event_id = ?`, []any{eventID}, row{"deleted_at": nil})
	if err != nil || n > 0 {
		return err
	}
	return w.insert("assemblies", row{"event_id": eventID, "notice_days": DefaultNoticeDays, "created_at": db.Now()})
}

// SetAssemblyNoticeDays sets the period of notice of an assembly in days.
func (s *Store) SetAssemblyNoticeDays(ctx context.Context, eventID string, days int) (Assembly, error) {
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := ensureAssembly(w, eventID); err != nil {
			return err
		}
		_, err := w.update("assemblies", `event_id = ?`, []any{eventID}, row{"notice_days": days})
		return err
	})
	if err != nil {
		return Assembly{}, err
	}
	return s.GetAssembly(ctx, eventID)
}

// CreateAgendaItem adds an item at the end of an assembly's agenda.
func (s *Store) CreateAgendaItem(ctx context.Context, eventID string, in AgendaItemInput) (AgendaItem, error) {
	id := db.NewID()
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := ensureAssembly(w, eventID); err != nil {
			return err
		}
		var last int
		if err := w.QueryRowContext(w.ctx, `SELECT COALESCE(MAX(position), 0) FROM assembly_agenda_items
			WHERE event_id = ? AND deleted_at IS NULL`, eventID).Scan(&last); err != nil {
			return err
		}
		return w.insert("assembly_agenda_items", row{"id": id, "event_id": eventID, "position": last + 1,
			"title": in.Title, "description": strArg(in.Description), "created_at": db.Now()})
	})
	if err != nil {
		return AgendaItem{}, err
	}
	return s.getAgendaItem(ctx, eventID, id)
}

// UpdateAgendaItem changes title and description of a live agenda item.
func (s *Store) UpdateAgendaItem(ctx context.Context, eventID, id string, in AgendaItemInput) (AgendaItem, error) {
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := liveAssembly(w, eventID); err != nil {
			return err
		}
		return affected(w.update("assembly_agenda_items", `id = ? AND event_id = ? AND deleted_at IS NULL`, []any{id, eventID},
			row{"title": in.Title, "description": strArg(in.Description)}))
	})
	if err != nil {
		return AgendaItem{}, err
	}
	return s.getAgendaItem(ctx, eventID, id)
}

// DeleteAgendaItem tombstones a live agenda item. The positions of the
// others stay; they only order.
func (s *Store) DeleteAgendaItem(ctx context.Context, eventID, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		if err := liveAssembly(w, eventID); err != nil {
			return err
		}
		return affected(w.update("assembly_agenda_items", `id = ? AND event_id = ? AND deleted_at IS NULL`, []any{id, eventID},
			row{"deleted_at": db.Now()}))
	})
}

// ReorderAgenda puts the agenda into the order of ids, which must name every
// live item of the assembly exactly once (else ErrAgendaChanged and nothing is
// written). Positions become 1..n; only changed ones are written.
func (s *Store) ReorderAgenda(ctx context.Context, eventID string, ids []string) (Assembly, error) {
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := liveAssembly(w, eventID); err != nil {
			return err
		}
		rows, err := w.QueryContext(w.ctx, `SELECT id FROM assembly_agenda_items WHERE event_id = ? AND deleted_at IS NULL`, eventID)
		if err != nil {
			return err
		}
		live := map[string]bool{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			live[id] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) != len(live) || len(ids) == 0 {
			return ErrAgendaChanged
		}
		seen := map[string]bool{}
		for _, id := range ids {
			if !live[id] || seen[id] {
				return ErrAgendaChanged
			}
			seen[id] = true
		}
		for i, id := range ids {
			if _, err := w.update("assembly_agenda_items", `id = ?`, []any{id}, row{"position": i + 1}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Assembly{}, err
	}
	return s.GetAssembly(ctx, eventID)
}

// liveAssembly returns ErrNotFound unless eventID is a live event of
// category assembly.
func liveAssembly(w *writer, eventID string) error {
	var category string
	err := w.QueryRowContext(w.ctx, `SELECT category FROM events WHERE id = ? AND deleted_at IS NULL`, eventID).Scan(&category)
	if err != nil {
		return mapErr(err)
	}
	if category != EventAssembly {
		return ErrNotFound
	}
	return nil
}
