package store

import (
	"context"
	"encoding/json"
	"testing"
)

// Another device can send any text for a date. One that is outside the years
// 0 to 9999 in UTC counts as unreadable, so that it does not make the whole
// member list fail; the stored value stays as it is.
func TestDateOutsideJSONYears(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	m, err := s.CreateMember(ctx, MemberInput{Number: 1, FirstName: "Ada", LastName: "Lovelace", Birthday: date("1815-12-10")})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"9999-12-31T23:59:59-05:00", "0000-01-01T00:00:00+05:00"} {
		if _, err := conn.Exec(`UPDATE members SET birthday = ?, created_at = ? WHERE id = ?`, v, v, m.ID); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetMember(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := json.Marshal(got); err != nil {
			t.Errorf("%s: %v", v, err)
		}
		if got.Birthday != nil || !got.CreatedAt.IsZero() {
			t.Errorf("%s: birthday %v, created %v", v, got.Birthday, got.CreatedAt)
		}
		var stored string
		if err := conn.QueryRow(`SELECT birthday FROM members WHERE id = ?`, m.ID).Scan(&stored); err != nil || stored != v {
			t.Errorf("stored %q, %v", stored, err)
		}
	}
	for _, v := range []string{"9999-12-31T23:59:59.999Z", "0000-01-01"} {
		if _, err := conn.Exec(`UPDATE members SET birthday = ? WHERE id = ?`, v, m.ID); err != nil {
			t.Fatal(err)
		}
		if got, err := s.GetMember(ctx, m.ID); err != nil || got.Birthday == nil {
			t.Errorf("%s: birthday %v, %v", v, got.Birthday, err)
		}
	}
}
