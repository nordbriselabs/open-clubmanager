package handlers

import (
	"net/http"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Loading a member, changing the name and saving it, as the member dialog
// does, keeps dates the app cannot read, whether the date fields are sent
// empty or left out, and whether or not the login sees bank data.
func TestUpdateMemberKeepsUnreadableDates(t *testing.T) {
	for _, text := range []string{"31.12.2020", "9999-12-31T23:59:59-05:00"} {
		for _, role := range []openapi.AppRole{openapi.TREASURER, openapi.SECRETARY} {
			for _, explicit := range []bool{false, true} {
				name := text + " " + string(role)
				if explicit {
					name += " null"
				}
				t.Run(name, func(t *testing.T) {
					b := newMemberBankAPI(t, true)
					id, path := b.member(1, "Grace")
					for _, query := range []string{
						`UPDATE members SET birthday = ?1, entry_date = ?1, exit_date = ?1 WHERE id = ?2`,
						`UPDATE member_bank_details SET sepa_mandate_date = ?1 WHERE member_id = ?2`,
					} {
						if _, err := b.conn.Exec(query, text, id); err != nil {
							t.Fatal(err)
						}
					}
					b.clearOutbox()

					member := expectLoaded(b.must(role, http.MethodGet, path, nil))
					for _, field := range []string{"birthday", "entryDate", "exitDate", "sepaMandateDate"} {
						if member[field] != nil {
							t.Fatalf("%s = %v is shown", field, member[field])
						}
						if explicit {
							member[field] = nil
						}
					}
					member["firstName"] = "Amazing Grace"
					if got := b.must(role, http.MethodPut, path, member); got["firstName"] != "Amazing Grace" {
						t.Errorf("first name = %v", got["firstName"])
					}

					var kept bool
					if err := b.conn.QueryRow(`SELECT m.birthday = ?1 AND m.entry_date = ?1 AND m.exit_date = ?1
						AND d.sepa_mandate_date = ?1 AND d.deleted_at IS NULL
						FROM members m JOIN member_bank_details d ON d.member_id = m.id WHERE m.id = ?2`, text, id).Scan(&kept); err != nil {
						t.Fatal(err)
					}
					if !kept {
						t.Error("an unreadable date was changed")
					}
					if n := b.ops(""); n != 1 {
						t.Errorf("%d changes recorded, want only the name", n)
					}
				})
			}
		}
	}
}
