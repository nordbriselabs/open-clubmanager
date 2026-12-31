package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

const defaultMaintenanceWarnDays = 30

type itemStatusJSON struct {
	Condition      string  `json:"condition"`
	IntervalMonths *int    `json:"intervalMonths,omitempty"`
	NextDue        *string `json:"nextDue,omitempty"`
}

func toItemStatusJSON(s store.ItemStatus) itemStatusJSON {
	return itemStatusJSON{Condition: s.Condition, IntervalMonths: s.IntervalMonths, NextDue: formatDate(s.NextDue)}
}

// itemStatusRequest changes the status of an item: a missing field keeps the
// stored value, null clears the interval and the next date.
type itemStatusRequest struct {
	Condition      optional[string] `json:"condition"`
	IntervalMonths optional[int]    `json:"intervalMonths"`
	NextDue        optional[string] `json:"nextDue"`
}

type maintenanceStateJSON struct {
	ItemID   string `json:"itemId"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Location string `json:"location"`
	itemStatusJSON
	LastMaintenance *string `json:"lastMaintenance,omitempty"`
	// Due is none, ok, due or overdue.
	Due string `json:"due"`
}

type maintenanceJSON struct {
	ID            string   `json:"id"`
	ItemID        string   `json:"itemId"`
	Date          string   `json:"date"`
	PerformedBy   *string  `json:"performedBy,omitempty"`
	Note          *string  `json:"note,omitempty"`
	Cost          *float64 `json:"cost,omitempty"`
	TransactionID *string  `json:"transactionId,omitempty"`
}

type maintenanceRequest struct {
	Date        string   `json:"date"`
	PerformedBy *string  `json:"performedBy"`
	Note        *string  `json:"note"`
	Cost        *float64 `json:"cost"`
	Condition   *string  `json:"condition"`
	// BookExpense books the cost as an expense with this description and
	// category in the cash book.
	BookExpense *struct {
		Description string  `json:"description"`
		Category    *string `json:"category"`
	} `json:"bookExpense"`
}

// toMaintenanceJSON leaves out the booking in the cash book unless the login
// may read the finances (canReadFinance). The cost is part of the inventory,
// like the purchase price of an item, and stays.
func toMaintenanceJSON(m store.Maintenance, finance bool) maintenanceJSON {
	out := maintenanceJSON{ID: m.ID, ItemID: m.ItemID, Date: m.Date.Format(dateLayout), PerformedBy: m.PerformedBy,
		Note: m.Note, Cost: m.Cost}
	if finance {
		out.TransactionID = m.TransactionID
	}
	return out
}

// ListMaintenanceStates returns all items with condition, schedule and due
// state: GET /api/v2/inventory/maintenance?warnDays=30.
func (a *API) ListMaintenanceStates(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, false, "inventory", db.ScopeInventory) {
		return
	}
	warn := defaultMaintenanceWarnDays
	if v := r.URL.Query().Get("warnDays"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 3660 {
			badRequest(w, "warnDays must be a number between 0 and 3660")
			return
		}
		warn = n
	}
	list, err := st.MaintenanceStates(r.Context(), time.Now(), warn)
	if err != nil {
		writeStoreError(w, err, "", "failed to list maintenance")
		return
	}
	out := make([]maintenanceStateJSON, 0, len(list))
	for _, it := range list {
		out = append(out, maintenanceStateJSON{ItemID: it.ItemID, Name: it.Name, Category: it.Category, Location: it.Location,
			itemStatusJSON:  toItemStatusJSON(it.ItemStatus),
			LastMaintenance: formatDate(it.LastMaintenance), Due: it.Due})
	}
	writeJSON(w, http.StatusOK, out)
}

// SetItemStatus: PUT /api/v2/inventory/items/{id}/status changes the fields of
// the request (itemStatusRequest) and answers the stored status.
func (a *API) SetItemStatus(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, true, "inventory", db.ScopeInventory) {
		return
	}
	var req itemStatusRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		badRequest(w, "invalid request body")
		return
	}
	// Only the sent values are checked: a stored one this version does not
	// know must not block changing the others.
	if req.Condition.Set && (req.Condition.Value == nil || !store.ValidCondition(*req.Condition.Value)) {
		badRequest(w, "condition must be ready, damaged, in_repair or retired")
		return
	}
	if months := req.IntervalMonths.Value; months != nil && (*months <= 0 || *months > 1200) {
		badRequest(w, "intervalMonths must be between 1 and 1200")
		return
	}
	var nextDue *time.Time
	if v := req.NextDue.Value; v != nil && *v != "" {
		d, err := time.Parse(dateLayout, *v)
		if err != nil {
			badRequest(w, "nextDue must be a date (YYYY-MM-DD)")
			return
		}
		nextDue = &d
	}
	id := chi.URLParam(r, "id")
	saved, err := st.SetItemStatus(r.Context(), id, func(s *store.ItemStatus) {
		if req.Condition.Set {
			s.Condition = *req.Condition.Value
		}
		if req.IntervalMonths.Set {
			s.IntervalMonths = req.IntervalMonths.Value
		}
		if req.NextDue.Set {
			s.NextDue = nextDue
		}
	})
	if err != nil {
		writeStoreError(w, err, "inventory item not found", "failed to update item status")
		return
	}
	st.Audit(r.Context(), "UPDATE", "InventoryItemStatus", id, currentUserID(r))
	writeJSON(w, http.StatusOK, toItemStatusJSON(saved))
}

// ListItemMaintenance: GET /api/v2/inventory/items/{id}/maintenance.
func (a *API) ListItemMaintenance(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, false, "inventory", db.ScopeInventory) {
		return
	}
	list, err := st.ListMaintenance(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeStoreError(w, err, "", "failed to list maintenance")
		return
	}
	finance := a.canReadFinance(r)
	out := make([]maintenanceJSON, 0, len(list))
	for _, m := range list {
		out = append(out, toMaintenanceJSON(m, finance))
	}
	writeJSON(w, http.StatusOK, out)
}

// RecordMaintenance: POST /api/v2/inventory/items/{id}/maintenance. Booking
// the cost as an expense needs the treasurer's rights on the cash book.
func (a *API) RecordMaintenance(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, true, "inventory", db.ScopeInventory) {
		return
	}
	var req maintenanceRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		badRequest(w, "invalid request body")
		return
	}
	date, err := time.Parse(dateLayout, req.Date)
	if err != nil {
		badRequest(w, "date must be a date (YYYY-MM-DD)")
		return
	}
	in := store.MaintenanceInput{Date: date, Cost: req.Cost, Condition: req.Condition}
	var valid bool
	if in.PerformedBy, valid = trimmed(req.PerformedBy, 200); !valid {
		badRequest(w, "performedBy is too long")
		return
	}
	if in.Note, valid = trimmed(req.Note, 1000); !valid {
		badRequest(w, "note is too long")
		return
	}
	if in.Cost != nil && (*in.Cost < 0 || *in.Cost > 1e9) {
		badRequest(w, "cost must not be negative")
		return
	}
	if in.Condition != nil && !store.ValidCondition(*in.Condition) {
		badRequest(w, "condition must be ready, damaged, in_repair or retired")
		return
	}
	if req.BookExpense != nil && in.Cost != nil && *in.Cost > 0 {
		claims, _ := auth.ClaimsFromContext(r.Context())
		treasurer := claims != nil && slices.Contains(financeEditors, claims.AppRole)
		if !treasurer || !a.collab.CanWrite(r.Context(), db.ScopeFinance) {
			code := "FORBIDDEN"
			writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "your role may not book expenses"})
			return
		}
		desc, ok := trimmed(&req.BookExpense.Description, 200)
		if !ok || desc == nil {
			badRequest(w, "bookExpense.description is required (at most 200 characters)")
			return
		}
		category, _ := trimmed(req.BookExpense.Category, 100)
		in.Expense = &store.ExpenseInput{Description: *desc, Category: category}
	}
	itemID := chi.URLParam(r, "id")
	m, err := st.RecordMaintenance(r.Context(), itemID, in)
	if err != nil {
		writeStoreError(w, err, "inventory item not found", "failed to record maintenance")
		return
	}
	st.Audit(r.Context(), "CREATE", "InventoryMaintenance", m.ID, currentUserID(r))
	if m.TransactionID != nil {
		st.Audit(r.Context(), "CREATE", "Transaction", *m.TransactionID, currentUserID(r))
	}
	writeJSON(w, http.StatusCreated, toMaintenanceJSON(m, a.canReadFinance(r)))
}

// DeleteMaintenance: DELETE /api/v2/inventory/maintenance/{id}.
func (a *API) DeleteMaintenance(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, true, "inventory", db.ScopeInventory) {
		return
	}
	id := chi.URLParam(r, "id")
	if err := st.DeleteMaintenance(r.Context(), id); err != nil {
		writeStoreError(w, err, "maintenance not found", "failed to delete maintenance")
		return
	}
	st.Audit(r.Context(), "DELETE", "InventoryMaintenance", id, currentUserID(r))
	w.WriteHeader(http.StatusNoContent)
}

// writeLoanError reports a loan of an item that is not ready as 409.
func writeLoanError(w http.ResponseWriter, err error, notFound, failure string) {
	if errors.Is(err, store.ErrItemNotReady) {
		code := "ITEM_NOT_READY"
		writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code, Error: "the item is not ready for use and cannot be lent"})
		return
	}
	writeStoreError(w, err, notFound, failure)
}
