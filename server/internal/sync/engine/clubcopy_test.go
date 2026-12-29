package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// Many tests start from the same few clubs. Creating one and letting its devices
// join takes a large part of the time of such a test, so each kind of club is
// created once, and every test gets its own copy: own folder, databases, key files
// and engines. The nodes of a copy are as after a restart of the app. Copies of one
// kind have the same club, devices and keys, but share nothing that can change.

// clubCopy is a club to copy: the files of its folder and its nodes.
type clubCopy struct {
	once  sync.Once
	files map[string][]byte
	nodes []nodeCopy // nil if the club could not be created
}

type nodeCopy struct {
	name, kit   string
	db, keyFile []byte
	deviceID    string
}

// clubCopies holds the *clubCopy of each kind of club.
var clubCopies sync.Map

// copiedClub returns the folder and the nodes of a new copy of the club that create
// makes. create runs only for the first test that needs a club of this kind, so it
// must depend on nothing but kind. Its nodes use no other folder than the returned
// one.
func copiedClub(t *testing.T, kind string, create func() (*transport.Memory, []*node)) (*transport.Memory, []*node) {
	t.Helper()
	v, _ := clubCopies.LoadOrStore(kind, &clubCopy{})
	c := v.(*clubCopy)
	c.once.Do(func() {
		mem, nodes := create()
		c.take(t, mem, nodes)
	})
	if c.nodes == nil {
		t.Fatalf("the club %q could not be created: see the first test that needed it", kind)
	}
	mem := transport.NewMemory()
	for path, raw := range c.files {
		mem.Put(path, raw)
	}
	var nodes []*node
	for _, nc := range c.nodes {
		nodes = append(nodes, nc.open(t, mem))
	}
	return mem, nodes
}

// take reads what is copied and closes the nodes.
func (c *clubCopy) take(t *testing.T, mem *transport.Memory, nodes []*node) {
	t.Helper()
	files, err := mem.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	c.files = map[string][]byte{}
	for _, f := range files {
		if c.files[f.Path], err = mem.Get(ctx, f.Path); err != nil {
			t.Fatal(err)
		}
	}
	var copies []nodeCopy
	for _, n := range nodes {
		raw, err := closeAndRead(n.conn, dbPath(n.dir))
		if err != nil {
			t.Fatal(err)
		}
		key, err := os.ReadFile(keyStore(n.dir, n.name).Path(n.dev.ID))
		if err != nil {
			t.Fatal(err)
		}
		copies = append(copies, nodeCopy{name: n.name, kit: n.kit, db: raw, keyFile: key, deviceID: n.dev.ID})
	}
	c.nodes = copies
}

// closeAndRead closes the only connection to the database at path, which writes the
// WAL into the file, and returns the file.
func closeAndRead(conn *sql.DB, path string) ([]byte, error) {
	if err := conn.Close(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the WAL of the closed database is left: %v", err)
	}
	return os.ReadFile(path)
}

// open starts a copy of the node with files of its own, as the app starts.
func (nc nodeCopy) open(t *testing.T, tr transport.Transport) *node {
	t.Helper()
	n := openNode(t, nc.name, tr, nc.db)
	n.kit = nc.kit
	ks := keyStore(n.dir, n.name)
	if err := os.MkdirAll(ks.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ks.Path(nc.deviceID), nc.keyFile, 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	if n.dev, err = identity.Load(ctx, n.conn, ks); err != nil {
		t.Fatal(err)
	}
	c, err := club.Open(ctx, n.conn, n.dev, tr)
	if err != nil {
		t.Fatal(err)
	}
	n.attach(c)
	return n
}
