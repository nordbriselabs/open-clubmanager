package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// ── ListMembers ──────────────────────────────────────────────────────────────

func (a *API) ListMembers(w http.ResponseWriter, r *http.Request, params openapi.ListMembersParams) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}

	page := 1
	pageSize := 20
	if params.Page != nil && *params.Page > 0 {
		page = *params.Page
	}
	if params.PageSize != nil && *params.PageSize > 0 {
		pageSize = *params.PageSize
	}
	visible := a.visibleMemberParts(r)
	filter := store.MemberFilter{Limit: pageSize, Offset: (page - 1) * pageSize, SearchEmail: visible.Contact}
	if params.Search != nil {
		filter.Search = *params.Search
	}

	members, total, err := st.ListMembers(r.Context(), filter)
	if err != nil {
		writeStoreError(w, err, "", "failed to query members")
		return
	}

	items := make([]openapi.Member, len(members))
	for i, m := range members {
		items[i] = toAPIMember(m, visible)
	}
	writeJSON(w, http.StatusOK, openapi.MembersListResponse{
		Items:      items,
		Page:       page,
		PageSize:   pageSize,
		Total:      total,
		TotalPages: (total + pageSize - 1) / pageSize,
	})
}

// ── CreateMember ─────────────────────────────────────────────────────────────

func (a *API) CreateMember(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	var req openapi.MemberCreateRequest
	if _, err := decodeMemberRequest(w, r, &req); err != nil {
		writeMemberDecodeError(w, err)
		return
	}

	in := memberInput(req.Number, req.FirstName, req.LastName, req.Email, req.Birthday, req.Gender, req.EntryDate, req.ExitDate,
		req.Comment, req.Phone, req.PhoneMobile, req.Street, req.PostalCode, req.City, req.State,
		req.AccountHolder, req.Iban, req.Bic, req.BankName, req.SepaMandateDate)
	in.RoleIDs = collectIDs(req.RoleIds, req.Roles)
	in.GroupIDs = collectIDs(req.GroupIds, req.Groups)
	in.SectionIDs = collectIDs(req.SectionIds, req.Sections)

	readOnly, ok := a.readOnlyMemberScopes(w, r)
	if !ok {
		return
	}
	visible := a.visibleMemberParts(r)
	if !leaveOutHidden(w, r, &in, visible) {
		return
	}
	member, err := st.CreateMember(r.Context(), in, readOnly...)
	if err != nil {
		writeStoreError(w, err, "", "failed to create member")
		return
	}
	st.Audit(r.Context(), "CREATE", "Member", member.ID, currentUserID(r))
	writeJSON(w, http.StatusCreated, toAPIMember(member, visible))
}

// ── GetMemberById ─────────────────────────────────────────────────────────────

func (a *API) GetMemberById(w http.ResponseWriter, r *http.Request, id string) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	member, err := st.GetMember(r.Context(), id)
	if err != nil {
		writeStoreError(w, err, "member not found", "failed to fetch member")
		return
	}
	writeJSON(w, http.StatusOK, toAPIMember(member, a.visibleMemberParts(r)))
}

// ── UpdateMember ─────────────────────────────────────────────────────────────

func (a *API) UpdateMember(w http.ResponseWriter, r *http.Request, id string) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	var req openapi.MemberUpdateRequest
	missing, err := decodeMemberRequest(w, r, &req)
	if err != nil {
		writeMemberDecodeError(w, err)
		return
	}
	if req.ExpectedVersionToken == "" {
		code := "VERSION_TOKEN_REQUIRED"
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Code: &code,
			Error: "expectedVersionToken is missing: send the versionToken of the member as it was loaded; nothing was saved"})
		return
	}

	in := memberInput(req.Number, req.FirstName, req.LastName, req.Email, req.Birthday, req.Gender, req.EntryDate, req.ExitDate,
		req.Comment, req.Phone, req.PhoneMobile, req.Street, req.PostalCode, req.City, req.State,
		req.AccountHolder, req.Iban, req.Bic, req.BankName, req.SepaMandateDate)
	in.RoleIDs = collectIDs(req.RoleIds, req.Roles)
	in.GroupIDs = collectIDs(req.GroupIds, req.Groups)
	in.SectionIDs = collectIDs(req.SectionIds, req.Sections)

	readOnly, ok := a.readOnlyMemberScopes(w, r)
	if !ok {
		return
	}
	// A client that never got the contact or bank fields leaves them out, which
	// is not the same as clearing them: since then the role of the login may
	// have changed, or the device keys may have been unlocked.
	in.KeepContact, in.KeepBank = missing.contact, missing.bank
	visible := a.visibleMemberParts(r)
	if !leaveOutHidden(w, r, &in, visible) {
		return
	}
	in.Expected = &store.MemberVersion{Token: req.ExpectedVersionToken, Visible: visible}
	if req.ConfirmedIbanMemberIds != nil {
		in.ConfirmedIBANs = *req.ConfirmedIbanMemberIds
	}
	member, err := st.UpdateMember(r.Context(), id, in, readOnly...)
	if err != nil {
		writeStoreError(w, err, "member not found", "failed to update member")
		return
	}
	st.Audit(r.Context(), "UPDATE", "Member", id, currentUserID(r))
	writeJSON(w, http.StatusOK, toAPIMember(member, visible))
}

// mayReadBank reports whether the login behind r may see the bank data of
// members: its app role is one of financeEditors and the device may read the
// scope. Nobody else may change it either.
func (a *API) mayReadBank(r *http.Request) bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	return ok && roleMayUseBank(claims.AppRole) && a.collab.CanRead(r.Context(), db.ScopeMembersBank)
}

// visibleMemberParts returns what the login behind r may see of members. For
// contact data only the right of the device counts: every app role may see it.
// While the device keys are locked that right is unknown, so contact data is
// hidden like bank data.
func (a *API) visibleMemberParts(r *http.Request) store.MemberParts {
	return store.MemberParts{Contact: a.collab.CanRead(r.Context(), db.ScopeMembersContact), Bank: a.mayReadBank(r)}
}

// leaveOutHidden prepares the input of a login that sees only the visible parts
// of a member: empty fields of the others mean "unchanged", as the client was
// never shown any. Filled ones are refused with 403, on purpose without
// comparing them with the stored ones, which would confirm a guessed IBAN or
// address; then it returns false.
func leaveOutHidden(w http.ResponseWriter, r *http.Request, in *store.MemberInput, visible store.MemberParts) bool {
	store.NormalizeMemberInput(in)
	if !visible.Contact {
		if !in.Contact.Empty() {
			writeStoreError(w, store.ErrReadOnlyScope, "", "") // only the device can lack the right
			return false
		}
		in.KeepContact = store.ContactColumns
	}
	if !visible.Bank {
		if !in.Bank.Empty() {
			refuseBank(w, r, "enter bank details")
			return false
		}
		in.KeepBank = store.BankColumns
	}
	return true
}

// refuseBank answers 403 to a change of bank data without the right to it, and
// tells whether the account or the device lacks it.
func refuseBank(w http.ResponseWriter, r *http.Request, action string) {
	if claims, ok := auth.ClaimsFromContext(r.Context()); ok && roleMayUseBank(claims.AppRole) {
		writeStoreError(w, store.ErrReadOnlyScope, "", "") // the device lacks the right, not the account
		return
	}
	code := codeBankDataForbidden
	writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code,
		Error: "only an account with the role administrator or treasurer may " + action + "; nothing was saved"})
}

// readOnlyMemberScopes returns the member scopes this device may not write.
// ScopeGuard lets a member create or save through when any of them is
// writable, so the store must leave the others alone. If the permissions
// cannot be read it answers 503 and returns false: fail closed, like
// ScopeGuard.
func (a *API) readOnlyMemberScopes(w http.ResponseWriter, r *http.Request) ([]db.Scope, bool) {
	var readOnly []db.Scope
	for _, sc := range []db.Scope{db.ScopeMembersCore, db.ScopeMembersContact, db.ScopeMembersBank} {
		ok, err := a.collab.WriteAccess(r.Context(), sc)
		if err != nil {
			log.Printf("%s %s: collaboration status: %v", r.Method, r.URL.Path, err)
			code := "COLLAB_STATUS_UNAVAILABLE"
			writeJSON(w, http.StatusServiceUnavailable, openapi.ErrorResponse{Code: &code,
				Error: "the permissions of this device could not be determined; nothing was changed"})
			return nil, false
		}
		if !ok {
			readOnly = append(readOnly, sc)
		}
	}
	return readOnly, true
}

// ── DeleteMember ─────────────────────────────────────────────────────────────

func (a *API) DeleteMember(w http.ResponseWriter, r *http.Request, id string) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	if err := st.DeleteMember(r.Context(), id); err != nil {
		writeStoreError(w, err, "member not found", "failed to delete member")
		return
	}
	st.Audit(r.Context(), "DELETE", "Member", id, currentUserID(r))
	writeJSON(w, http.StatusOK, openapi.SuccessResponse{Success: true})
}

// ── request decoding ──────────────────────────────────────────────────────────

// maxMemberRequestBytes is far above what the field length limits allow.
const maxMemberRequestBytes = 1 << 16

// missingColumns are the store.ContactColumns and store.BankColumns whose field
// is not in a request.
type missingColumns struct{ contact, bank []string }

// decodeMemberRequest decodes the body into req and returns the columns whose
// field is not in it. The generated types do not tell a missing field from
// null, which clears the value.
func decodeMemberRequest(w http.ResponseWriter, r *http.Request, req any) (missingColumns, error) {
	var missing missingColumns
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMemberRequestBytes))
	if err != nil {
		return missing, err
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(req); err != nil {
		return missing, err
	}
	// A json.RawMessage is only nil when the field is missing. Decoding both
	// times with the same decoder keeps the rules for the names the same.
	var sent struct {
		Email           json.RawMessage `json:"email"`
		Phone           json.RawMessage `json:"phone"`
		PhoneMobile     json.RawMessage `json:"phoneMobile"`
		Street          json.RawMessage `json:"street"`
		PostalCode      json.RawMessage `json:"postalCode"`
		City            json.RawMessage `json:"city"`
		State           json.RawMessage `json:"state"`
		AccountHolder   json.RawMessage `json:"accountHolder"`
		Iban            json.RawMessage `json:"iban"`
		Bic             json.RawMessage `json:"bic"`
		BankName        json.RawMessage `json:"bankName"`
		SepaMandateDate json.RawMessage `json:"sepaMandateDate"`
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&sent); err != nil {
		return missing, err
	}
	add := func(list *[]string, column string, value json.RawMessage) {
		if value == nil {
			*list = append(*list, column)
		}
	}
	add(&missing.contact, "email", sent.Email)
	add(&missing.contact, "phone", sent.Phone)
	add(&missing.contact, "phone_mobile", sent.PhoneMobile)
	add(&missing.contact, "street", sent.Street)
	add(&missing.contact, "postal_code", sent.PostalCode)
	add(&missing.contact, "city", sent.City)
	add(&missing.contact, "state", sent.State)
	add(&missing.bank, "account_holder", sent.AccountHolder)
	add(&missing.bank, "iban", sent.Iban)
	add(&missing.bank, "bic", sent.Bic)
	add(&missing.bank, "bank_name", sent.BankName)
	add(&missing.bank, "sepa_mandate_date", sent.SepaMandateDate)
	return missing, nil
}

// writeMemberDecodeError answers a request body that could not be decoded.
// A malformed e-mail or a value of the wrong type is reported as a field
// problem like the checks of store.ValidateMemberInput.
func writeMemberDecodeError(w http.ResponseWriter, err error) {
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.Is(err, openapi_types.ErrValidationEmail):
		writeValidationError(w, []store.FieldError{{Field: "email", Code: store.CodeInvalid}})
	case errors.As(err, &typeErr) && typeErr.Field != "":
		writeValidationError(w, []store.FieldError{{Field: typeErr.Field, Code: store.CodeInvalid}})
	default:
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
	}
}

// ── mapping ───────────────────────────────────────────────────────────────────

// memberInput builds the store input from the (identical) fields of the create
// and update requests.
func memberInput(number int, firstName, lastName string, email *openapi_types.Email,
	birthday *time.Time, gender *openapi.Gender, entryDate, exitDate *time.Time, comment *string,
	phone, phoneMobile, street, postalCode, city, state *string,
	accountHolder, iban, bic, bankName *string, sepaMandateDate *time.Time,
) store.MemberInput {
	var emailPtr *string
	if email != nil {
		e := string(*email)
		emailPtr = &e
	}
	// The value is checked by the store (unknown values: field error).
	var genderPtr *string
	if gender != nil {
		g := string(*gender)
		genderPtr = &g
	}
	return store.MemberInput{
		Number: number, FirstName: firstName, LastName: lastName,
		Birthday: birthday, Gender: genderPtr, EntryDate: entryDate, ExitDate: exitDate, Comment: comment,
		Contact: store.MemberContact{
			Email: emailPtr, Phone: phone, PhoneMobile: phoneMobile,
			Street: street, PostalCode: postalCode, City: city, State: state,
		},
		Bank: store.MemberBank{
			AccountHolder: accountHolder, IBAN: iban, BIC: bic, BankName: bankName, SEPAMandateDate: sepaMandateDate,
		},
	}
}

// toAPIMember maps a member for a response. Parts that are not visible
// (visibleMemberParts) are left out, also of the version token, and the response
// says so.
func toAPIMember(m store.Member, visible store.MemberParts) openapi.Member {
	token, hidden := m.VersionToken(visible), true
	out := openapi.Member{
		VersionToken: &token,
		Id:           m.ID, Number: m.Number, FirstName: m.FirstName, LastName: m.LastName,
		Birthday: m.Birthday, EntryDate: m.EntryDate, ExitDate: m.ExitDate, Comment: m.Comment,
		Roles:    toAPINamedList(m.Roles),
		Groups:   toAPINamedList(m.Groups),
		Sections: toAPINamedList(m.Sections),
	}
	if visible.Contact {
		out.Phone, out.PhoneMobile, out.Street = m.Contact.Phone, m.Contact.PhoneMobile, m.Contact.Street
		out.PostalCode, out.City, out.State = m.Contact.PostalCode, m.Contact.City, m.Contact.State
		if m.Contact.Email != nil && *m.Contact.Email != "" {
			email := openapi_types.Email(*m.Contact.Email)
			out.Email = &email
		}
	} else {
		out.ContactDataHidden = &hidden
	}
	if visible.Bank {
		out.AccountHolder, out.Iban, out.Bic = m.Bank.AccountHolder, m.Bank.IBAN, m.Bank.BIC
		out.BankName, out.SepaMandateDate = m.Bank.BankName, m.Bank.SEPAMandateDate
	} else {
		out.BankDataHidden = &hidden
	}
	if m.Gender != nil {
		gender := openapi.Gender(*m.Gender)
		out.Gender = &gender
	}
	return out
}

func toAPINamedList(list []store.NamedEntity) []openapi.NamedEntity {
	out := make([]openapi.NamedEntity, len(list))
	for i, e := range list {
		out[i] = openapi.NamedEntity{Id: e.ID, Name: e.Name}
	}
	return out
}

func toAPIMemberSummary(m store.MemberSummary) openapi.MemberSummary {
	return openapi.MemberSummary{Id: m.ID, Number: m.Number, FirstName: m.FirstName, LastName: m.LastName}
}

// collectIDs returns the link ids of a request, given either as plain ids or as
// references; nil means "not provided".
func collectIDs(ids *[]string, refs *[]openapi.NamedEntityReference) *[]string {
	if ids != nil {
		return ids
	}
	if refs != nil {
		result := make([]string, 0, len(*refs))
		for _, r := range *refs {
			result = append(result, r.Id)
		}
		return &result
	}
	return nil
}
