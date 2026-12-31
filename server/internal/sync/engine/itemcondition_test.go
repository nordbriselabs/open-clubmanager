package engine

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

func (n *node) item(name string) string {
	n.t.Helper()
	it, err := n.store.CreateItem(ctx, store.ItemInput{Name: name, Category: "Sport", Quantity: 1, Location: "Halle"})
	if err != nil {
		n.t.Fatal(err)
	}
	return it.ID
}

func (n *node) setItemStatus(item string, change func(st *store.ItemStatus)) {
	n.t.Helper()
	if _, err := n.store.SetItemStatus(ctx, item, change); err != nil {
		n.t.Fatalf("%s: %v", n.name, err)
	}
}

func (n *node) maintain(item string) {
	n.t.Helper()
	in := store.MaintenanceInput{Date: time.Date(2024, 5, 6, 0, 0, 0, 0, time.UTC)}
	if _, err := n.store.RecordMaintenance(ctx, item, in); err != nil {
		n.t.Fatalf("%s: %v", n.name, err)
	}
}

func setInterval(st *store.ItemStatus) { months := 12; st.IntervalMonths = &months }

// itemState returns the condition and the interval of an item (0 for none), the
// number of its maintenances and whether it can be lent.
func (n *node) itemState(item, member string) string {
	n.t.Helper()
	states, err := n.store.MaintenanceStates(ctx, time.Now(), 30)
	if err != nil {
		n.t.Fatal(err)
	}
	history, err := n.store.ListMaintenance(ctx, item)
	if err != nil {
		n.t.Fatal(err)
	}
	for _, st := range states {
		if st.ItemID != item {
			continue
		}
		months := 0
		if st.IntervalMonths != nil {
			months = *st.IntervalMonths
		}
		_, err := n.store.CreateLoan(ctx, store.LoanInput{ItemID: item, MemberID: member, LoanedAt: time.Now()})
		if err != nil && !errors.Is(err, store.ErrItemNotReady) {
			n.t.Fatal(err)
		}
		return fmt.Sprintf("%s, interval %d, %d maintenances, lent %v", st.Condition, months, len(history), err == nil)
	}
	n.t.Fatalf("%s has no item %s", n.name, item)
	return ""
}

// "Damaged" stays when it is reported after another device entered the first
// interval or maintenance of the item, whichever arrives first. The other way
// round it is still lost, because the first status of an item also sends the
// condition nobody chose (#903).
func TestDamageAfterFirstItemStatusStays(t *testing.T) {
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	member := a.member(1, "Erika", "Mustermann").ID
	syncAll(a, b, c)

	for _, kind := range []struct {
		name  string
		enter func(item string)
		want  string
	}{
		{"interval", func(item string) { b.setItemStatus(item, setInterval) }, "damaged, interval 12, 0 maintenances, lent false"},
		{"maintenance", func(item string) { b.maintain(item) }, "damaged, interval 0, 1 maintenances, lent false"},
	} {
		for _, damageArrivesLast := range []bool{false, true} {
			name := fmt.Sprintf("%s, damage arrives last %v", kind.name, damageArrivesLast)
			t.Run(name, func(t *testing.T) {
				item := a.item(name)
				syncAll(a, b, c)

				kind.enter(item)
				time.Sleep(2 * time.Millisecond)
				a.setItemStatus(item, func(st *store.ItemStatus) { st.Condition = store.ConditionDamaged })

				first, second := a, b
				if damageArrivesLast {
					first, second = b, a
				}
				first.sync()
				c.sync()
				second.sync()
				syncAll(a, b, c)
				for _, n := range []*node{a, b, c} {
					if got := n.itemState(item, member); got != kind.want {
						t.Errorf("%s: %s, want %s", n.name, got, kind.want)
					}
				}
			})
		}
	}
}
