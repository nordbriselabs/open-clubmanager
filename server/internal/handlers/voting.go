package handlers

import (
	"bytes"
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
	members, _, err := st.ListMembers(r.Context(), store.MemberFilter{})
	if err != nil {
		writeStoreError(w, err, "", "failed to load members")
		return fail()
	}
	return st, as, report.VotingRoll(members, as.Event.Title, as.Day(), as.VotingMinAge), true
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
	present, err := st.PresentMembers(r.Context(), as)
	if err != nil {
		writeStoreError(w, err, "", "failed to load attendance")
		return
	}
	q := report.AssemblyQuorum(roll, present, as.Quorum)
	writeJSON(w, http.StatusOK, quorumJSON{EventID: as.Event.ID, Date: q.Date.Format(dateLayout), QuorumKind: q.Quorum.Kind,
		QuorumValue: q.Quorum.Value, Eligible: q.Eligible, PresentEligible: q.PresentEligible,
		PresentWithoutBirthday: q.PresentWithoutBirthday, PresentWithoutVote: q.PresentWithoutVote,
		Required: q.Required, Quorate: q.Quorate})
}

// DownloadVotingRoll downloads the voting roll with a signature column as
// CSV or PDF: GET /api/v2/assemblies/{eventId}/voting-roll/download?format=csv|pdf.
// It holds no contact or bank data.
func (a *API) DownloadVotingRoll(w http.ResponseWriter, r *http.Request) {
	var format string
	_, _, roll, ok := a.votingRoll(w, r, func() bool {
		var ok bool
		format, ok = reportFormat(w, r)
		return ok
	})
	if !ok {
		return
	}
	l := report.Labels(requestLanguage(r))
	name := "voting-roll-" + roll.Date.Format(dateLayout)
	if format == "csv" {
		var buf bytes.Buffer
		if err := roll.CSV(&buf, l); err != nil {
			writeStoreError(w, err, "", "failed to write report")
			return
		}
		writeReport(w, name, format, buf.Bytes())
		return
	}
	writeReport(w, name, format, roll.PDF(l, a.printClubName()))
}
