package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/logsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Collab returns the collaboration service, e.g. to start its background
// refresh.
func (a *API) Collab() *collab.Service { return a.collab }

func newCollab(a *API) *collab.Service {
	return collab.New(
		func() *sql.DB {
			a.dbMu.RLock()
			defer a.dbMu.RUnlock()
			return a.conn
		},
		a.databasePath,
	)
}

// collabError maps errors of the collaboration layer to responses. code is a
// stable identifier the frontend uses to pick a message.
func collabError(w http.ResponseWriter, err error) {
	status, out := collabFailure(err)
	writeJSON(w, status, out)
}

// collabFailure is the response of collabError. Whatever failed, it names the
// devices that may have got a key by it. Only an administrator can send the
// requests that change the access list, so nobody else gets their names. It also
// names the copy of the local data if that was cleared before the failure, and
// the copy that stays if it is not known whether an unfinished club was undone.
func collabFailure(err error) (int, openapi.ErrorResponse) {
	status, out := codedFailure(err)
	var held *club.HeldKeysError
	if errors.As(err, &held) {
		holders := keyHolders(collab.GroupKeyHolders(held.Holders))
		out.KeyHolders = &holders
	}
	var cleared *collab.LocalDataClearedError
	if errors.As(err, &cleared) {
		// The name only: the app shows where the database is.
		out.LocalDataCopy = strPtr(filepath.Base(cleared.Copy))
	}
	var kept *collab.UndoCopyKeptError
	if errors.As(err, &kept) {
		out.UndoCopy = strPtr(filepath.Base(kept.Copy))
	}
	return status, out
}

// codedFailure is collabFailure without the devices.
func codedFailure(err error) (int, openapi.ErrorResponse) {
	type mapping struct {
		target error
		status int
		code   string
	}
	for _, m := range []mapping{
		{collab.ErrNoDatabase, http.StatusServiceUnavailable, "NO_DATABASE"},
		{collab.ErrLocked, http.StatusForbidden, "LOCKED"},
		{club.ErrNoClub, http.StatusConflict, "NO_CLUB"},
		// Before ErrAlreadyInClub, which it is as well.
		{club.ErrCreationPending, http.StatusConflict, "CREATION_PENDING"},
		{club.ErrOtherCreation, http.StatusConflict, "OTHER_CREATION"},
		{club.ErrUnfinishedClubInUse, http.StatusConflict, "UNFINISHED_CLUB_IN_USE"},
		{club.ErrUnfinishedUnchecked, http.StatusConflict, "UNFINISHED_FOLDER_UNCHECKED"},
		{club.ErrAlreadyInClub, http.StatusConflict, "ALREADY_IN_CLUB"},
		{club.ErrRecoveryPending, http.StatusConflict, "RECOVERY_PENDING"},
		{club.ErrOtherClub, http.StatusConflict, "RECOVERY_OTHER_CLUB"},
		{club.ErrNotJoining, http.StatusConflict, "NOT_JOINING"},
		{club.ErrLocalData, http.StatusConflict, "LOCAL_DATA"},
		{collab.ErrClubExists, http.StatusConflict, "CLUB_EXISTS"},
		{collab.ErrClubCreateNotAvailable, http.StatusConflict, "CLUB_CREATE_NOT_AVAILABLE"},
		{collab.ErrFolderMissing, http.StatusNotFound, "FOLDER_MISSING"},
		{collab.ErrNotWritable, http.StatusBadRequest, "FOLDER_NOT_WRITABLE"},
		{collab.ErrNoClubInFolder, http.StatusBadRequest, "NO_CLUB_IN_FOLDER"},
		{collab.ErrStorageMissing, http.StatusConflict, "STORAGE_MISSING"},
		{club.ErrBadInviteCode, http.StatusBadRequest, "BAD_INVITE_CODE"},
		{club.ErrOutdatedInviteCode, http.StatusBadRequest, "OUTDATED_INVITE_CODE"},
		{club.ErrNewerInviteCode, http.StatusBadRequest, "NEWER_INVITE_CODE"},
		{identity.ErrBadRecoveryKit, http.StatusBadRequest, "BAD_RECOVERY_KIT"},
		{club.ErrKitMismatch, http.StatusBadRequest, "KIT_MISMATCH"},
		// A name the person typed for this device. A request with one is ErrBadRequest.
		{acl.ErrNameTooLong, http.StatusBadRequest, "NAME_TOO_LONG"},
		{club.ErrNotAdmin, http.StatusForbidden, "NOT_ADMIN"},
		{club.ErrUnknownRole, http.StatusBadRequest, "UNKNOWN_ROLE"},
		{club.ErrNoInvite, http.StatusNotFound, "NO_INVITE"},
		{club.ErrNoRequest, http.StatusNotFound, "NO_REQUEST"},
		{club.ErrInviteUnknown, http.StatusConflict, "INVITE_UNKNOWN"},
		{club.ErrInviteExpired, http.StatusConflict, "INVITE_EXPIRED"},
		{club.ErrInviteUsed, http.StatusConflict, "INVITE_USED"},
		{club.ErrContested, http.StatusConflict, "INVITE_CONTESTED"},
		{club.ErrBadProof, http.StatusConflict, "BAD_PROOF"},
		{club.ErrBadRequest, http.StatusConflict, "BAD_REQUEST"},
		{club.ErrOutdatedRequest, http.StatusConflict, "OUTDATED_REQUEST"},
		{club.ErrForeignFile, http.StatusConflict, "FOREIGN_FILE"},
		{club.ErrRevealPending, http.StatusConflict, "REVEAL_PENDING"},
		{club.ErrACLFork, http.StatusConflict, "ACL_FORK"},
		{club.ErrUnknownBranch, http.StatusConflict, "ACL_BRANCH_UNKNOWN"},
		{acl.ErrLostConcurrent, http.StatusConflict, "ACL_CHANGE_LOST"},
		// Before ErrKeyConflict, which these can be as well.
		{club.ErrKeyEntryBlocked, http.StatusConflict, "KEY_ENTRY_BLOCKED"},
		{club.ErrKeyEntryDenied, http.StatusConflict, "KEY_ENTRY_DENIED"},
		{club.ErrKeyConflict, http.StatusConflict, "KEY_CONFLICT"},
		{club.ErrAlreadyListed, http.StatusConflict, "ALREADY_LISTED"},
		{club.ErrCheckpointReplaced, http.StatusConflict, "CHECKPOINT_REPLACED"},
		{club.ErrCheckpointSuperseded, http.StatusConflict, "CHECKPOINT_SUPERSEDED"},
		{club.ErrCodeExpired, http.StatusConflict, "CODE_EXPIRED"},
		// The message of these names the scope (engine.ScopeNotReadyError, or
		// the missing key itself).
		{club.ErrMissingKey, http.StatusConflict, "MISSING_KEY"},
		{engine.ErrSnapshotSegment, http.StatusConflict, "SNAPSHOT_SEGMENT_MISMATCH"},
		{engine.ErrSnapshotGap, http.StatusConflict, "SNAPSHOT_GAP"},
		{replica.ErrSnapshotTooLarge, http.StatusConflict, "SNAPSHOT_TOO_LARGE"},
		{engine.ErrScopeNotStarted, http.StatusConflict, "SCOPE_NOT_STARTED"},
		{engine.ErrSnapshotConflict, http.StatusConflict, "SNAPSHOT_CONFLICT"},
		{engine.ErrSnapshotPurges, http.StatusConflict, "SNAPSHOT_PURGES"},
		{engine.ErrSnapshotNewer, http.StatusConflict, "SNAPSHOT_NEWER"},
		{engine.ErrSnapshotACLPending, http.StatusConflict, "SNAPSHOT_ACL_PENDING"},
		{collab.ErrWrongSafetyCode, http.StatusUnprocessableEntity, "WRONG_SAFETY_CODE"},
		{collab.ErrTooManyAttempts, http.StatusUnprocessableEntity, "TOO_MANY_ATTEMPTS"},
		{collab.ErrOwnDevice, http.StatusConflict, "OWN_DEVICE"},
		{club.ErrLastAdmin, http.StatusConflict, "LAST_ADMIN"},
		// The message names the scopes (club.WriteLossError).
		{club.ErrRoleLosesWrite, http.StatusConflict, "ROLE_LOSES_WRITE"},
		{club.ErrRevokeLosesChanges, http.StatusConflict, "REVOKE_LOSES_CHANGES"},
		{club.ErrUnknownDevice, http.StatusNotFound, "UNKNOWN_DEVICE"},
		{club.ErrDeviceRevoked, http.StatusConflict, "DEVICE_REVOKED"},
		{club.ErrNotMember, http.StatusConflict, "NOT_MEMBER"},
		{club.ErrSyncBlocked, http.StatusConflict, "SYNC_BLOCKED"},
		{club.ErrStateChanged, http.StatusConflict, "RECOVERY_STATE_CHANGED"},
		{club.ErrFolderUnreadable, http.StatusConflict, "STORAGE_MISSING"},
		{club.ErrResetUnconfirmed, http.StatusBadRequest, "RESET_UNCONFIRMED"},
		{club.ErrRolesNeeded, http.StatusConflict, "ROLES_NEEDED"},
		{club.ErrRoleNotNeeded, http.StatusBadRequest, "ROLE_NOT_NEEDED"},
	} {
		if errors.Is(err, m.target) {
			code := m.code
			out := openapi.ErrorResponse{Code: &code, Error: err.Error()}
			var fork *club.ForkError
			if errors.As(err, &fork) {
				// A new device has no status to read the branches from.
				out.AclFork = toFork(collab.NewForkInfo(fork.Fork, ""))
			}
			var entry *club.KeyEntryError
			if errors.As(err, &entry) {
				// Without what was wrapped around it, such as local paths.
				out.Error = entry.Error()
				out.FolderEntry = strPtr(entry.Entry)
			}
			var large *replica.SnapshotTooLargeError
			if errors.As(err, &large) {
				out.TooLargeScope = strPtr(string(large.Scope))
			}
			var loss *club.ChangeLossError
			if errors.As(err, &loss) {
				out.LostScopes = scopeNames(loss.Scopes)
				out.UnknownScopes = scopeNames(loss.Unknown)
				out.UnreadableScopes = scopeNames(loss.Unreadable)
				out.StoppedScopes = scopeNames(loss.Stopped)
			}
			var roles *club.RolesNeededError
			if errors.As(err, &roles) {
				devs := make([]openapi.ClubDevice, 0, len(roles.Devices))
				for _, d := range roles.Devices {
					devs = append(devs, openapi.ClubDevice{
						DeviceId: d.DeviceID, Person: d.Person, DeviceName: strPtr(d.DeviceName), Role: d.Role, Active: d.Active(),
					})
				}
				out.DevicesWithoutRole = &devs
			}
			return m.status, out
		}
	}
	// Without the files of the key folder and the shared folder: their paths
	// hold the user's name, their names the ids of devices.
	log.Printf("collaboration: %v", logsafe.ErrWithoutFiles(err))
	code := "INTERNAL_ERROR"
	return http.StatusInternalServerError, openapi.ErrorResponse{Code: &code, Error: "collaboration request failed"}
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return false
	}
	return true
}

// scopeNames maps scopes; nil stays nil and is not an empty list.
func scopeNames(scopes []dbpkg.Scope) *[]string {
	if scopes == nil {
		return nil
	}
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		out = append(out, string(s))
	}
	return &out
}

// namedScopes is the reverse of scopeNames.
func namedScopes(names *[]string) []dbpkg.Scope {
	if names == nil {
		return nil
	}
	out := make([]dbpkg.Scope, 0, len(*names))
	for _, n := range *names {
		out = append(out, dbpkg.Scope(n))
	}
	return out
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// checkPassword verifies the password of the logged-in user. Creating or
// joining a club encrypts the device keys with it, so the keys unlock on
// every later login.
func (a *API) checkPassword(r *http.Request, password string) bool {
	email := currentUserID(r)
	if admin := a.admin(); email == admin.Email && admin.PasswordHash != "" {
		return bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(password)) == nil
	}
	st := a.store()
	if st == nil {
		return false
	}
	u, err := st.GetUserByEmail(r.Context(), email)
	if err != nil {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) == nil
}

// requirePassword answers 403 WRONG_PASSWORD unless password is the login
// password of the current user. Handlers that then protect device keys with
// it hold a.passwordMu from before this check until the keys are stored, so
// a password change in between cannot leave the login and the keys apart.
func (a *API) requirePassword(w http.ResponseWriter, r *http.Request, password string) bool {
	if a.checkPassword(r, password) {
		return true
	}
	code := "WRONG_PASSWORD"
	writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "password is not correct"})
	return false
}

func permission(p string) openapi.AreaPermission { return openapi.AreaPermission(p) }

func areaPermissions(get func(dbpkg.Scope) string) openapi.AreaPermissions {
	return openapi.AreaPermissions{
		MembersCore:    permission(get(dbpkg.ScopeMembersCore)),
		MembersContact: permission(get(dbpkg.ScopeMembersContact)),
		MembersBank:    permission(get(dbpkg.ScopeMembersBank)),
		Finance:        permission(get(dbpkg.ScopeFinance)),
		Inventory:      permission(get(dbpkg.ScopeInventory)),
		Admin:          permission(get(dbpkg.ScopeAdmin)),
	}
}

// purgeList maps the purge list of the sync status; never nil, so the field
// is an empty list rather than null.
func purgeList(list []engine.PurgeEntry) []openapi.PurgeListEntry {
	out := make([]openapi.PurgeListEntry, 0, len(list))
	for _, e := range list {
		members := make([]openapi.PurgeListMember, 0, len(e.Members))
		for _, m := range e.Members {
			members = append(members, openapi.PurgeListMember{Id: m.ID, Known: m.Known})
		}
		entry := openapi.PurgeListEntry{
			Source:         openapi.PurgeListEntrySource(e.Source),
			Table:          e.Table,
			Scope:          openapi.PurgeListEntryScope(e.Scope),
			AuthorDeviceId: e.Author,
			Hlc:            e.HLC,
			PurgeDeviceId:  e.PurgeDevice,
			PurgedAt:       e.Time,
			RowKnown:       e.RowKnown,
			Members:        members,
			Warning:        e.Warning,
			NotReceived:    e.NotReceived,
		}
		if e.ClockVsVerified != "" {
			order := e.ClockVsVerified
			entry.ClockVsLastVerified = &order
		}
		out = append(out, entry)
	}
	return out
}

// voidRuns maps the change files passed over; never nil, as for purgeList.
func voidRuns(list []engine.VoidRun) []openapi.VoidRun {
	out := make([]openapi.VoidRun, 0, len(list))
	for _, r := range list {
		out = append(out, openapi.VoidRun{
			DeviceId: r.DeviceID, Scope: string(r.Scope), FirstSeq: int64(r.First), LastSeq: int64(r.Last),
			Reasons: r.Reasons, Warning: r.Warning,
		})
	}
	return out
}

// undonePurges maps the rows whose final erasure did not count; never nil.
func undonePurges(list []engine.UndonePurge) []openapi.UndonePurge {
	out := make([]openapi.UndonePurge, 0, len(list))
	for _, u := range list {
		row := u.PK
		if pk, err := op.DecodePK(u.PK); err == nil && len(pk) == 1 {
			if id, ok := pk["id"].(string); ok {
				row = id
			}
		}
		out = append(out, openapi.UndonePurge{Table: u.Table, RowId: row, Scope: string(u.Scope), Own: u.Own})
	}
	return out
}

// unsentAreas maps the areas with changes this device may not send; never nil.
func unsentAreas(list []engine.UnsentArea) []openapi.UnsentArea {
	out := make([]openapi.UnsentArea, 0, len(list))
	for _, a := range list {
		out = append(out, openapi.UnsentArea{Scope: string(a.Scope), Changes: a.Changes})
	}
	return out
}

// missingOwnKeys maps the keys own changes cannot be read back without; never nil.
func missingOwnKeys(list []club.KeyRef) []openapi.MissingOwnKey {
	out := make([]openapi.MissingOwnKey, 0, len(list))
	for _, k := range list {
		out = append(out, openapi.MissingOwnKey{Scope: string(k.Scope), Epoch: int64(k.Epoch), Folder: path.Dir(layout.KeyPath(k.Scope, k.Epoch, layout.RootRecipient))})
	}
	return out
}

// toFork maps a fork of the access list; nil for none.
func toFork(f *collab.ForkInfo) *openapi.AccessListFork {
	if f == nil {
		return nil
	}
	out := &openapi.AccessListFork{
		Version: int64(f.Version), CommonState: f.CommonState, RootConflict: f.RootConflict, Truncated: f.Truncated,
		Branches: []openapi.AccessListBranch{},
	}
	for _, b := range f.Branches {
		branch := openapi.AccessListBranch{
			Id: b.ID, Version: int64(b.Version), Own: b.Own, AuthorDeviceId: b.AuthorID, Author: strPtr(b.Author),
			Authors: []openapi.AccessListAuthor{}, AuthorsTruncated: b.AuthorsTruncated,
			CreatedAt: b.CreatedAt, Devices: []openapi.AccessListDevice{}, RoleChanges: roleChanges(b.RoleChanges),
			NonDefaultRoles: []openapi.AccessListRoleChange{},
		}
		if roles := roleChanges(b.NonDefaultRoles); roles != nil {
			branch.NonDefaultRoles = *roles
		}
		if b.LostRevocations != nil {
			list := lostRevocations(b.LostRevocations)
			branch.LostRevocations = &list
		}
		for _, x := range b.Authors {
			branch.Authors = append(branch.Authors, openapi.AccessListAuthor{
				DeviceId: x.DeviceID, Person: strPtr(x.Person), DeviceName: strPtr(x.DeviceName), New: x.New,
			})
		}
		for _, d := range b.Devices {
			dev := openapi.AccessListDevice{
				DeviceId: d.DeviceID, Person: d.Person, DeviceName: strPtr(d.DeviceName), Role: d.Role, Active: d.Active, Me: d.Me,
				New: d.New, AddedBy: strPtr(d.AddedBy), KeysDiffer: d.KeysDiffer,
			}
			if r := d.Renamed; r != nil {
				dev.Renamed = &openapi.AccessListNames{Person: r.Person, DeviceName: strPtr(r.DeviceName)}
			}
			branch.Devices = append(branch.Devices, dev)
		}
		out.Branches = append(out.Branches, branch)
	}
	return out
}

// roleChanges maps changed roles. nil, for nothing to compare with, stays nil
// and is not an empty list.
func roleChanges(list []collab.RoleChange) *[]openapi.AccessListRoleChange {
	if list == nil {
		return nil
	}
	perms := func(r *acl.Role) *openapi.AreaPermissions {
		if r == nil {
			return nil
		}
		p := rolePermissions(*r)
		return &p
	}
	out := make([]openapi.AccessListRoleChange, 0, len(list))
	for _, c := range list {
		out = append(out, openapi.AccessListRoleChange{Id: c.ID, Before: perms(c.Before), After: perms(c.After)})
	}
	return &out
}

func clubDevices(devs []collab.DeviceInfo) []openapi.ClubDevice {
	out := []openapi.ClubDevice{}
	for _, d := range devs {
		out = append(out, openapi.ClubDevice{
			DeviceId: d.DeviceID, Person: d.Person, DeviceName: strPtr(d.DeviceName),
			Role: d.Role, Active: d.Active, Me: d.Me, FormerWriteScopes: scopeNames(d.FormerWrite),
			UnknownScopes: scopeNames(d.Unknown.Unknown), UnreadableScopes: scopeNames(d.Unknown.Unreadable),
			StoppedScopes: scopeNames(d.Unknown.Stopped),
		})
	}
	return out
}

// keyHolders is never nil.
func keyHolders(list []collab.KeyHolder) []openapi.KeyHolder {
	out := make([]openapi.KeyHolder, 0, len(list))
	for _, h := range list {
		out = append(out, openapi.KeyHolder{
			DeviceId: h.DeviceID, Person: strPtr(h.Person), DeviceName: strPtr(h.DeviceName), Scopes: *scopeNames(h.Scopes),
		})
	}
	return out
}

// toStatus is the status every account may see; statusFor adds the rest.
func toStatus(st *collab.Status) openapi.CollaborationStatus {
	out := openapi.CollaborationStatus{
		Mode:            openapi.CollaborationStatusMode(st.Mode),
		Locked:          st.Locked,
		ClubName:        strPtr(st.ClubName),
		ClubId:          strPtr(st.ClubID),
		StoragePath:     strPtr(st.StoragePath),
		DeviceId:        strPtr(st.DeviceID),
		Person:          strPtr(st.Person),
		DeviceName:      strPtr(st.DeviceName),
		Role:            strPtr(st.Role),
		IsAdmin:         st.IsAdmin,
		Permissions:     areaPermissions(func(s dbpkg.Scope) string { return st.Permissions[s] }),
		LastSync:        st.LastSync,
		LastError:       strPtr(st.LastError),
		Syncing:         st.Syncing,
		PendingChanges:  st.PendingChanges,
		PendingRequests: st.PendingRequests,
		LostChanges:     st.LostChanges,
		BadKeys:         st.BadKeys,

		WaitingStreams:     st.WaitingStreams,
		QuarantinedStreams: st.QuarantinedStreams,
		WaitingChanges:     st.WaitingChanges,
		IncompleteAreas:    st.IncompleteAreas,
		ClockWarnings:      st.ClockWarnings,
		Purges:             purgeList(st.Purges),
		VoidRuns:           voidRuns(st.Voids),
		UndonePurges:       undonePurges(st.Undone),
		UnsentAreas:        unsentAreas(st.Unsent),
		MissingOwnKeys:     missingOwnKeys(st.MissingOwnKeys),
		AclFork:            toFork(st.Fork),
		AclBranchLeftAt:    st.BranchLeftAt,
	}
	if st.KeyWarning != nil {
		out.KeyWarning = &openapi.KeyWarning{Holders: []openapi.KeyHolder{}, UncheckedScopes: []string{}}
	}
	if st.StorageError {
		t := true
		out.StorageError = &t
	}
	if st.JoinRejected {
		t := true
		out.JoinRejected = &t
	}
	// Only the reasons of the safety code exchange are part of the API yet;
	// the reasons of a join that failed at the enrollment checkpoint (ADR
	// 0005) come with its UI.
	if f := openapi.CollaborationStatusJoinFailed(st.JoinFailed); f.Valid() {
		out.JoinFailed = &f
	}
	if st.SyncBlocked != "" {
		b := openapi.CollaborationStatusSyncBlocked(st.SyncBlocked)
		out.SyncBlocked = &b
	}
	return out
}

// statusFor is toStatus for the login behind r. Only an admin, who may see the
// list of accounts anyway, learns which account opens the locked device keys.
// And only an admin can end a key warning: other accounts learn that there is
// one, so that they can tell an admin, but not which device may read what.
// Conflicts are counted as ListCollaborationConflicts lists them.
func (a *API) statusFor(r *http.Request, st *collab.Status) openapi.CollaborationStatus {
	out := toStatus(st)
	visible := conflictScopes(r, st.CanRead)
	for scope, n := range st.Conflicts {
		if visible[scope] {
			out.Conflicts += n
		}
	}
	if claims, ok := auth.ClaimsFromContext(r.Context()); !ok || claims.AppRole != openapi.ADMIN {
		return out
	}
	if st.KeyAccount != "" {
		out.LockedAccount = strPtr(a.accountEmail(r.Context(), st.KeyAccount))
	}
	if w := st.KeyWarning; w != nil {
		out.KeyWarning.Holders = keyHolders(w.Holders)
		if w.Unchecked != nil {
			out.KeyWarning.UncheckedScopes = *scopeNames(w.Unchecked)
		}
	}
	return out
}

// accountEmail returns the e-mail address of a local account, or "" if there
// is no such account (any more).
func (a *API) accountEmail(ctx context.Context, id string) string {
	if id == dbpkg.AdminUserID {
		return a.admin().Email
	}
	st := a.store()
	if st == nil {
		return ""
	}
	u, err := st.GetUser(ctx, id)
	if err != nil {
		return ""
	}
	return u.Email
}

// withAccount tells the collaboration service which account the password it
// gets with ctx belongs to (collab.WithAccount).
func (a *API) withAccount(ctx context.Context, email string) context.Context {
	if email == a.admin().Email {
		return collab.WithAccount(ctx, dbpkg.AdminUserID)
	}
	st := a.store()
	if st == nil {
		return ctx
	}
	u, err := st.GetUserByEmail(ctx, email)
	if err != nil {
		return ctx
	}
	return collab.WithAccount(ctx, u.ID)
}

func (a *API) GetCollaborationStatus(w http.ResponseWriter, r *http.Request) {
	st, err := a.collab.Status(r.Context())
	if err != nil {
		collabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.statusFor(r, st))
}

func (a *API) SyncCollaboration(w http.ResponseWriter, r *http.Request) {
	st, err := a.collab.Sync(r.Context())
	if err != nil {
		collabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.statusFor(r, st))
}

func toFolder(f *collab.FolderInfo) openapi.FolderInfo {
	out := openapi.FolderInfo{
		Path: f.Path, Writable: f.Writable, Kind: openapi.FolderInfoKind(f.Kind),
		Provider: strPtr(f.Provider), ClubsInside: []openapi.FolderClub{},
	}
	if f.Club != nil {
		out.Club = &openapi.FolderClub{Path: f.Club.Path, Name: f.Club.Name, LeftBehind: f.Club.LeftBehind}
	}
	for _, c := range f.ClubsInside {
		out.ClubsInside = append(out.ClubsInside, openapi.FolderClub{Path: c.Path, Name: c.Name, LeftBehind: c.LeftBehind})
	}
	return out
}

func (a *API) ListCollaborationFolders(w http.ResponseWriter, r *http.Request) {
	out := []openapi.FolderInfo{}
	for _, f := range collab.DetectFolders() {
		a.collab.MarkLeftBehind(r.Context(), &f)
		out = append(out, toFolder(&f))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) CheckCollaborationFolder(w http.ResponseWriter, r *http.Request) {
	var req openapi.CheckFolderRequest
	if !decodeBody(w, r, &req) {
		return
	}
	info, err := collab.CheckFolder(req.Path)
	if err != nil {
		collabError(w, err)
		return
	}
	a.collab.MarkLeftBehind(r.Context(), info)
	writeJSON(w, http.StatusOK, toFolder(info))
}

func (a *API) CreateCollaborationClub(w http.ResponseWriter, r *http.Request) {
	var req openapi.CreateClubRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ClubName) == "" || strings.TrimSpace(req.Person) == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "club name and person are required"})
		return
	}
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()
	if !a.requirePassword(w, r, req.Password) {
		return
	}
	res, err := a.collab.Create(a.withAccount(r.Context(), currentUserID(r)), req.Folder, req.ClubName, req.Person, req.DeviceName, req.Password)
	if err != nil {
		collabError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, openapi.CreateClubResponse{Path: res.Path, ClubId: res.ClubID, RecoveryKit: res.RecoveryKit})
}

// ConfirmCollaborationClub takes a new club into use once its recovery kit is
// kept. The kit is not part of the request.
func (a *API) ConfirmCollaborationClub(w http.ResponseWriter, r *http.Request) {
	var req openapi.ConfirmClubRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if err := a.collab.ConfirmCreate(r.Context(), req.ClubId); err != nil {
		collabError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// UndoCollaborationClub gives up a club that was not confirmed.
func (a *API) UndoCollaborationClub(w http.ResponseWriter, r *http.Request) {
	var req openapi.UndoClubRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if err := a.collab.UndoCreate(r.Context(), req.AcceptUncheckedFolder); err != nil {
		collabError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) JoinCollaborationClub(w http.ResponseWriter, r *http.Request) {
	var req openapi.JoinClubRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Person) == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "person is required"})
		return
	}
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()
	if !a.requirePassword(w, r, req.Password) {
		return
	}
	replace := req.ReplaceLocalData != nil && *req.ReplaceLocalData
	st, err := a.collab.Join(a.withAccount(r.Context(), currentUserID(r)), req.Folder, req.Code, req.Person, req.DeviceName, req.Password, replace)
	if err != nil {
		collabError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toJoinState(st))
}

// toJoinState is the join state of this device as the UI shows it (ADR 0006).
func toJoinState(st *club.JoinState) openapi.SafetyCodeResponse {
	out := openapi.SafetyCodeResponse{
		SafetyCode: st.Code, State: openapi.Ready, ChallengeFixed: st.ChallengeFixed, Warning: st.Warning,
	}
	switch {
	case st.Outdated:
		out.State = openapi.Outdated
	case st.Code == "":
		out.State = openapi.Waiting
	}
	return out
}

// CancelCollaborationJoin withdraws this device's pending join request.
func (a *API) CancelCollaborationJoin(w http.ResponseWriter, r *http.Request) {
	if err := a.collab.CancelJoin(r.Context()); err != nil {
		collabError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// TakeOverCollaborationKeys protects the open device keys with the password of
// the logged-in administrator, so that the account that opened them so far can
// be deleted.
func (a *API) TakeOverCollaborationKeys(w http.ResponseWriter, r *http.Request) {
	var req openapi.TakeOverKeysRequest
	if !decodeBody(w, r, &req) {
		return
	}
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()
	if !a.requirePassword(w, r, req.Password) {
		return
	}
	err := a.collab.TakeOverKeys(a.withAccount(r.Context(), currentUserID(r)), req.Password)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, club.ErrNoClub), errors.Is(err, collab.ErrLocked), errors.Is(err, collab.ErrNoDatabase):
		collabError(w, err)
	case errors.Is(err, collab.ErrKeysPassphraseUnknown):
		log.Printf("%v", err)
		code := "KEYS_PASSWORD_MISMATCH"
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Code: &code,
			Error: "the device keys may now be protected with the password of this account, or be unreadable or missing on disk; take them over again before the app is closed"})
	default:
		log.Printf("%v", err)
		code := "KEYS_TAKE_OVER_FAILED"
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Code: &code,
			Error: "the device keys were not taken over; the former password still opens them"})
	}
}

func (a *API) GetCollaborationSafetyCode(w http.ResponseWriter, r *http.Request) {
	st, err := a.collab.JoinState(r.Context())
	if err != nil {
		collabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toJoinState(st))
}

// PreviewCollaborationRecovery shows which devices have access once the
// recovery kit in the request is used. It changes nothing.
func (a *API) PreviewCollaborationRecovery(w http.ResponseWriter, r *http.Request) {
	var req openapi.RecoveryPreviewRequest
	if !decodeBody(w, r, &req) {
		return
	}
	folder := ""
	if req.Folder != nil {
		folder = *req.Folder
	}
	p, err := a.collab.PreviewRecovery(r.Context(), folder, req.RecoveryKit)
	if err != nil {
		collabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, openapi.RecoveryPreview{
		StateId: p.StateID, ClubName: p.ClubName, Version: int64(p.Version),
		Devices: clubDevices(p.Devices), NonDefaultRoles: roleChanges(p.NonDefaultRoles), AclFork: toFork(p.Fork),
		LostRevocations: lostRevocations(p.LostRevocations),
		Gaps: openapi.AccessListGaps{
			MissingSignature: p.Gaps.MissingSignature, MissingList: p.Gaps.MissingList,
			MissingPrevious: p.Gaps.MissingPrevious, InvalidFile: p.Gaps.InvalidFile,
		},
	})
}

// lostRevocations is never nil.
func lostRevocations(list []collab.LostRevocation) []openapi.AccessListLostRevocation {
	out := make([]openapi.AccessListLostRevocation, 0, len(list))
	for _, l := range list {
		x := openapi.AccessListLostRevocation{
			DeviceId: l.DeviceID, Person: l.Person, DeviceName: strPtr(l.DeviceName),
			RevokedBy: []openapi.AccessListRevoker{}, RevokedByTruncated: l.Truncated,
		}
		for _, r := range l.By {
			x.RevokedBy = append(x.RevokedBy, openapi.AccessListRevoker{
				DeviceId: r.DeviceID, Person: strPtr(r.Person), DeviceName: strPtr(r.DeviceName), New: r.New, RevokedAt: r.At,
			})
		}
		out = append(out, x)
	}
	return out
}

func (a *API) RecoverCollaborationClub(w http.ResponseWriter, r *http.Request) {
	var req openapi.RecoverRequest
	if !decodeBody(w, r, &req) {
		return
	}
	var losses []club.WriteLoss
	if !a.recoverClub(w, r, &req, &losses) {
		return
	}
	st, err := a.collab.Sync(r.Context())
	if err != nil {
		recoverError(w, err, losses)
		return
	}
	out := a.statusFor(r, st)
	if req.ResetRoles != nil {
		out.WriteLosses = writeLosses(losses)
	}
	writeJSON(w, http.StatusOK, out)
}

// recoverError is collabError for a recovery that may have reset the roles
// before err: the person still has to learn which devices lost rw, also if they
// do not try again.
func recoverError(w http.ResponseWriter, err error, losses []club.WriteLoss) {
	status, out := collabFailure(err)
	if len(losses) > 0 {
		out.WriteLosses = writeLosses(losses)
	}
	writeJSON(w, status, out)
}

// writeLosses is never nil.
func writeLosses(losses []club.WriteLoss) *[]openapi.DeviceWriteLoss {
	out := make([]openapi.DeviceWriteLoss, 0, len(losses))
	for _, l := range losses {
		out = append(out, openapi.DeviceWriteLoss{
			DeviceId: l.Device.DeviceID, Person: l.Device.Person, DeviceName: strPtr(l.Device.DeviceName),
			Role: l.Device.Role, Scopes: *scopeNames(l.Scopes),
		})
	}
	return &out
}

// recoverClub checks the password and stores the recovered device keys with
// it while holding a.passwordMu; the sync afterwards runs without the lock.
// It sets losses if the roles were reset, whatever it returns.
func (a *API) recoverClub(w http.ResponseWriter, r *http.Request, req *openapi.RecoverRequest, losses *[]club.WriteLoss) bool {
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()
	if !a.requirePassword(w, r, req.Password) {
		return false
	}
	var opts []club.RecoverOption
	if req.ResetRoles != nil {
		var roles map[string]string
		if req.ResetRoles.DeviceRoles != nil {
			roles = *req.ResetRoles.DeviceRoles
		}
		opts = append(opts, club.ResetRoles(roles, losses))
	}
	folder := ""
	if req.Folder != nil {
		folder = *req.Folder
	}
	branch := ""
	if req.AclBranch != nil {
		branch = *req.AclBranch
	}
	replace := req.ReplaceLocalData != nil && *req.ReplaceLocalData
	ctx := a.withAccount(r.Context(), currentUserID(r))
	if err := a.collab.Recover(ctx, folder, req.RecoveryKit, req.Person, req.DeviceName, req.Password, replace, branch, req.ConfirmedState, opts...); err != nil {
		recoverError(w, err, *losses)
		return false
	}
	return true
}

func (a *API) GetCollaborationLocalData(w http.ResponseWriter, r *http.Request) {
	has, err := a.collab.HasLocalData(r.Context())
	if err != nil {
		collabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, openapi.LocalDataResponse{HasLocalData: has})
}

func toInvite(inv *club.Invite) openapi.ClubInvite {
	return openapi.ClubInvite{
		Id: wire.EncodeB64(inv.ID), Person: inv.Person, Role: inv.Role,
		CreatedAt: inv.CreatedAt, ExpiresAt: inv.ExpiresAt, UsedAt: inv.UsedAt, Code: strPtr(inv.Code),
		Outdated: inv.Outdated(),
	}
}

func (a *API) ListCollaborationInvites(w http.ResponseWriter, r *http.Request) {
	invs, err := a.collab.Invites(r.Context())
	if err != nil {
		collabError(w, err)
		return
	}
	out := []openapi.ClubInvite{}
	for i := range invs {
		out = append(out, toInvite(&invs[i]))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) CreateCollaborationInvite(w http.ResponseWriter, r *http.Request) {
	var req openapi.CreateInviteRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Person) == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "person is required"})
		return
	}
	inv, err := a.collab.CreateInvite(r.Context(), req.Role, req.Person)
	if err != nil {
		collabError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toInvite(inv))
}

func (a *API) WithdrawCollaborationInvite(w http.ResponseWriter, r *http.Request, inviteId string) {
	if err := a.collab.WithdrawInvite(r.Context(), inviteId); err != nil {
		collabError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// requestError turns the reason a request cannot be approved into a stable
// code for the UI.
func requestError(err error) *string {
	if err == nil {
		return nil
	}
	for target, code := range map[error]string{
		club.ErrInviteUnknown: "INVITE_UNKNOWN", club.ErrInviteExpired: "INVITE_EXPIRED",
		club.ErrInviteUsed: "INVITE_USED", club.ErrContested: "INVITE_CONTESTED",
		club.ErrBadProof: "BAD_PROOF", club.ErrBadRequest: "BAD_REQUEST", club.ErrAlreadyListed: "ALREADY_LISTED",
		club.ErrOutdatedRequest: "OUTDATED_REQUEST", club.ErrForeignFile: "FOREIGN_FILE",
	} {
		if errors.Is(err, target) {
			return &code
		}
	}
	code := "INVALID"
	return &code
}

func (a *API) ListCollaborationRequests(w http.ResponseWriter, _ *http.Request) {
	out := []openapi.ClubJoinRequest{}
	for _, req := range a.collab.Requests() {
		out = append(out, openapi.ClubJoinRequest{
			DeviceId: req.DeviceID, Person: req.Person, DeviceName: strPtr(req.DeviceName),
			Role: strPtr(req.Role), Error: requestError(req.Err), Waiting: req.Err == nil && !req.Ready,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) ApproveCollaborationRequest(w http.ResponseWriter, r *http.Request, deviceId string) {
	var req openapi.ApproveRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if err := a.collab.Approve(r.Context(), deviceId, req.SafetyCode); err != nil {
		collabError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) RejectCollaborationRequest(w http.ResponseWriter, r *http.Request, deviceId string) {
	if err := a.collab.Reject(r.Context(), deviceId); err != nil {
		collabError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) ListCollaborationDevices(w http.ResponseWriter, r *http.Request) {
	devs, err := a.collab.Devices(r.Context())
	if err != nil {
		collabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, clubDevices(devs))
}

func (a *API) ChangeCollaborationDeviceRole(w http.ResponseWriter, r *http.Request, deviceId string) {
	var req openapi.ChangeDeviceRoleRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if err := a.collab.ChangeRole(r.Context(), deviceId, req.Role); err != nil {
		collabError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) RevokeCollaborationDevice(w http.ResponseWriter, r *http.Request, deviceId string) {
	// The body is optional.
	var req openapi.RevokeDeviceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}
	if err := a.collab.Revoke(r.Context(), deviceId,
		club.AcceptLost(namedScopes(req.AcceptedLostScopes)...),
		club.AcceptUnknown(namedScopes(req.AcceptedUnknownScopes)...)); err != nil {
		collabError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// roleOrder is the display order of the default roles (spec §4.2).
var roleOrder = []string{acl.RoleBoard, acl.RoleTreasurer, acl.RoleSecretary, acl.RoleCoach, acl.RoleEquipmentManager}

func (a *API) ListCollaborationRoles(w http.ResponseWriter, _ *http.Request) {
	roles := a.collab.Roles()
	ids := make([]string, 0, len(roles))
	for id := range roles {
		ids = append(ids, id)
	}
	rank := func(id string) int {
		for i, r := range roleOrder {
			if r == id {
				return i
			}
		}
		return len(roleOrder)
	}
	sort.Slice(ids, func(i, j int) bool {
		if rank(ids[i]) != rank(ids[j]) {
			return rank(ids[i]) < rank(ids[j])
		}
		return ids[i] < ids[j]
	})
	out := make([]openapi.ClubRole, 0, len(ids))
	for _, id := range ids {
		out = append(out, openapi.ClubRole{Id: id, Permissions: rolePermissions(roles[id])})
	}
	writeJSON(w, http.StatusOK, out)
}

func rolePermissions(role acl.Role) openapi.AreaPermissions {
	return areaPermissions(func(s dbpkg.Scope) string {
		switch p := role[s]; {
		case p.CanWrite():
			return collab.PermWrite
		case p.CanRead():
			return collab.PermRead
		}
		return collab.PermNone
	})
}

// pkID returns the id of a row from its encoded primary key.
func pkID(encoded string) string {
	pk, err := op.DecodePK(encoded)
	if err != nil {
		return encoded
	}
	for _, k := range []string{"id", "member_id"} {
		if v, ok := pk[k]; ok {
			return fmt.Sprint(v)
		}
	}
	return encoded
}

// conflictScopes returns the scopes whose conflicts the login behind r may see
// on a device that may read the scopes canRead names. A conflict shows its
// value, so those about finances need the rights for the finances and the
// mandate references those for the bank data as well. Those about email
// addresses need a device that may read contact data; every app role may. The
// conflicts of scopes not named here are hidden. While the device keys are
// locked the device may read nothing, so only those of members.core are left.
func conflictScopes(r *http.Request, canRead func(dbpkg.Scope) bool) map[dbpkg.Scope]bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	finance := ok && slices.Contains(financeEditors, claims.AppRole) && canRead(dbpkg.ScopeFinance)
	return map[dbpkg.Scope]bool{
		dbpkg.ScopeMembersCore:    true,
		dbpkg.ScopeMembersContact: canRead(dbpkg.ScopeMembersContact),
		dbpkg.ScopeFinance:        finance,
		dbpkg.ScopeMembersBank:    finance && roleMayUseBank(claims.AppRole) && canRead(dbpkg.ScopeMembersBank),
	}
}

// ListCollaborationConflicts returns the values to resolve, without those the
// login may not see (conflictScopes).
func (a *API) ListCollaborationConflicts(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	conflicts, err := st.ListConflicts(r.Context())
	if err != nil {
		writeStoreError(w, err, "", "failed to list conflicts")
		return
	}
	visible := conflictScopes(r, func(s dbpkg.Scope) bool { return a.collab.CanRead(r.Context(), s) })
	out := []openapi.SyncConflict{}
	for _, c := range conflicts {
		if !visible[c.Scope()] {
			continue
		}
		out = append(out, openapi.SyncConflict{
			Table: c.Table, RowId: pkID(c.PK), Column: c.Column, Value: fmt.Sprint(c.Value),
			KeptRowId: pkID(c.KeptPK), DetectedAt: c.DetectedAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// writeScopes maps API path prefixes to the data scopes a write there
// changes. Member writes carry core, contact and bank data in one payload;
// they are allowed if the device may write any of them, and the UI disables
// the fields of the other areas.
var writeScopes = []struct {
	prefix string
	scopes []dbpkg.Scope
}{
	{"/api/v2/members", []dbpkg.Scope{dbpkg.ScopeMembersCore, dbpkg.ScopeMembersContact, dbpkg.ScopeMembersBank}},
	{"/api/v2/roles", []dbpkg.Scope{dbpkg.ScopeMembersCore}},
	{"/api/v2/groups", []dbpkg.Scope{dbpkg.ScopeMembersCore}},
	{"/api/v2/sections", []dbpkg.Scope{dbpkg.ScopeMembersCore}},
	{"/api/v2/finance", []dbpkg.Scope{dbpkg.ScopeFinance}},
	{"/api/v2/inventory", []dbpkg.Scope{dbpkg.ScopeInventory}},
	{"/api/v2/events", []dbpkg.Scope{dbpkg.ScopeMembersCore}},
	{"/api/v2/attendance", []dbpkg.Scope{dbpkg.ScopeMembersCore}},
}

// ScopeGuard rejects what only an admin may do with the collaboration
// (collabOpen), writes the app role of the login may not make (roleWrites)
// and writes to data this device may not change in its club (spec §4.2).
// Other devices would ignore such changes anyway. In local mode every device
// scope is allowed. It runs after the JWT middleware.
func (a *API) ScopeGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !roleMayCollaborate(r) {
			code := codeCollabAdminOnly
			writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code,
				Error: "only an account with the administrator role may set up or manage the collaboration"})
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if !roleMayWrite(r, r.URL.Path) {
			code := "FORBIDDEN"
			writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "your role may not change this data"})
			return
		}
		for _, ws := range writeScopes {
			if !strings.HasPrefix(r.URL.Path, ws.prefix) {
				continue
			}
			allowed := false
			var statusErr error
			for _, s := range ws.scopes {
				ok, err := a.collab.WriteAccess(r.Context(), s)
				if err != nil {
					statusErr = err
					continue
				}
				if ok {
					allowed = true
				}
			}
			if !allowed && statusErr != nil {
				// The permissions are unknown, not denied: fail closed, but
				// say so instead of calling the area read-only.
				log.Printf("scope guard: collaboration status: %v", statusErr)
				code := "COLLAB_STATUS_UNAVAILABLE"
				writeJSON(w, http.StatusServiceUnavailable, openapi.ErrorResponse{Code: &code,
					Error: "the permissions of this device could not be determined; nothing was changed"})
				return
			}
			if !allowed {
				code := "READ_ONLY_AREA"
				writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "your role may not change this data"})
				return
			}
			break
		}
		next.ServeHTTP(w, r)
	})
}
