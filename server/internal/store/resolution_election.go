package store

import (
	"context"
	"errors"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Errors of elections (#323).
var (
	// ErrInvalidElection is returned when an election to write does not name
	// a live role and a live member.
	ErrInvalidElection = errors.New("invalid election")
	// ErrElectionNotConfirmed is returned when an election is to be taken
	// over without the user's explicit confirmation.
	ErrElectionNotConfirmed = errors.New("election not confirmed")
	// ErrNotAnElection is returned when a resolution to take over is no
	// election.
	ErrNotAnElection = errors.New("resolution is no election")
	// ErrElectionNotAdopted is returned when the election to take over was
	// not adopted.
	ErrElectionNotAdopted = errors.New("election not adopted")
	// ErrElectionTargetGone is returned when the role or member of the
	// election to take over is deleted or not on this device.
	ErrElectionTargetGone = errors.New("role or member of the election is gone")
)

// Election marks a resolution as the election of a member to a club office
// (a role of the club structure, table roles). It never touches user
// accounts, app roles or the sync ACL.
type Election struct {
	RoleID   string
	MemberID string
}

// ResolutionElection is the election of a stored resolution as read.
type ResolutionElection struct {
	RoleID string
	// RoleName is empty and RoleRemoved true when the role is deleted or not
	// on this device.
	RoleName    string
	RoleRemoved bool
	MemberID    string
	// MemberFirstName and MemberLastName are empty and MemberRemoved true
	// when the member is deleted or not on this device.
	MemberFirstName string
	MemberLastName  string
	MemberRemoved   bool
	// Held reports whether the member currently holds the role (live
	// member_roles link).
	Held bool
}

// checkElection returns ErrInvalidElection unless e is nil or names a live
// role and a live member.
func checkElection(w *writer, e *Election) error {
	if e == nil {
		return nil
	}
	for _, c := range []struct{ table, id string }{{"roles", e.RoleID}, {"members", e.MemberID}} {
		ok, err := w.exists(`SELECT 1 FROM `+c.table+` WHERE id = ? AND deleted_at IS NULL`, c.id)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalidElection
		}
	}
	return nil
}

// ApplyElectionInput is the request to take an election over as a club
// office.
type ApplyElectionInput struct {
	// Confirm must be true: the user explicitly confirmed taking it over.
	Confirm bool
	// RemovePreviousHolders removes every other member from the role.
	// Otherwise previous holders keep it.
	RemovePreviousHolders bool
}

// ElectionResult is what taking over an election changed.
type ElectionResult struct {
	RoleID   string
	MemberID string
	// AlreadyHeld is true when the member held the role before.
	AlreadyHeld bool
	// RemovedMemberIDs are the previous holders removed from the role.
	RemovedMemberIDs []string
}

// ApplyElection takes the adopted election of a live resolution of an
// assembly over as a club office: the elected member gets the role
// (member_roles); previous holders lose it only with RemovePreviousHolders,
// and their links are tombstoned, not deleted. It writes nothing else: no
// user accounts, app roles or sync ACL. Without Confirm, for a resolution
// that is no election or was not adopted, or when role or member are gone,
// nothing is written.
func (s *Store) ApplyElection(ctx context.Context, eventID, resolutionID string, in ApplyElectionInput) (ElectionResult, error) {
	if !in.Confirm {
		return ElectionResult{}, ErrElectionNotConfirmed
	}
	var res ElectionResult
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := liveAssembly(w, eventID); err != nil {
			return err
		}
		r, err := scanResolution(w.QueryRowContext(w.ctx, `SELECT `+resolutionColumns+` FROM assembly_resolutions r`+resolutionJoins+`
			WHERE r.id = ? AND i.event_id = ? AND r.deleted_at IS NULL`, resolutionID, eventID))
		if err != nil {
			return mapErr(err)
		}
		e := r.Election
		switch {
		case e == nil:
			return ErrNotAnElection
		case r.Outcome != OutcomeAdopted:
			return ErrElectionNotAdopted
		case e.RoleRemoved || e.MemberRemoved:
			return ErrElectionTargetGone
		}
		res = ElectionResult{RoleID: e.RoleID, MemberID: e.MemberID, AlreadyHeld: e.Held, RemovedMemberIDs: []string{}}
		if in.RemovePreviousHolders {
			if res.RemovedMemberIDs, err = otherHolders(w, e.RoleID, e.MemberID); err != nil {
				return err
			}
			if _, err := w.update("member_roles", `role_id = ? AND member_id <> ? AND deleted_at IS NULL`,
				[]any{e.RoleID, e.MemberID}, row{"deleted_at": db.Now()}); err != nil {
				return err
			}
		}
		if e.Held {
			return nil
		}
		return w.upsert("member_roles", row{"member_id": e.MemberID, "role_id": e.RoleID}, row{"deleted_at": nil})
	})
	if err != nil {
		return ElectionResult{}, err
	}
	return res, nil
}

// otherHolders returns the members other than memberID that hold a role,
// ordered by id.
func otherHolders(w *writer, roleID, memberID string) ([]string, error) {
	rows, err := w.QueryContext(w.ctx, `SELECT member_id FROM member_roles
		WHERE role_id = ? AND member_id <> ? AND deleted_at IS NULL ORDER BY member_id`, roleID, memberID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
