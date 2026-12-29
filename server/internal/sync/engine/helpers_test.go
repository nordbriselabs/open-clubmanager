package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club/clubtest"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

var ctx = context.Background()

// node is one installation: its own database, device keys and engine.
type node struct {
	t     *testing.T
	name  string
	dir   string // holds the database and the key file it started with
	conn  *sql.DB
	dev   *identity.Device
	tr    transport.Transport
	club  *club.Club
	eng   *Engine
	store *store.Store
	kit   string // text of the recovery kit after create
}

// changesPackageState marks a test that changes a variable of the package. The
// slowest tests run in parallel (t.Parallel), each with its own folder,
// databases and engines; such a test must not, so that it runs alone, before
// them. It panics if the test, or one it is part of, is a parallel one:
// t.Setenv refuses that. The environment variable has no other use.
func changesPackageState(t *testing.T) {
	t.Helper()
	t.Setenv("ENGINE_TEST_CHANGES_PACKAGE_STATE", "1")
}

// migratedDB is the file of a new database that db.Open created and migrated,
// before anything was written to it. Running all migrations takes a large part
// of the time of a test, so it happens once, and every node gets its own copy.
var migratedDB = sync.OnceValues(func() (raw []byte, err error) {
	dir, err := os.MkdirTemp("", "engine-test")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	conn, err := db.Open(ctx, dbPath(dir))
	if err != nil {
		return nil, err
	}
	return closeAndRead(conn, dbPath(dir))
})

func dbPath(dir string) string { return filepath.Join(dir, "club.db") }

func keyStore(dir, name string) *identity.PassphraseFileStore {
	return &identity.PassphraseFileStore{Dir: filepath.Join(dir, "keys"), Passphrase: "pw-" + name, WorkFactor: 10}
}

func newNode(t *testing.T, name string, tr transport.Transport) *node {
	t.Helper()
	raw, err := migratedDB()
	if err != nil {
		t.Fatal(err)
	}
	n := openNode(t, name, tr, raw)
	if n.dev, err = identity.Replace(ctx, n.conn, keyStore(n.dir, name)); err != nil {
		t.Fatal(err)
	}
	return n
}

// openNode returns a node with the database raw in a folder of its own. It has no
// device identity yet.
func openNode(t *testing.T, name string, tr transport.Transport, raw []byte) *node {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(dbPath(dir), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, dbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &node{t: t, name: name, dir: dir, conn: conn, tr: tr, store: store.New(conn)}
}

func folder(t *testing.T, dir string) transport.Transport {
	t.Helper()
	lf, err := transport.OpenLocalFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lf.Close() })
	return lf
}

func (n *node) attach(c *club.Club) {
	n.club = c
	n.eng = New(n.conn, c, n.tr)
}

func (n *node) create() {
	n.t.Helper()
	c, kit, err := club.Create(ctx, n.conn, n.dev, n.tr, "TSV Test", "Person "+n.name, "Laptop")
	if err != nil {
		n.t.Fatal(err)
	}
	n.kit = kit.Text()
	kit.Wipe()
	n.attach(c)
}

// admit invites, joins and approves m into n's club with role.
func (n *node) admit(m *node, role string) {
	n.t.Helper()
	inv, err := n.club.CreateInvite(ctx, role, "", 0)
	if err != nil {
		n.t.Fatal(err)
	}
	c, err := club.Join(ctx, m.conn, m.dev, m.tr, inv.Code, "Person "+m.name, "Laptop")
	if err != nil {
		n.t.Fatalf("%s join: %v", m.name, err)
	}
	m.attach(c)
	// Safety code exchange (ADR 0006): the admin pins and challenges, the new
	// device fixes the challenge and reveals, the admin verifies the reveal.
	safety, err := clubtest.Exchange(ctx, n.club, c)
	if err != nil {
		n.t.Fatalf("%s exchange: %v", m.name, err)
	}
	code, err := clubtest.Approve(ctx, n.club, n.tr, m.dev.ID, safety)
	if err != nil {
		n.t.Fatalf("approve %s: %v", m.name, err)
	}
	if _, err := clubtest.Complete(ctx, m.club, code); err != nil {
		n.t.Fatalf("%s checkpoint: %v", m.name, err)
	}
	if m.club.Status() != club.StatusMember {
		n.t.Fatalf("%s is %s after approval", m.name, m.club.Status())
	}
}

// lowerRole changes a role as earlier app versions did also when the device
// lost rw (clubtest.LowerRole); Club.ChangeRole refuses that (§17.3).
func (n *node) lowerRole(device *node, role string) *acl.Version {
	n.t.Helper()
	v, err := clubtest.LowerRole(ctx, n.club, n.tr, device.dev.ID, role)
	if err != nil {
		n.t.Fatalf("%s: role %s for %s: %v", n.name, role, device.name, err)
	}
	return v
}

func (n *node) refresh() {
	n.t.Helper()
	if _, err := n.club.Refresh(ctx); err != nil {
		n.t.Fatalf("%s refresh: %v", n.name, err)
	}
}

// sync refreshes the ACL and runs the engine, failing on errors.
func (n *node) sync() *Report {
	n.t.Helper()
	n.refresh()
	rep, err := n.eng.Sync(ctx)
	if err != nil {
		n.t.Fatalf("%s sync: %v", n.name, err)
	}
	if rep.UploadErr != nil {
		n.t.Fatalf("%s upload: %v", n.name, rep.UploadErr)
	}
	return rep
}

// syncAll syncs every node twice, so that everything written in the first
// round reaches everyone in the second.
func syncAll(nodes ...*node) {
	for range 2 {
		for _, n := range nodes {
			n.sync()
		}
	}
}

func (n *node) member(number int, first, last string) store.Member {
	n.t.Helper()
	m, err := n.store.CreateMember(ctx, store.MemberInput{Number: number, FirstName: first, LastName: last})
	if err != nil {
		n.t.Fatalf("%s create member: %v", n.name, err)
	}
	return m
}

func (n *node) exec(q string, args ...any) {
	n.t.Helper()
	if _, err := n.conn.Exec(q, args...); err != nil {
		n.t.Fatalf("%s: %s: %v", n.name, q, err)
	}
}

func (n *node) count(q string, args ...any) int {
	n.t.Helper()
	var c int
	if err := n.conn.QueryRow(q, args...).Scan(&c); err != nil {
		n.t.Fatalf("%s: %s: %v", n.name, q, err)
	}
	return c
}

// dump returns the replicated state of the given scopes: all rows (with
// updated_at, which every device derives the same way), field clocks and
// conflicts.
func (n *node) dump(scopes ...db.Scope) string {
	n.t.Helper()
	if len(scopes) == 0 {
		scopes = db.Scopes
	}
	var b strings.Builder
	for _, t := range db.SyncedTables {
		in := false
		for _, s := range scopes {
			in = in || t.Scope == s
		}
		if !in {
			continue
		}
		fmt.Fprintf(&b, "== %s\n", t.Name)
		b.WriteString(n.rows(`SELECT * FROM ` + t.Name + ` ORDER BY ` + strings.Join(t.PK, ", ")))
		fmt.Fprintf(&b, "-- clocks\n")
		b.WriteString(n.rows(`SELECT pk, col, clock_epoch, hlc, device_id FROM sync_field_clock WHERE tbl = ? ORDER BY pk, col`, t.Name))
		fmt.Fprintf(&b, "-- conflicts\n")
		b.WriteString(n.rows(`SELECT pk, col, value, kept_pk FROM sync_conflicts WHERE tbl = ? ORDER BY pk, col`, t.Name))
	}
	return b.String()
}

func (n *node) rows(q string, args ...any) string {
	n.t.Helper()
	rows, err := n.conn.Query(q, args...)
	if err != nil {
		n.t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var b strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			n.t.Fatal(err)
		}
		for i, v := range vals {
			if bs, ok := v.([]byte); ok {
				v = string(bs)
			}
			fmt.Fprintf(&b, "%s=%v ", cols[i], v)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// converged fails unless all nodes hold the same state of the scopes.
func converged(t *testing.T, scopes []db.Scope, nodes ...*node) {
	t.Helper()
	want := nodes[0].dump(scopes...)
	for _, n := range nodes[1:] {
		if got := n.dump(scopes...); got != want {
			t.Fatalf("%s and %s differ:\n--- %s\n%s\n--- %s\n%s", nodes[0].name, n.name, nodes[0].name, want, n.name, got)
		}
	}
}

// stream returns the status and seq of a stream on n.
func (n *node) stream(device string, s db.Scope) (string, int) {
	n.t.Helper()
	var st string
	var seq int
	err := n.conn.QueryRow(`SELECT status, seq FROM sync_streams WHERE device_id = ? AND scope = ?`, device, s).Scan(&st, &seq)
	if err == sql.ErrNoRows {
		return "", 0
	}
	if err != nil {
		n.t.Fatal(err)
	}
	return st, seq
}

// setHLC moves a node's persisted clock, e.g. to force equal timestamps.
func (n *node) setHLC(ms int64, counter uint16) {
	n.exec(`UPDATE sync_device SET hlc = ? WHERE id = 1`, fmt.Sprintf("%012x-%04x", ms, counter))
}

func futureMS(d time.Duration) int64 { return time.Now().Add(d).UnixMilli() }
