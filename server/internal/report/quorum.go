package report

import (
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// QuorumReport says whether a general meeting has a quorum. It holds counts
// only, no names.
type QuorumReport struct {
	// Date is the day of the meeting.
	Date   time.Time
	Quorum store.Quorum
	// Eligible is the number of members entitled to vote (the voting roll
	// without the members without birthday).
	Eligible int
	// PresentEligible is the number of them recorded present.
	PresentEligible int
	// PresentWithoutBirthday counts present members without a valid
	// birthday, whose right to vote has to be checked by hand. They are not
	// counted towards the quorum.
	PresentWithoutBirthday int
	// PresentWithoutVote counts the other present members: below the
	// minimum age, no members on the day of the meeting, or guests.
	PresentWithoutVote int
	// Required is the number of present members entitled to vote the quorum
	// needs (store.Quorum.Required).
	Required int
	Quorate  bool
}

// AssemblyQuorum counts the members of the voting roll recorded present
// (present holds member ids) and compares them with the quorum. Only members
// entitled to vote count; an invalid quorum counts as none.
func AssemblyQuorum(roll VotingRollReport, present map[string]bool, q store.Quorum) QuorumReport {
	if !q.Valid() {
		q = store.Quorum{Kind: store.QuorumNone}
	}
	r := QuorumReport{Date: roll.Date, Quorum: q, Eligible: len(roll.Eligible)}
	for _, e := range roll.Eligible {
		if present[e.MemberID] {
			r.PresentEligible++
		}
	}
	for _, e := range roll.NoBirthday {
		if present[e.MemberID] {
			r.PresentWithoutBirthday++
		}
	}
	r.PresentWithoutVote = len(present) - r.PresentEligible - r.PresentWithoutBirthday
	r.Required = q.Required(r.Eligible)
	r.Quorate = r.PresentEligible >= r.Required
	return r
}
