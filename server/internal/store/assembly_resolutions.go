package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Outcomes of a resolution.
const (
	OutcomeAdopted  = "adopted"
	OutcomeRejected = "rejected"
)

// MaxVotes is the largest number of votes of one kind a resolution takes.
const MaxVotes = 1_000_000

// ErrInvalidResolution is returned when a resolution to write has no text,
// a vote count out of 0..MaxVotes or an unknown outcome.
var ErrInvalidResolution = errors.New("invalid resolution")

// Resolution is a resolution (Beschluss) taken on an agenda item of an
// assembly with its counted votes. Only counted results are recorded, never
// single votes.
type Resolution struct {
	ID           string
	AgendaItemID string
	Text         string
	VotesYes     int
	VotesNo      int
	VotesAbstain int
	// Outcome is the result the user confirmed: OutcomeAdopted or
	// OutcomeRejected. It may differ from SuggestOutcome, for example when
	// the statutes ask for a qualified majority.
	Outcome string
	// Election is set when the resolution is an election of a member to a
	// club office (roles); nil otherwise.
	Election  *ResolutionElection
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Votes returns the number of votes recorded, abstentions included.
func (r Resolution) Votes() int { return r.VotesYes + r.VotesNo + r.VotesAbstain }

// ResolutionInput is the writable part of a resolution.
type ResolutionInput struct {
	Text         string
	VotesYes     int
	VotesNo      int
	VotesAbstain int
	Outcome      string
	// Election marks the resolution as an election; nil means none, unless
	// KeepElection is set: then the stored election stays as it is, so a
	// client that does not send it never clears one set elsewhere.
	Election     *Election
	KeepElection bool
}

// ValidOutcome reports whether o is a known outcome.
func ValidOutcome(o string) bool { return o == OutcomeAdopted || o == OutcomeRejected }

// SuggestOutcome returns the outcome by simple majority of the votes cast:
// adopted when there are more yes than no votes. Abstentions do not count; a
// tie is rejected.
func SuggestOutcome(yes, no int) string {
	if yes > no {
		return OutcomeAdopted
	}
	return OutcomeRejected
}

func (in ResolutionInput) normalized() (ResolutionInput, error) {
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" || !ValidOutcome(in.Outcome) {
		return in, ErrInvalidResolution
	}
	for _, n := range []int{in.VotesYes, in.VotesNo, in.VotesAbstain} {
		if n < 0 || n > MaxVotes {
			return in, ErrInvalidResolution
		}
	}
	if in.Election != nil {
		e := Election{RoleID: strings.TrimSpace(in.Election.RoleID), MemberID: strings.TrimSpace(in.Election.MemberID)}
		if e.RoleID == "" || e.MemberID == "" {
			return in, ErrInvalidElection
		}
		in.Election = &e
	}
	return in, nil
}

func (in ResolutionInput) row() row {
	r := row{"text": in.Text, "votes_yes": in.VotesYes, "votes_no": in.VotesNo,
		"votes_abstain": in.VotesAbstain, "outcome": in.Outcome}
	switch {
	case in.Election != nil:
		r["election_role_id"], r["election_member_id"] = in.Election.RoleID, in.Election.MemberID
	case !in.KeepElection:
		r["election_role_id"], r["election_member_id"] = nil, nil
	}
	return r
}

// liveResolutionWhere selects a live resolution by id whose agenda item is
// live and belongs to the assembly (args: id, event id).
const liveResolutionWhere = `id = ? AND deleted_at IS NULL AND agenda_item_id IN
	(SELECT id FROM assembly_agenda_items WHERE event_id = ? AND deleted_at IS NULL)`

const resolutionColumns = `r.id, r.agenda_item_id, r.text, r.votes_yes, r.votes_no, r.votes_abstain, r.outcome, r.created_at, r.updated_at,
	r.election_role_id, r.election_member_id, er.name, em.first_name, em.last_name,
	EXISTS (SELECT 1 FROM member_roles mr WHERE mr.member_id = r.election_member_id
		AND mr.role_id = r.election_role_id AND mr.deleted_at IS NULL)`

// resolutionJoins joins the live agenda item i of a resolution r and the
// live role er and member em of its election.
const resolutionJoins = ` JOIN assembly_agenda_items i ON i.id = r.agenda_item_id AND i.deleted_at IS NULL
	LEFT JOIN roles er ON er.id = r.election_role_id AND er.deleted_at IS NULL
	LEFT JOIN members em ON em.id = r.election_member_id AND em.deleted_at IS NULL`

func scanResolution(sc interface{ Scan(...any) error }) (Resolution, error) {
	var r Resolution
	var yes, no, abstain, outcome any
	var created, updated string
	var roleID, memberID, roleName, first, last sql.NullString
	var held bool
	if err := sc.Scan(&r.ID, &r.AgendaItemID, &r.Text, &yes, &no, &abstain, &outcome, &created, &updated,
		&roleID, &memberID, &roleName, &first, &last, &held); err != nil {
		return Resolution{}, err
	}
	// Half an election (one column set, possible only through sync) reads
	// as none.
	if roleID.String != "" && memberID.String != "" {
		e := &ResolutionElection{RoleID: roleID.String, RoleName: roleName.String, RoleRemoved: !roleName.Valid,
			MemberID: memberID.String, MemberFirstName: first.String, MemberLastName: last.String, MemberRemoved: !first.Valid}
		e.Held = held && !e.RoleRemoved && !e.MemberRemoved
		r.Election = e
	}
	// Rows also arrive through sync without the store's checks: an invalid
	// count reads as 0 and an unknown outcome as the suggestion, so reading
	// never breaks.
	r.VotesYes, r.VotesNo, r.VotesAbstain = detailInt(yes, MaxVotes, 0), detailInt(no, MaxVotes, 0), detailInt(abstain, MaxVotes, 0)
	if o, ok := outcome.(string); ok && ValidOutcome(o) {
		r.Outcome = o
	} else {
		r.Outcome = SuggestOutcome(r.VotesYes, r.VotesNo)
	}
	r.CreatedAt, r.UpdatedAt = parseTime(created), parseTime(updated)
	return r, nil
}

// ListResolutions returns the live resolutions of the live agenda items of
// an assembly, in the order of the agenda, then by id (UUIDv7, so in the
// order they were recorded). ErrNotFound when eventID is no live assembly.
func (s *Store) ListResolutions(ctx context.Context, eventID string) ([]Resolution, error) {
	a, err := s.GetAssembly(ctx, eventID)
	if err != nil {
		return nil, err
	}
	return s.AssemblyResolutions(ctx, a)
}

// AssemblyResolutions is ListResolutions for an assembly the caller has
// already loaded.
func (s *Store) AssemblyResolutions(ctx context.Context, a Assembly) ([]Resolution, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+resolutionColumns+` FROM assembly_resolutions r`+resolutionJoins+`
		WHERE i.event_id = ? AND r.deleted_at IS NULL
		ORDER BY i.position, i.id, r.id`, a.Event.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Resolution{}
	for rows.Next() {
		r, err := scanResolution(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) getResolution(ctx context.Context, eventID, id string) (Resolution, error) {
	r, err := scanResolution(s.db.QueryRowContext(ctx, `SELECT `+resolutionColumns+` FROM assembly_resolutions r`+resolutionJoins+`
		WHERE r.id = ? AND i.event_id = ? AND r.deleted_at IS NULL`, id, eventID))
	return r, mapErr(err)
}

// CreateResolution records a resolution on a live agenda item of an
// assembly. ErrNotFound when the item is not a live item of that assembly.
func (s *Store) CreateResolution(ctx context.Context, eventID, itemID string, in ResolutionInput) (Resolution, error) {
	in, err := in.normalized()
	if err != nil {
		return Resolution{}, err
	}
	id := db.NewID()
	err = s.inWriteTx(ctx, func(w *writer) error {
		if err := liveAssembly(w, eventID); err != nil {
			return err
		}
		ok, err := w.exists(`SELECT 1 FROM assembly_agenda_items WHERE id = ? AND event_id = ? AND deleted_at IS NULL`, itemID, eventID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if err := checkElection(w, in.Election); err != nil {
			return err
		}
		values := in.row()
		values["id"], values["agenda_item_id"], values["created_at"] = id, itemID, db.Now()
		return w.insert("assembly_resolutions", values)
	})
	if err != nil {
		return Resolution{}, err
	}
	return s.getResolution(ctx, eventID, id)
}

// UpdateResolution changes text, votes and outcome of a live resolution of
// an assembly.
func (s *Store) UpdateResolution(ctx context.Context, eventID, id string, in ResolutionInput) (Resolution, error) {
	in, err := in.normalized()
	if err != nil {
		return Resolution{}, err
	}
	err = s.inWriteTx(ctx, func(w *writer) error {
		if err := liveAssembly(w, eventID); err != nil {
			return err
		}
		if err := checkElection(w, in.Election); err != nil {
			return err
		}
		return affected(w.update("assembly_resolutions", liveResolutionWhere, []any{id, eventID}, in.row()))
	})
	if err != nil {
		return Resolution{}, err
	}
	return s.getResolution(ctx, eventID, id)
}

// DeleteResolution tombstones a live resolution of an assembly.
func (s *Store) DeleteResolution(ctx context.Context, eventID, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		if err := liveAssembly(w, eventID); err != nil {
			return err
		}
		return affected(w.update("assembly_resolutions", liveResolutionWhere, []any{id, eventID}, row{"deleted_at": db.Now()}))
	})
}

// tombstoneResolutions tombstones the live resolutions of the agenda items
// selected by itemWhere (a condition on assembly_agenda_items).
func tombstoneResolutions(w *writer, itemWhere string, args ...any) error {
	_, err := w.update("assembly_resolutions", `deleted_at IS NULL AND agenda_item_id IN
		(SELECT id FROM assembly_agenda_items WHERE `+itemWhere+`)`, args, row{"deleted_at": db.Now()})
	return err
}
