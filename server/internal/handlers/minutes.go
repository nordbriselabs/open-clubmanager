package handlers

import (
	"net/http"

	"github.com/nordbriselabs/open-clubmanager/server/internal/report"
)

// AssemblyMinutes downloads the minutes of an assembly as PDF, in the
// language of Accept-Language and in the print template, headed by the club
// name for printouts: GET /api/v2/assemblies/{eventId}/minutes. Attendance
// and quorum are counted as for GetQuorum, the resolutions are those of
// ListResolutions. It needs the same rights as reading the assembly; without
// a club name for printouts it answers 409 CLUB_NAME_MISSING. The PDF is
// built on every request and never stored.
func (a *API) AssemblyMinutes(w http.ResponseWriter, r *http.Request) {
	st, as, roll, ok := a.votingRoll(w, r, nil)
	if !ok {
		return
	}
	style, ok := a.clubStyle(w, r, st, "minutes")
	if !ok {
		return
	}
	q, err := presentOnRoll(r.Context(), st, as, roll)
	if err != nil {
		writeStoreError(w, err, "", "failed to load attendance")
		return
	}
	res, err := st.AssemblyResolutions(r.Context(), as)
	if err != nil {
		writeStoreError(w, err, "", "failed to load resolutions")
		return
	}
	name := "minutes-" + as.Day().Format(dateLayout)
	writeReport(w, name, "pdf", report.Minutes(as, q, res, report.Labels(requestLanguage(r)), style))
}
