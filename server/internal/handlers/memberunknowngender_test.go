package handlers

import (
	"net/http"
	"strings"
	"testing"
)

// A member whose stored gender is unknown to this version (synced from a
// newer one) can be saved over the API by a device without write permission
// on master data, as long as the gender is sent unchanged. Another unknown
// value stays invalid.
func TestUpdateMemberKeepsUnknownStoredGender(t *testing.T) {
	conn, h, body, id := memberScopeSetup(t)
	if _, err := conn.Exec(`UPDATE members SET gender = 'nonbinary' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	lockClub(t, conn)
	path := "/api/v2/members/" + id

	delete(body, "iban")  // the locked device gets neither bank data (#643)
	delete(body, "email") // nor contact data (#718)
	body["gender"], body["expectedVersionToken"] = "nonbinary", memberToken(t, h, path)
	if rec := doRaw(t, h, http.MethodPut, path, body); rec.Code != http.StatusOK {
		t.Fatalf("save with unchanged unknown gender = %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if n := countRows(t, conn, "sync_outbox"); n != 0 {
		t.Errorf("%d ops after unchanged save, want 0", n)
	}

	body["gender"] = "agender"
	rec := doRaw(t, h, http.MethodPut, path, body)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"gender"`) ||
		!strings.Contains(rec.Body.String(), `"invalid"`) {
		t.Fatalf("save with changed unknown gender = %d (%s), want 400 gender invalid", rec.Code, rec.Body.String())
	}
	var stored string
	if err := conn.QueryRow(`SELECT gender FROM members WHERE id = ?`, id).Scan(&stored); err != nil || stored != "nonbinary" {
		t.Errorf("stored gender = %q (%v), want nonbinary", stored, err)
	}
}
