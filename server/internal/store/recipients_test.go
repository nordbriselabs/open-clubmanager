package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestMailRecipients(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	youth, err := s.CreateNamed(ctx, Groups, "Jugend")
	if err != nil {
		t.Fatal(err)
	}
	seniors, err := s.CreateNamed(ctx, Groups, "Senioren")
	if err != nil {
		t.Fatal(err)
	}
	football, err := s.CreateNamed(ctx, Sections, "Fußball")
	if err != nil {
		t.Fatal(err)
	}
	board, err := s.CreateNamed(ctx, Roles, "Vorstand")
	if err != nil {
		t.Fatal(err)
	}

	mk := func(n int, first string, c MemberContact, exit *time.Time, groups, sections, roles []string) Member {
		m, err := s.CreateMember(ctx, MemberInput{Number: n, FirstName: first, LastName: "Kite", ExitDate: exit,
			Contact: c, GroupIDs: &groups, SectionIDs: &sections, RoleIDs: &roles})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	pia := mk(1, "Pia", MemberContact{Email: ptr("pia@example.org"), Street: ptr("Deich 1"), City: ptr("Kiel")},
		nil, []string{youth.ID}, []string{football.ID}, []string{board.ID})
	ole := mk(2, "Ole", MemberContact{Street: ptr("Strand 5"), PostalCode: ptr("24103"), City: ptr("Kiel")},
		nil, []string{youth.ID}, []string{}, []string{})
	ida := mk(3, "Ida", MemberContact{Email: ptr("  ")}, nil, []string{seniors.ID}, []string{football.ID}, []string{})
	mk(4, "Max", MemberContact{Email: ptr("max@example.org")}, date("2026-01-31"), []string{youth.ID}, []string{}, []string{})
	// Leaves later this year: still active today.
	eva := mk(5, "Eva", MemberContact{Email: ptr("eva@example.org")}, date("2026-12-31"), []string{}, []string{}, []string{})

	if _, err := s.CreateFee(ctx, FeeInput{MemberID: ole.ID, Amount: 60, DueDate: *date("2026-03-01"), Year: 2026}); err != nil {
		t.Fatal(err)
	}
	paid := date("2026-03-02")
	if _, err := s.CreateFee(ctx, FeeInput{MemberID: pia.ID, Amount: 60, DueDate: *date("2026-03-01"), PaidDate: paid, Year: 2026}); err != nil {
		t.Fatal(err)
	}

	names := func(list []Recipient) []string {
		out := []string{}
		for _, r := range list {
			out = append(out, r.FirstName)
		}
		return out
	}
	check := func(name string, f RecipientFilter, want ...string) []Recipient {
		t.Helper()
		f.Now = now
		got, err := s.MailRecipients(ctx, f)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if g := names(got); !slices.Equal(g, want) {
			t.Errorf("%s: got %v, want %v", name, g, want)
		}
		return got
	}

	// Default: active members only, ordered by name.
	all := check("active", RecipientFilter{}, "Eva", "Ida", "Ole", "Pia")
	check("all", RecipientFilter{Status: StatusAll}, "Eva", "Ida", "Max", "Ole", "Pia")
	check("former", RecipientFilter{Status: StatusFormer}, "Max")
	check("group", RecipientFilter{GroupIDs: []string{youth.ID}}, "Ole", "Pia")
	check("two groups", RecipientFilter{GroupIDs: []string{youth.ID, seniors.ID}}, "Ida", "Ole", "Pia")
	check("group and section", RecipientFilter{GroupIDs: []string{youth.ID}, SectionIDs: []string{football.ID}}, "Pia")
	check("role", RecipientFilter{RoleIDs: []string{board.ID}}, "Pia")
	check("fee open", RecipientFilter{FeeOpen: true}, "Ole")
	check("unknown group", RecipientFilter{GroupIDs: []string{"missing"}})

	// Blank e-mail addresses count as missing; the address is returned.
	for _, r := range all {
		switch r.ID {
		case ida.ID:
			if r.Email != nil {
				t.Errorf("blank e-mail returned: %q", *r.Email)
			}
		case ole.ID:
			if r.Email != nil || r.Street == nil || *r.Street != "Strand 5" || *r.PostalCode != "24103" || *r.City != "Kiel" {
				t.Errorf("ole = %+v", r)
			}
		case pia.ID:
			if r.Email == nil || *r.Email != "pia@example.org" {
				t.Errorf("pia = %+v", r)
			}
		}
	}

	// A removed group link and a deleted member no longer count.
	if err := s.SetNamedMembers(ctx, Groups, youth.ID, []string{pia.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteMember(ctx, eva.ID); err != nil {
		t.Fatal(err)
	}
	check("after unlink", RecipientFilter{GroupIDs: []string{youth.ID}, Status: StatusAll}, "Pia")
	check("after delete", RecipientFilter{}, "Ida", "Ole", "Pia")
}
