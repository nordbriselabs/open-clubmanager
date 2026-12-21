package handlers

import (
	"io"
	"net/http"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/report"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// InventoryReport downloads the inventory list (all items with condition,
// purchase data, open loans and the total value) as CSV, XLSX or PDF:
// GET /api/v2/reports/inventory?format=csv|xlsx|pdf. It shows the state of today,
// so it takes no period. Only a device that may read the inventory gets it;
// the borrowers' names come from the member core data, which every role with
// inventory rights may read (acl.Requires).
func (a *API) InventoryReport(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, false, "inventory", db.ScopeInventory, db.ScopeMembersCore) {
		return
	}
	format, ok := reportFormat(w, r)
	if !ok {
		return
	}
	items, err := st.ListItems(r.Context())
	if err != nil {
		writeStoreError(w, err, "", "failed to load inventory items")
		return
	}
	states, err := st.MaintenanceStates(r.Context(), time.Now(), 0)
	if err != nil {
		writeStoreError(w, err, "", "failed to load item conditions")
		return
	}
	conditions := make(map[string]string, len(states))
	for _, s := range states {
		conditions[s.ItemID] = s.Condition
	}
	loans, err := st.ListLoans(r.Context())
	if err != nil {
		writeStoreError(w, err, "", "failed to load inventory loans")
		return
	}
	members, _, err := st.ListMembers(r.Context(), store.MemberFilter{})
	if err != nil {
		writeStoreError(w, err, "", "failed to load members")
		return
	}
	names := make(map[string]string, len(members))
	for _, m := range members {
		names[m.ID] = m.LastName + ", " + m.FirstName
	}

	l := report.Labels(requestLanguage(r))
	list := report.Inventory(items, conditions, loans, names)
	name := "inventory-" + time.Now().Format(dateLayout)
	switch format {
	case "csv":
		writeRendered(w, name, format, func(w io.Writer) error { return list.CSV(w, l) })
		return
	case "xlsx":
		writeRendered(w, name, format, func(w io.Writer) error { return list.XLSX(w, l) })
		return
	}
	style, ok := a.pdfStyle(w, r, st, true)
	if !ok {
		return
	}
	writeReport(w, name, format, list.PDF(l, style))
}
