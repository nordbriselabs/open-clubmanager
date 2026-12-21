package handlers

import (
	"context"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/report"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// votingRollEntryJSON is a member on the voting roll: number and name only,
// never birthday, contact or bank data.
type votingRollEntryJSON struct {
	MemberID  string `json:"memberId"`
	Number    int    `json:"number"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName"`
}

type votingRollJSON struct {
	EventID         string                `json:"eventId"`
	Date            string                `json:"date"`
	MinAge          int                   `json:"minAge"`
	Eligible        []votingRollEntryJSON `json:"eligible"`
	WithoutBirthday []votingRollEntryJSON `json:"withoutBirthday"`
	Underage        int                   `json:"underage"`
}

func toVotingRollEntries(list []report.VotingRollEntry) []votingRollEntryJSON {
	out := make([]votingRollEntryJSON, 0, len(list))
	for _, e := range list {
		out = append(out, votingRollEntryJSON{MemberID: e.MemberID, Number: e.Number, FirstName: e.FirstName, LastName: e.LastName})
	}
	return out
}

// votingRoll checks access, runs check (when set) and then loads the
// assembly of the request and builds its voting roll. It answers the request
// itself and returns false on an error. It also returns the store it read
// from, for further reads of the same request.
func (a *API) votingRoll(w http.ResponseWriter, r *http.Request, check func() bool) (*store.Store, store.Assembly, report.VotingRollReport, bool) {
	fail := func() (*store.Store, store.Assembly, report.VotingRollReport, bool) {
		return nil, store.Assembly{}, report.VotingRollReport{}, false
	}
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, false) || (check != nil && !check()) {
		return fail()
	}
	as, err := st.GetAssembly(r.Context(), chi.URLParam(r, "eventId"))
	if err != nil {
		writeStoreError(w, err, "assembly not found", "failed to load assembly")
		return fail()
	}
	roll, err := votingRollOf(r.Context(), st, as)
	if err != nil {
		writeStoreError(w, err, "", "failed to load members")
		return fail()
	}
	return st, as, roll, true
}

// votingRollOf builds the voting roll of a loaded assembly from the live
// members.
func votingRollOf(ctx context.Context, st *store.Store, as store.Assembly) (report.VotingRollReport, error) {
	members, _, err := st.ListMembers(ctx, store.MemberFilter{})
	if err != nil {
		return report.VotingRollReport{}, err
	}
	return report.VotingRoll(members, as.Event.Title, as.Day(), as.VotingMinAge), nil
}

// presentOnRoll counts the members recorded present at a loaded assembly
// against its voting roll (report.AssemblyQuorum). The quorum (#321) and the
// vote check of resolutions (#322) both count this way, so they always agree
// on who is a present voter.
func presentOnRoll(ctx context.Context, st *store.Store, as store.Assembly, roll report.VotingRollReport) (report.QuorumReport, error) {
	present, err := st.PresentMembers(ctx, as)
	if err != nil {
		return report.QuorumReport{}, err
	}
	return report.AssemblyQuorum(roll, present, as.Quorum), nil
}

// GetVotingRoll returns who may vote at an assembly: the members on the day
// of the meeting with the minimum age, and apart from them the members
// without birthday: GET /api/v2/assemblies/{eventId}/voting-roll. Every login
// that may read assemblies gets it.
func (a *API) GetVotingRoll(w http.ResponseWriter, r *http.Request) {
	_, as, roll, ok := a.votingRoll(w, r, nil)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, votingRollJSON{EventID: as.Event.ID, Date: roll.Date.Format(dateLayout), MinAge: roll.MinAge,
		Eligible: toVotingRollEntries(roll.Eligible), WithoutBirthday: toVotingRollEntries(roll.NoBirthday), Underage: roll.Underage})
}

// quorumJSON says whether an assembly has a quorum: counts only, no names.
type quorumJSON struct {
	EventID                string `json:"eventId"`
	Date                   string `json:"date"`
	QuorumKind             string `json:"quorumKind"`
	QuorumValue            int    `json:"quorumValue"`
	Eligible               int    `json:"eligible"`
	PresentEligible        int    `json:"presentEligible"`
	PresentWithoutBirthday int    `json:"presentWithoutBirthday"`
	PresentWithoutVote     int    `json:"presentWithoutVote"`
	Required               int    `json:"required"`
	Quorate                bool   `json:"quorate"`
}

// GetQuorum returns whether an assembly has a quorum: the members of the
// voting roll recorded present at the occurrence on the day of the meeting
// (event_attendance) against the assembly's quorum:
// GET /api/v2/assemblies/{eventId}/quorum. Same rights as the voting roll.
func (a *API) GetQuorum(w http.ResponseWriter, r *http.Request) {
	st, as, roll, ok := a.votingRoll(w, r, nil)
	if !ok {
		return
	}
	q, err := presentOnRoll(r.Context(), st, as, roll)
	if err != nil {
		writeStoreError(w, err, "", "failed to load attendance")
		return
	}
	writeJSON(w, http.StatusOK, quorumJSON{EventID: as.Event.ID, Date: q.Date.Format(dateLayout), QuorumKind: q.Quorum.Kind,
		QuorumValue: q.Quorum.Value, Eligible: q.Eligible, PresentEligible: q.PresentEligible,
		PresentWithoutBirthday: q.PresentWithoutBirthday, PresentWithoutVote: q.PresentWithoutVote,
		Required: q.Required, Quorate: q.Quorate})
}

// DownloadVotingRoll downloads the voting roll with a signature column as
// CSV, XLSX or PDF: GET /api/v2/assemblies/{eventId}/voting-roll/download?format=csv|xlsx|pdf.
// It holds no contact or bank data.
func (a *API) DownloadVotingRoll(w http.ResponseWriter, r *http.Request) {
	var format string
	st, _, roll, ok := a.votingRoll(w, r, func() bool {
		var ok bool
		format, ok = reportFormat(w, r)
		return ok
	})
	if !ok {
		return
	}
	l := report.Labels(requestLanguage(r))
	name := "voting-roll-" + roll.Date.Format(dateLayout)
	switch format {
	case "csv":
		writeRendered(w, name, format, func(w io.Writer) error { return roll.CSV(w, l) })
		return
	case "xlsx":
		writeRendered(w, name, format, func(w io.Writer) error { return roll.XLSX(w, l) })
		return
	}
	style, ok := a.pdfStyle(w, r, st, true)
	if !ok {
		return
	}
	writeReport(w, name, format, roll.PDF(l, style))
}
