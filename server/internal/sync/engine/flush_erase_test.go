package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// ownSegmentOps returns the ops of all segments of n in the folder, as JSON by
// HLC. It fails if a stream has a gap or two segments hold the same change.
func (n *node) ownSegmentOps() map[string]string {
	n.t.Helper()
	defer n.eng.withKeys()()
	out := map[string]string{}
	for _, s := range db.Scopes {
		_, last := n.stream(n.dev.ID, s)
		for seq := 1; seq <= last; seq++ {
			raw, err := n.tr.Get(ctx, layout.SegmentPath(n.dev.ID, s, uint64(seq)))
			if err != nil {
				n.t.Fatalf("%s: segment %s/%d of %d: %v", n.name, s, seq, last, err)
			}
			c, err := n.eng.openOwn(ctx, n.club.Chain(), s, raw)
			if err != nil || !c.opened {
				n.t.Fatalf("%s: segment %s/%d not opened: %v", n.name, s, seq, err)
			}
			for _, o := range c.ops {
				data, err := json.Marshal(o)
				if err != nil {
					n.t.Fatal(err)
				}
				if _, twice := out[o.HLC]; twice {
					n.t.Errorf("%s: change sent twice: %s", n.name, data)
				}
				out[o.HLC] = string(data)
			}
		}
	}
	return out
}

// A member is erased for good while a flush runs: after it looked into the
// outbox for the keys it needs, before its transaction. No segment holds the
// erased values, and every other change is sent exactly once, also those made in
// between (#748).
func TestFlushSkipsValuesErasedMeanwhile(t *testing.T) {
	for name, takenBack := range map[string]bool{"never sent": false, "taken back from a void segment": true} {
		t.Run(name, func(t *testing.T) {
			openPurgeGate(t)
			mem := transport.NewMemory()
			a, b := newNode(t, "a", mem), newNode(t, "b", mem)
			a.create()
			a.admit(b, acl.RoleBoard)
			syncAll(a, b)

			member := a.former(1, "Musterfrau") // two changes
			if takenBack {
				a.exec(`UPDATE sync_outbox SET taken_back = ?, taken_from = 1`, replica.OutboxTakenBack)
			}
			a.member(2, "Max", "Before")
			_, before := a.stream(a.dev.ID, core)

			// flush fetches the keys outside its transaction.
			erased := false
			a.eng.scopeKey = func(ctx context.Context, s db.Scope, epoch uint64) ([]byte, error) {
				if !erased {
					erased = true
					a.erase(member, "Musterfrau")
					a.member(3, "Mia", "Meanwhile")
					a.transaction("Meanwhile") // in a scope the flush had nothing to send in
				}
				return a.club.ScopeKey(ctx, s, epoch)
			}
			a.flushOnly()
			a.eng.scopeKey = nil
			if !erased {
				t.Fatal("the flush fetched no key")
			}
			if _, seq := a.stream(a.dev.ID, core); seq != before+1 {
				t.Errorf("own stream at seq %d, want %d", seq, before+1)
			}
			if n := a.count(`SELECT COUNT(*) FROM sync_outbox WHERE scope = ? AND taken_back != ?`, db.ScopeFinance, replica.OutboxEmpty); n != 1 {
				t.Errorf("%d changes wait in finance, want 1", n)
			}
			// The marks the erasure made are kept: a rebuild completes these
			// changes if the erasure stops counting.
			want := 0
			if takenBack {
				want = 2
			}
			if n := a.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back = ?`, replica.OutboxEmpty); n != want {
				t.Errorf("%d empty entries in the outbox, want %d: %s", n, want, a.takenBack())
			}

			syncAll(a, b)
			sent := a.ownSegmentOps()
			for _, o := range sent {
				if strings.Contains(o, "Musterfrau") || strings.Contains(o, "Erika") {
					t.Errorf("a segment holds erased values: %s", o)
				}
			}
			if n := a.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back != ?`, replica.OutboxEmpty); n != 0 {
				t.Errorf("%d changes not sent", n)
			}
			if n := a.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ?`, a.dev.ID); n != len(sent) {
				t.Errorf("%d changes in the history, %d in the segments", n, len(sent))
			}
			if !b.hasMember(2) || !b.hasMember(3) || b.count(`SELECT COUNT(*) FROM finance_transactions WHERE description = 'Meanwhile'`) != 1 {
				t.Error("a change did not reach b")
			}
			converged(t, nil, a, b)
		})
	}
}
