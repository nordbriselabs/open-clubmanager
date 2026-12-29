package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

const requeueClock = "0000019a1b2c-0001"

// waitingInsert is a new member that was sent without the names a purge took.
const waitingInsert = `{"t":"members","pk":{"id":"m1"},"hlc":"` + requeueClock + `","set":{"id":"m1"}}`

// sent adds raw to the history of n as a change of device in segment seq.
func (n *node) sent(device string, s db.Scope, seq, epoch int, raw string) {
	n.t.Helper()
	n.exec(`INSERT INTO sync_history (scope, device_id, seq, tbl, pk, clock_epoch, hlc, op)
		VALUES (?1, ?2, ?3, json_extract(?5, '$.t'), json_extract(?5, '$.pk'), ?4, json_extract(?5, '$.hlc'), ?5)`, s, device, seq, epoch, raw)
}

// waits adds raw to the changes that wait on n for their row.
func (n *node) waits(device string, s db.Scope, raw string) {
	n.t.Helper()
	n.exec(`INSERT INTO sync_pending (scope, device_id, clock_epoch, hlc, op, reason) VALUES (?, ?, 1, ?, ?, 'row missing')`, s, device, requeueClock, raw)
}

// Only an own insert that was sent without required columns and waits here for its row
// goes back into the outbox, unchanged and once.
func TestRequeueInserts(t *testing.T) {
	t.Parallel()
	const core = db.ScopeMembersCore
	replace := func(old, new string) string { return strings.Replace(waitingInsert, old, new, 1) }
	complete := replace(`"set":{"id":"m1"}`, `"set":{"id":"m1","number":0,"first_name":"","last_name":""}`)
	for name, c := range map[string]struct {
		setup func(n *node, self string)
		held  []db.Scope
		want  int // clock epoch of the change put back, 0 if none is
	}{
		"nothing waits": {setup: func(n *node, self string) { n.sent(self, core, 1, 7, waitingInsert) }},
		"waits": {want: 7, setup: func(n *node, self string) {
			n.sent(self, core, 1, 7, waitingInsert)
			n.waits(self, core, waitingInsert)
		}},
		"waits twice": {want: 7, setup: func(n *node, self string) {
			n.sent(self, core, 1, 7, waitingInsert)
			n.waits(self, core, waitingInsert)
			n.waits(self, core, waitingInsert)
		}},
		"beside others": {want: 7, setup: func(n *node, self string) {
			n.waits("other", core, waitingInsert)
			n.waits(self, core, "not json")
			n.waits(self, core, replace(`"set":{"id":"m1"}`, `"purge":["first_name"]`))
			n.sent(self, core, 1, 7, waitingInsert)
			n.waits(self, core, waitingInsert)
		}},
		// The first was void and the change was sent again. Which clock epoch it is
		// sent under must not depend on the order in which the history was written.
		"sent twice": {want: 7, setup: func(n *node, self string) {
			n.sent(self, core, 2, 8, waitingInsert)
			n.sent(self, core, 1, 7, waitingInsert)
			n.waits(self, core, waitingInsert)
		}},
		"sent again with the columns": {setup: func(n *node, self string) {
			n.sent(self, core, 1, 7, waitingInsert)
			n.sent(self, core, 2, 7, complete)
			n.waits(self, core, waitingInsert)
		}},
		"sent with the columns": {setup: func(n *node, self string) {
			n.sent(self, core, 1, 7, complete)
			n.waits(self, core, complete)
		}},
		"never sent": {setup: func(n *node, self string) { n.waits(self, core, waitingInsert) }},
		"sent in another scope": {setup: func(n *node, self string) {
			n.sent(self, db.ScopeFinance, 1, 7, waitingInsert)
			n.waits(self, core, waitingInsert)
		}},
		"of another device": {setup: func(n *node, self string) {
			n.sent("other", core, 1, 7, waitingInsert)
			n.waits("other", core, waitingInsert)
		}},
		"only a purge waits": {setup: func(n *node, self string) {
			n.sent(self, core, 1, 7, waitingInsert)
			n.waits(self, core, replace(`"set":{"id":"m1"}`, `"purge":["first_name"]`))
		}},
		"another row waits": {setup: func(n *node, self string) {
			n.sent(self, core, 1, 7, waitingInsert)
			n.waits(self, core, replace(`"pk":{"id":"m1"}`, `"pk":{"id":"m2"}`))
		}},
		"unreadable": {setup: func(n *node, self string) {
			n.sent(self, core, 1, 7, waitingInsert)
			n.waits(self, core, "not json")
		}},
		"scope held": {held: []db.Scope{core}, setup: func(n *node, self string) {
			n.sent(self, core, 1, 7, waitingInsert)
			n.waits(self, core, waitingInsert)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			n := newNode(t, "a", folder(t, t.TempDir()))
			n.create()
			n.exec(`DELETE FROM sync_outbox`)
			c.setup(n, n.dev.ID)
			want := ""
			if c.want != 0 {
				want = fmt.Sprintf("scope=%s hlc=%s clock_epoch=%d op=%s \n", core, requeueClock, c.want, waitingInsert)
			}
			for i := range 2 { // the second time it is in the outbox already
				if err := n.eng.requeueInserts(ctx, n.club.Head(), c.held); err != nil {
					t.Fatal(err)
				}
				if got := n.rows(`SELECT scope, hlc, clock_epoch, op FROM sync_outbox`); got != want {
					t.Fatalf("run %d: outbox\n%swant\n%s", i+1, got, want)
				}
			}
		})
	}
}

// The own history only grows. A sync may read it only for a change that waits, never
// as a whole to look for one (#853): the plan starts with sync_pending, and all that
// reads sync_history or runs once per row of it comes after that.
func TestRequeuePlanStartsWithPending(t *testing.T) {
	t.Parallel()
	n := newNode(t, "a", nil)
	rows, err := n.conn.Query(`EXPLAIN QUERY PLAN `+requeueQuery, n.dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(plan, "\n")
	if len(plan) == 0 || !strings.HasPrefix(plan[0], "SCAN p") && !strings.HasPrefix(plan[0], "SEARCH p ") {
		t.Errorf("the plan does not start with sync_pending:\n%s", all)
	}
	for _, table := range []string{"h", "m"} {
		if !strings.Contains(all, "SEARCH "+table+" USING ") {
			t.Errorf("sync_history %s is not searched with an index:\n%s", table, all)
		}
	}
}
