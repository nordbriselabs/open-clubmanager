package engine

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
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

// "Damaged" stays when another device enters the first interval or maintenance
// of the item without knowing of it, whichever is entered and whichever arrives
// first: the condition nobody chose is not sent (#903).
func TestDamageAndFirstItemStatusStay(t *testing.T) {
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
		for _, damageFirst := range []bool{false, true} {
			for _, damageArrivesLast := range []bool{false, true} {
				name := fmt.Sprintf("%s, damage first %v, damage arrives last %v", kind.name, damageFirst, damageArrivesLast)
				t.Run(name, func(t *testing.T) {
					item := a.item(name)
					syncAll(a, b, c)

					steps := []func(){func() { kind.enter(item) }, func() { a.setItemStatus(item, damage) }}
					if damageFirst {
						slices.Reverse(steps)
					}
					steps[0]()
					time.Sleep(2 * time.Millisecond)
					steps[1]()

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
}

func damage(st *store.ItemStatus) { st.Condition = store.ConditionDamaged }

// "Ready" chosen in a maintenance wins over an older "damaged", also when the
// item had a status without a condition before.
func TestChosenReadyWinsOverOlderDamage(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	member := a.member(1, "Erika", "Mustermann").ID
	item := a.item("Boot")
	syncAll(a, b)

	b.setItemStatus(item, setInterval)
	time.Sleep(2 * time.Millisecond)
	a.setItemStatus(item, damage)
	time.Sleep(2 * time.Millisecond)
	ready := store.ConditionReady
	if _, err := b.store.RecordMaintenance(ctx, item, store.MaintenanceInput{Date: time.Date(2024, 5, 6, 0, 0, 0, 0, time.UTC), Condition: &ready}); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	for _, n := range []*node{a, b} {
		if got, want := n.itemState(item, member), "ready, interval 12, 1 maintenances, lent true"; got != want {
			t.Errorf("%s: %s, want %s", n.name, got, want)
		}
	}
}

// status returns the stored status of item and the clock of its condition.
// created_at is left out: each device fills in its own.
func (n *node) status(item string) string {
	n.t.Helper()
	return n.rows(`SELECT condition, interval_months, next_due_date, updated_at, deleted_at,
		(SELECT hlc FROM sync_field_clock WHERE tbl = 'inventory_item_status' AND col = 'condition' AND hlc <> '' AND instr(pk, item_id) > 0)
		FROM inventory_item_status WHERE item_id = '` + item + `'`)
}

// A device that joins from a snapshot with a status whose condition nobody
// chose gets the same state. "Ready" chosen there is sent, and an older
// "damaged" that arrives afterwards does not replace it.
func TestJoinWithUnchosenCondition(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create()
	member := a.member(1, "Erika", "Mustermann").ID
	item, other := a.item("Boot"), a.item("Zelt")
	a.setItemStatus(item, setInterval)
	a.setItemStatus(other, setInterval)
	a.wantJoined(a.periodicNow())

	j := newNode(t, "k", a.tr)
	a.admit(j, acl.RoleBoard)
	j.sync()
	for _, id := range []string{item, other} {
		if got, want := j.status(id), a.status(id); got != want {
			t.Errorf("status is %s, want %s", got, want)
		}
	}

	a.setItemStatus(item, damage)
	a.setItemStatus(other, damage)
	time.Sleep(2 * time.Millisecond)
	j.setItemStatus(item, func(st *store.ItemStatus) { st.Condition = store.ConditionReady })
	syncAll(a, j)
	for _, n := range []*node{a, j} {
		if got, want := n.itemState(item, member), "ready, interval 12, 0 maintenances, lent true"; got != want {
			t.Errorf("%s: chosen: %s, want %s", n.name, got, want)
		}
		if got, want := n.itemState(other, member), "damaged, interval 12, 0 maintenances, lent false"; got != want {
			t.Errorf("%s: not chosen: %s, want %s", n.name, got, want)
		}
	}
}

// A rebuild keeps a status whose condition nobody chose, of another device and
// of its own, and an older "damaged" still wins over it afterwards.
func TestRebuildWithUnchosenCondition(t *testing.T) {
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	member := a.member(1, "Erika", "Mustermann").ID
	foreign, own := a.item("Boot"), a.item("Zelt")
	syncAll(a, b, c)
	a.setItemStatus(own, damage) // a uploads it after the rebuild
	time.Sleep(2 * time.Millisecond)
	b.setItemStatus(own, setInterval)
	c.item("Beyond the cutoff")
	c.sync()
	b.sync()
	if _, err := a.club.Revoke(ctx, c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	before := b.status(own)
	rep := b.sync()
	if !slices.Contains(rep.Rebuilt, db.ScopeInventory) {
		t.Fatalf("rebuilt %v, want the inventory", rep.Rebuilt)
	}
	if got := b.status(own); got != before {
		t.Errorf("own status after the rebuild is %s, want %s", got, before)
	}
	a.setItemStatus(foreign, setInterval)
	syncAll(a, b)
	if got, want := b.status(foreign), a.status(foreign); got != want {
		t.Errorf("status of the other device is %s, want %s", got, want)
	}
	for _, n := range []*node{a, b} {
		if got, want := n.itemState(own, member), "damaged, interval 12, 0 maintenances, lent false"; got != want {
			t.Errorf("%s: %s, want %s", n.name, got, want)
		}
	}
}
