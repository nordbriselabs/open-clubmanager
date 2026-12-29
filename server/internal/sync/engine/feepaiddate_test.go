package engine

import (
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// Two devices work on the assignments of one fee. The paid date from before a
// returned debit comes back when the return is taken back, whichever device
// does it, and also when the other one assigns a part payment at the same time
// (#833).
func TestUndoReturnOfSyncedFee(t *testing.T) {
	t.Parallel()
	for _, paid := range []string{"2024-05-07T00:00:00.000Z", "31.12.2020"} {
		t.Run(paid, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			a, b := newNode(t, "a", folder(t, dir)), newNode(t, "b", folder(t, dir))
			a.create()
			a.admit(b, acl.RoleTreasurer)
			day := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)

			assign := func(n *node, fee, kind string, cents int64) string {
				t.Helper()
				tx, err := n.store.ImportTransaction(ctx, store.TransactionInput{Date: day, Description: "Fee", Amount: 12, Type: kind},
					&store.BankEntry{IsReturn: kind == "expense"}, store.ImportKey{})
				if err != nil {
					t.Fatal(err)
				}
				allocation := store.Allocation{FeeID: fee, AmountCents: cents}
				if _, err := n.store.ConfirmReconciliation(ctx, tx.ID, []store.Allocation{allocation}); err != nil {
					t.Fatal(err)
				}
				return tx.ID
			}
			undo := func(n *node, id string) {
				t.Helper()
				if _, err := n.store.ReopenReconciliation(ctx, id); err != nil {
					t.Fatal(err)
				}
			}
			want := func(when, fee string) {
				t.Helper()
				syncAll(a, b)
				for _, n := range []*node{a, b} {
					if n.count(`SELECT COUNT(*) FROM member_fees WHERE id = ? AND paid_date = ?`, fee, paid) != 1 {
						t.Errorf("%s: %s does not have the paid date %q", when, n.name, paid)
					}
				}
			}
			newFee := func(number int) string {
				t.Helper()
				f, err := a.store.CreateFee(ctx, store.FeeInput{MemberID: a.member(number, "Ada", "Lovelace").ID,
					Amount: 12, DueDate: day, Year: 2024})
				if err != nil {
					t.Fatal(err)
				}
				syncAll(a, b)
				for _, n := range []*node{a, b} {
					n.exec(`UPDATE member_fees SET paid_date = ? WHERE id = ?`, paid, f.ID)
				}
				return f.ID
			}

			// One device after the other.
			fee := newFee(1)
			returned := assign(a, fee, "expense", 1200)
			syncAll(a, b)
			payment := assign(b, fee, "income", 500)
			syncAll(a, b)
			undo(b, returned)
			want("return taken back", fee)
			undo(a, payment)
			want("payment taken back", fee)

			// At the same time.
			fee = newFee(2)
			returned = assign(a, fee, "expense", 1200)
			syncAll(a, b)
			undo(a, returned)
			payment = assign(b, fee, "income", 500)
			want("return taken back during a payment", fee)
			undo(b, payment)
			want("payment of the same time taken back", fee)
		})
	}
}
