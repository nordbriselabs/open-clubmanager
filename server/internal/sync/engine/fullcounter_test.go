package engine

import (
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// A device whose segment carries an HLC at the drift limit with a full counter
// does not keep others from saving (§12, issue #968). The next own change then
// lies beyond the limit of a device whose wall clock is behind: that one applies
// it all the same and only warns.
func TestFullCounterAtDriftLimit(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	b.eng.Now = func() time.Time { return time.Now().Add(-10 * time.Second) }

	clock := func(n *node) string {
		var s string
		if err := n.conn.QueryRow(`SELECT hlc FROM sync_device WHERE id = 1`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	c.setHLC(futureMS(time.Hour), 0xfffe)
	if _, err := c.store.CreateNamed(ctx, store.Groups, "from c"); err != nil {
		t.Fatal(err)
	}
	full := clock(c)
	if full[12:] != "-ffff" {
		t.Fatalf("clock of c %s, want a full counter", full)
	}
	c.sync()
	a.sync()
	if got := clock(a); got != full {
		t.Fatalf("clock of a %s, want %s", got, full)
	}

	done := make(chan error, 1)
	go func() {
		_, err := a.store.CreateNamed(ctx, store.Groups, "from a")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a cannot save: its clock waits for the wall clock")
	}
	if got := clock(a); got <= full || got[12:] != "-0000" {
		t.Errorf("clock of a %s after %s", got, full)
	}

	a.sync()
	b.sync()
	if st, seq := b.stream(a.dev.ID, db.ScopeMembersCore); st != StatusOK || seq == 0 {
		t.Errorf("stream of a on b: %s %d", st, seq)
	}
	if n := b.count(`SELECT COUNT(*) FROM groups WHERE name = 'from a'`); n != 1 {
		t.Error("b did not apply the change of a")
	}
	if n := b.count(`SELECT COUNT(*) FROM sync_clock_warnings WHERE device_id = ?`, a.dev.ID); n != 1 {
		t.Error("b does not warn about the clock of a")
	}
	if got := clock(b); got >= full {
		t.Errorf("clock of b followed to %s", got)
	}
	// b can go on writing, and everyone ends up with the same state.
	b.member(1, "Erika", "Mustermann")
	syncAll(a, b, c)
	converged(t, nil, a, b, c)
}
