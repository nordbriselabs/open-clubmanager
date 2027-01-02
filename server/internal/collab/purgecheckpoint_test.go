package collab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// After a sync that may have applied a received purge the WAL is
// checkpointed (ADR 0004 section 2.2); a sync that applied nothing is not.
func TestMayHaveAppliedPurges(t *testing.T) {
	for _, tc := range []struct {
		name string
		rep  *engine.Report
		err  error
		want bool
	}{
		{"nothing applied", &engine.Report{Written: 2, Uploaded: 2}, nil, false},
		{"no report", nil, nil, false},
		{"segments applied", &engine.Report{Applied: 1}, nil, true},
		{"missed segments applied", &engine.Report{Filled: 1}, nil, true},
		{"snapshot loaded", &engine.Report{Loaded: []db.Scope{db.ScopeMembersCore}}, nil, true},
		{"scope rebuilt", &engine.Report{Rebuilt: []db.Scope{db.ScopeMembersCore}}, nil, true},
		{"failed after applying", nil, errors.New("engine: pull: disk full"), true},
		{"blocked", nil, fmt.Errorf("sync: %w", club.ErrSyncBlocked), false},
	} {
		if got := mayHaveAppliedPurges(tc.rep, tc.err); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// lackingClub is a club in which admin device a can lack a member that another device
// wrote, below its position (ADR 0015, section 6).
type lackingClub struct {
	t      *testing.T
	a      *node
	author string // the device that wrote the member
	member string
	joins  string // the device that asks to join, and its safety code
	safety string
}

func newLackingClub(t *testing.T) *lackingClub {
	t.Helper()
	ctx := context.Background()
	shared := t.TempDir()
	a, b, c := newNode(t), newNode(t), newNode(t)
	if _, err := a.newClub(ctx, shared, "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}
	join := func(n *node, role string) (safety string) {
		t.Helper()
		inv, err := a.svc.CreateInvite(ctx, role, "Max")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := n.svc.Join(ctx, shared, inv.Code, "Max", "PC", "pw-n", false); err != nil {
			t.Fatal(err)
		}
		return exchange(t, a, n)
	}
	safety := join(b, acl.RoleBoard)
	b.confirm(t, a.approve(t, b.svc.dev.ID, safety))
	m, err := store.New(b.conn).CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Erika", LastName: "Muster"})
	if err != nil {
		t.Fatal(err)
	}
	b.sync(t)
	safety = join(c, acl.RoleCoach)
	l := &lackingClub{t: t, a: a, author: b.svc.dev.ID, member: m.ID, joins: c.svc.dev.ID, safety: safety}
	if !l.filled() {
		t.Fatal("the member has not arrived")
	}
	l.lose()
	return l
}

func (l *lackingClub) exec(q string, args ...any) {
	l.t.Helper()
	if _, err := l.a.conn.Exec(q, args...); err != nil {
		l.t.Fatalf("%s: %v", q, err)
	}
}

// lose puts a into the state of a device that started from a snapshot without the member.
func (l *lackingClub) lose() {
	l.t.Helper()
	l.exec(`DELETE FROM sync_history WHERE device_id = ?`, l.author)
	l.exec(`DELETE FROM sync_field_clock WHERE tbl = 'members' AND pk LIKE '%' || ? || '%'`, l.member)
	l.exec(`DELETE FROM members WHERE id = ?`, l.member)
	l.exec(`UPDATE sync_scopes SET filled_acl = ''`)
}

// filled reports whether a has the member.
func (l *lackingClub) filled() bool {
	l.t.Helper()
	var n int
	if err := l.a.conn.QueryRow(`SELECT COUNT(*) FROM members WHERE id = ?`, l.member).Scan(&n); err != nil {
		l.t.Fatal(err)
	}
	return n == 1
}

// erase leaves a deleted value in the WAL of a and returns a check whether it is still
// there.
func (l *lackingClub) erase() (held func() bool) {
	l.t.Helper()
	const value = "erased-7f3a9c"
	l.exec(`INSERT INTO roles (id, name) VALUES ('erased', ?)`, value)
	l.exec(`DELETE FROM roles WHERE id = 'erased'`)
	held = func() bool {
		l.t.Helper()
		raw, err := os.ReadFile(l.a.path + "-wal")
		if err != nil {
			l.t.Fatal(err)
		}
		return bytes.Contains(raw, []byte(value))
	}
	if !held() {
		l.t.Fatal("the value is not in the WAL")
	}
	return held
}

// An approval may take missed changes, and a purge among them (ADR 0015, section 6), so the
// WAL is checkpointed after it as after a sync, also if the approval fails later on.
func TestCheckpointAfterFillInApproval(t *testing.T) {
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprintf("fails %v", fails), func(t *testing.T) {
			l := newLackingClub(t)
			if fails {
				l.exec(`CREATE TRIGGER fails BEFORE INSERT ON sync_own_snapshots BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
			}
			held := l.erase()
			if err := l.a.svc.Approve(context.Background(), l.joins, l.safety); (err != nil) != fails {
				t.Fatalf("approve: %v", err)
			}
			if !l.filled() {
				t.Fatal("nothing was taken")
			}
			if held() {
				t.Error("the erased value is still in the WAL")
			}
		})
	}
}

// lateFile hides the file at path until arrived reports true.
type lateFile struct {
	transport.Transport
	path    string
	arrived func() bool
}

func (l *lateFile) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == l.path && !l.arrived() {
		return nil, transport.ErrNotExist
	}
	return l.Transport.GetLimited(ctx, path, limit)
}

// A sync that finishes an approval does the same: the missed segment may arrive only after
// its exchange of data.
func TestCheckpointAfterFillInResumedApproval(t *testing.T) {
	l := newLackingClub(t)
	l.exec(`CREATE TRIGGER fails BEFORE UPDATE ON sync_issued_checkpoints BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	if ap, err := l.a.svc.approve(context.Background(), l.joins, l.safety); ap == nil || err == nil {
		t.Fatalf("approve: %+v, %v", ap, err)
	}
	l.exec(`DROP TRIGGER fails`)
	l.lose()
	missed := false
	eng := l.a.svc.engine
	eng.Tr = &lateFile{Transport: eng.Tr, path: layout.SegmentPath(l.author, db.ScopeMembersCore, 1), arrived: func() bool {
		var gap bool
		if err := l.a.conn.QueryRow(`SELECT fill_gap AND filled_acl != '' FROM sync_scopes WHERE scope = ?`, db.ScopeMembersCore).Scan(&gap); err != nil {
			t.Error(err)
		}
		missed = missed || gap
		return gap
	}}
	held := l.erase()
	if st := l.a.sync(t); st.LastError != "" {
		t.Fatalf("sync: %s", st.LastError)
	}
	if !missed || !l.filled() {
		t.Fatalf("missed by the exchange: %v, taken: %v", missed, l.filled())
	}
	if held() {
		t.Error("the erased value is still in the WAL")
	}
}
