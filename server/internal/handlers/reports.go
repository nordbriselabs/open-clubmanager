package handlers

import (
	"bytes"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/report"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// maxReportRangeDays limits the period of a report (about ten years).
const maxReportRangeDays = 3660

// reportContentTypes are the download formats of the reports.
var reportContentTypes = map[string]string{
	"pdf":  "application/pdf",
	"csv":  "text/csv; charset=utf-8",
	"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
}

func reportFormat(w http.ResponseWriter, r *http.Request) (string, bool) {
	format := r.URL.Query().Get("format")
	if _, ok := reportContentTypes[format]; !ok {
		badRequest(w, "format must be csv, pdf or xlsx")
		return "", false
	}
	return format, true
}

// writeReport sends a rendered report as download.
func writeReport(w http.ResponseWriter, name, format string, body []byte) {
	w.Header().Set("Content-Type", reportContentTypes[format])
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.`+format+`"`)
	// Reports carry member and finance data; never keep them in a cache.
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// writeRendered renders a CSV or XLSX report into memory and sends it; a
// failed render sends an error and no partial file.
func writeRendered(w http.ResponseWriter, name, format string, render func(io.Writer) error) {
	var buf bytes.Buffer
	if err := render(&buf); err != nil {
		writeStoreError(w, err, "", "failed to write report")
		return
	}
	writeReport(w, name, format, buf.Bytes())
}

// mayReadColumn reports whether the login may see a member list column. Bank
// data needs a finance role on top of the device scope, so trainers and
// secretaries never get it.
func (a *API) mayReadColumn(r *http.Request, c report.Column) bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok || !a.collab.CanRead(r.Context(), c.Scope()) {
		return false
	}
	return c.Scope() != db.ScopeMembersBank || slices.Contains(financeEditors, claims.AppRole)
}

func namedEntityName(r *http.Request, st *store.Store, kind store.NamedKind, id string) string {
	list, err := st.ListNamed(r.Context(), kind)
	if err != nil {
		return ""
	}
	for _, n := range list {
		if n.ID == id {
			return n.Name
		}
	}
	return ""
}

// MemberListReport downloads the member list as CSV, XLSX or PDF:
// GET /api/v2/reports/members?from=&to=&status=active|joined|left|all
// &groupId=&sectionId=&columns=number,name,...&format=csv|xlsx|pdf.
func (a *API) MemberListReport(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, false, "members", db.ScopeMembersCore) {
		return
	}
	from, to, ok := parseRange(w, r, maxReportRangeDays)
	if !ok {
		return
	}
	format, ok := reportFormat(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	opts := report.MemberListOptions{From: from, To: to, Status: report.Status(q.Get("status")),
		GroupID: q.Get("groupId"), SectionID: q.Get("sectionId")}
	for _, c := range strings.Split(q.Get("columns"), ",") {
		if c = strings.TrimSpace(c); c != "" {
			opts.Columns = append(opts.Columns, report.Column(c))
		}
	}
	for _, c := range opts.Columns {
		if c.Valid() && !a.mayReadColumn(r, c) {
			code := "FORBIDDEN"
			writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "your role may not see the column " + string(c)})
			return
		}
	}
	l := report.Labels(requestLanguage(r))
	members, _, err := st.ListMembers(r.Context(), store.MemberFilter{})
	if err != nil {
		writeStoreError(w, err, "", "failed to load members")
		return
	}
	table, err := report.MemberList(members, opts, l)
	if err != nil {
		badRequest(w, err.Error())
		return
	}

	name := "members-" + from.Format(dateLayout) + "-" + to.Format(dateLayout)
	switch format {
	case "csv":
		writeRendered(w, name, format, table.CSV)
		return
	case "xlsx":
		writeRendered(w, name, format, func(w io.Writer) error { return table.XLSX(w, l) })
		return
	}
	var filter []string
	if opts.GroupID != "" {
		filter = append(filter, namedEntityName(r, st, store.Groups, opts.GroupID))
	}
	if opts.SectionID != "" {
		filter = append(filter, namedEntityName(r, st, store.Sections, opts.SectionID))
	}
	filterName := l.T("all")
	if len(filter) > 0 {
		filterName = strings.Join(filter, ", ")
	}
	style, ok := a.pdfStyle(w, r, st, true)
	if !ok {
		return
	}
	writeReport(w, name, format, table.PDF(l, from, to, filterName, style))
}

// CashReport downloads the cash report (income and expense by category with
// opening and closing balance) of a period as CSV, XLSX or PDF:
// GET /api/v2/reports/cash?from=&to=&format=csv|xlsx|pdf.
func (a *API) CashReport(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.financeAccess(w, r, false) {
		return
	}
	from, to, ok := parseRange(w, r, maxReportRangeDays)
	if !ok {
		return
	}
	format, ok := reportFormat(w, r)
	if !ok {
		return
	}
	list, err := st.ListTransactions(r.Context())
	if err != nil {
		writeStoreError(w, err, "", "failed to load transactions")
		return
	}
	l := report.Labels(requestLanguage(r))
	cash := report.Cash(list, from, to, l)
	name := "cash-report-" + from.Format(dateLayout) + "-" + to.Format(dateLayout)
	switch format {
	case "csv":
		writeRendered(w, name, format, cash.CSV)
		return
	case "xlsx":
		writeRendered(w, name, format, func(w io.Writer) error { return cash.XLSX(w, l) })
		return
	}
	style, ok := a.pdfStyle(w, r, st, true)
	if !ok {
		return
	}
	writeReport(w, name, format, cash.PDF(l, style))
}

// OutstandingFeesReport downloads the members who still owe fees due in a
// period, with amount due, paid and outstanding per member and in total, as
// CSV, XLSX or PDF: GET /api/v2/reports/outstanding-fees?from=&to=&format=csv|xlsx|pdf.
// Only finance roles on a device that may read finances get it; it holds no
// bank data.
func (a *API) OutstandingFeesReport(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.financeAccess(w, r, false) {
		return
	}
	from, to, ok := parseRange(w, r, maxReportRangeDays)
	if !ok {
		return
	}
	format, ok := reportFormat(w, r)
	if !ok {
		return
	}
	list, err := st.ReconcileFees(r.Context())
	if err != nil {
		writeStoreError(w, err, "", "failed to load member fees")
		return
	}
	l := report.Labels(requestLanguage(r))
	outstanding := report.Outstanding(list, from, to)
	name := "outstanding-fees-" + from.Format(dateLayout) + "-" + to.Format(dateLayout)
	switch format {
	case "csv":
		writeRendered(w, name, format, func(w io.Writer) error { return outstanding.CSV(w, l) })
		return
	case "xlsx":
		writeRendered(w, name, format, func(w io.Writer) error { return outstanding.XLSX(w, l) })
		return
	}
	style, ok := a.pdfStyle(w, r, st, true)
	if !ok {
		return
	}
	writeReport(w, name, format, outstanding.PDF(l, style))
}

// Years the census accepts.
const (
	minCensusYear = 1900
	maxCensusYear = 2999
)

// CensusReport downloads the membership census for the sports federations:
// the members on 1 January of year by DOSB age group and gender, for the
// whole club and per section, as CSV, XLSX or PDF:
// GET /api/v2/reports/census?year=&format=csv|xlsx|pdf. It needs the same rights
// as the member list and names no member.
func (a *API) CensusReport(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, false, "members", db.ScopeMembersCore) {
		return
	}
	raw := r.URL.Query().Get("year")
	year, err := strconv.Atoi(raw)
	if err != nil || len(raw) != 4 || year < minCensusYear || year > maxCensusYear {
		badRequest(w, "year (YYYY) is required, from 1900 to 2999")
		return
	}
	format, ok := reportFormat(w, r)
	if !ok {
		return
	}
	members, _, err := st.ListMembers(r.Context(), store.MemberFilter{})
	if err != nil {
		writeStoreError(w, err, "", "failed to load members")
		return
	}
	l := report.Labels(requestLanguage(r))
	census := report.Census(members, year)
	name := "census-" + raw
	switch format {
	case "csv":
		writeRendered(w, name, format, func(w io.Writer) error { return census.CSV(w, l) })
		return
	case "xlsx":
		writeRendered(w, name, format, func(w io.Writer) error { return census.XLSX(w, l) })
		return
	}
	style, ok := a.pdfStyle(w, r, st, true)
	if !ok {
		return
	}
	writeReport(w, name, format, census.PDF(l, style))
}
