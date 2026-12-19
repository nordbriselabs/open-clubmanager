package report

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// Only present members entitled to vote count towards the quorum: present
// members below the minimum age, without birthday, who are no members on
// the day or who are not on the roll at all are counted apart.
func TestQuorumCountsOnlyPresentVoters(t *testing.T) {
	members := []store.Member{
		voter("a", 1, "A", "1980-01-01", "", ""),
		voter("b", 2, "B", "1980-01-01", "", ""),
		voter("c", 3, "C", "1980-01-01", "", ""),
		voter("d", 4, "D", "1980-01-01", "", ""),
		voter("child", 5, "E", "2020-01-01", "", ""),
		voter("nobirthday", 6, "F", "", "", ""),
		voter("left", 7, "G", "1980-01-01", "", "2027-03-19"),
	}
	roll := VotingRoll(members, "Versammlung", day("2027-03-20"), 16)
	present := map[string]bool{"a": true, "b": true, "child": true, "nobirthday": true, "left": true, "guest": true}
	q := AssemblyQuorum(roll, present, store.Quorum{Kind: store.QuorumPercent, Value: 50})
	want := QuorumReport{Date: roll.Date, Quorum: store.Quorum{Kind: store.QuorumPercent, Value: 50},
		Eligible: 4, PresentEligible: 2, PresentWithoutBirthday: 1, PresentWithoutVote: 3, Required: 2, Quorate: true}
	if q != want {
		t.Errorf("quorum = %+v, want %+v", q, want)
	}
	// Without the second voter, the meeting falls one short of the quorum,
	// however many others are present.
	delete(present, "b")
	if q := AssemblyQuorum(roll, present, store.Quorum{Kind: store.QuorumPercent, Value: 50}); q.PresentEligible != 1 || q.Quorate {
		t.Errorf("one voter of four at 50%%: %+v", q)
	}
}

// The meeting has a quorum from exactly the required number on; a
// percentage is rounded up before comparing.
func TestQuorumBoundaries(t *testing.T) {
	members := make([]store.Member, 9)
	ids := []string{"m1", "m2", "m3", "m4", "m5", "m6", "m7", "m8", "m9"}
	for i, id := range ids {
		members[i] = voter(id, i+1, id, "1980-01-01", "", "")
	}
	roll := VotingRoll(members, "", day("2027-03-20"), 16)
	presentFirst := func(n int) map[string]bool {
		p := map[string]bool{}
		for _, id := range ids[:n] {
			p[id] = true
		}
		return p
	}
	cases := []struct {
		q        store.Quorum
		present  int
		required int
		quorate  bool
	}{
		// 50 % of 9 is 4.5: five are needed.
		{store.Quorum{Kind: store.QuorumPercent, Value: 50}, 4, 5, false},
		{store.Quorum{Kind: store.QuorumPercent, Value: 50}, 5, 5, true},
		{store.Quorum{Kind: store.QuorumPercent, Value: 100}, 8, 9, false},
		{store.Quorum{Kind: store.QuorumPercent, Value: 100}, 9, 9, true},
		{store.Quorum{Kind: store.QuorumCount, Value: 3}, 2, 3, false},
		{store.Quorum{Kind: store.QuorumCount, Value: 3}, 3, 3, true},
		// More than there are voters: never a quorum.
		{store.Quorum{Kind: store.QuorumCount, Value: 10}, 9, 10, false},
		{store.Quorum{Kind: store.QuorumNone}, 0, 0, true},
	}
	for _, c := range cases {
		got := AssemblyQuorum(roll, presentFirst(c.present), c.q)
		if got.Eligible != 9 || got.PresentEligible != c.present || got.Required != c.required || got.Quorate != c.quorate {
			t.Errorf("%+v with %d present: %+v", c.q, c.present, got)
		}
	}
}

// An invalid quorum (which the store never returns) counts as none rather
// than being trusted.
func TestQuorumInvalidCountsAsNone(t *testing.T) {
	roll := VotingRoll([]store.Member{voter("a", 1, "A", "1980-01-01", "", "")}, "", day("2027-03-20"), 16)
	got := AssemblyQuorum(roll, nil, store.Quorum{Kind: store.QuorumPercent, Value: 400})
	if got.Quorum != (store.Quorum{Kind: store.QuorumNone}) || got.Required != 0 || !got.Quorate || got.Eligible != 1 {
		t.Errorf("invalid quorum: %+v", got)
	}
}
