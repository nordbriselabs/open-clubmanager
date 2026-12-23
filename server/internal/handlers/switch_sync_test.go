package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// Tests of a switch to another database of the same club over the API (#582),
// with two board devices that sync through a real folder.

// boardDevice is an app with its own database, driven over HTTP.
type boardDevice struct {
	t      *testing.T
	api    *API
	h      http.Handler
	token  string
	dbPath string
}

func newBoardDevice(t *testing.T) *boardDevice {
	t.Helper()
	api, h := newSessionTestAPI(t)
	closeActiveDatabase(t, api)
	d := &boardDevice{t: t, api: api, h: h, dbPath: mainFile(t, api.conn)}
	api.cfg.DatabasePath = d.dbPath
	api.Collab().WorkFactor = 10
	d.login()
	return d
}

// mainFile returns the path of the file conn has open.
func mainFile(t *testing.T, conn *sql.DB) string {
	t.Helper()
	var path string
	if err := conn.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	return path
}

// login also unlocks the device keys, as after every start or switch.
func (d *boardDevice) login() { d.token = loginToken(d.t, d.h, "admin@example.org", "admin-password") }

func (d *boardDevice) call(method, path string, body any) (int, []byte) {
	d.t.Helper()
	raw := ""
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			d.t.Fatal(err)
		}
		raw = string(data)
	}
	rec := serve(d.h, method, "/api/v2/"+path, raw, d.token)
	return rec.Code, rec.Body.Bytes()
}

func (d *boardDevice) must(want int, method, path string, body any) []byte {
	d.t.Helper()
	code, out := d.call(method, path, body)
	if code != want {
		d.t.Fatalf("%s %s: %d %s, want %d", method, path, code, out, want)
	}
	return out
}

func (d *boardDevice) sync() {
	d.t.Helper()
	d.must(http.StatusOK, http.MethodPost, "collaboration/sync", nil)
}

func (d *boardDevice) member(number int, name string) {
	d.t.Helper()
	d.must(http.StatusCreated, http.MethodPost, "members", map[string]any{"number": number, "firstName": name, "lastName": "Test"})
}

// copyDatabase writes a copy of the open database next to it.
func (d *boardDevice) copyDatabase(name string) string {
	d.t.Helper()
	path := filepath.Join(filepath.Dir(d.dbPath), name)
	if _, err := activeConn(d.api).Exec(`VACUUM INTO ?`, path); err != nil {
		d.t.Fatal(err)
	}
	return path
}

func (d *boardDevice) switchTo(path string) {
	d.t.Helper()
	d.must(http.StatusOK, http.MethodPost, "settings/set-db-path", map[string]string{"dbPath": path})
	d.login()
}

func (d *boardDevice) count(query string, args ...any) int {
	d.t.Helper()
	return countIn(d.t, activeConn(d.api), query, args...)
}

func (d *boardDevice) deviceID() string {
	d.t.Helper()
	var id string
	if err := activeConn(d.api).QueryRow(`SELECT device_id FROM sync_device`).Scan(&id); err != nil {
		d.t.Fatal(err)
	}
	return id
}

// countIn returns the number a query yields.
func countIn(t *testing.T, conn *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// boardPair is a club of two board devices in sync.
type boardPair struct {
	admin, other *boardDevice
	folder, kit  string
}

func newBoardPair(t *testing.T) *boardPair {
	t.Helper()
	p := &boardPair{admin: newBoardDevice(t), other: newBoardDevice(t)}
	shared := t.TempDir()
	var created openapi.CreateClubResponse
	if err := json.Unmarshal(p.admin.must(http.StatusCreated, http.MethodPost, "collaboration/club", map[string]any{"folder": shared,
		"clubName": "TSV", "person": "Petra", "deviceName": "Laptop", "password": "admin-password"}), &created); err != nil {
		t.Fatal(err)
	}
	p.folder, p.kit = created.Path, created.RecoveryKit
	p.other.must(http.StatusOK, http.MethodPost, "collaboration/recover", map[string]any{"folder": shared, "recoveryKit": p.kit,
		"person": "Max", "deviceName": "PC", "password": "admin-password"})
	p.sync()
	return p
}

func (p *boardPair) sync() {
	p.admin.t.Helper()
	for range 2 {
		p.admin.sync()
		p.other.sync()
	}
}

// After a switch to an older copy, the positions of the other device are old.
// Removing it there without asking would discard its newer changes for all.
func TestRevokeAsksAfterSwitchToOlderCopy(t *testing.T) {
	p := newBoardPair(t)
	older := p.admin.copyDatabase("older.db")
	p.other.member(1, "Anna")
	p.sync()
	target := "collaboration/devices/" + p.other.deviceID() + "/revoke"

	p.admin.switchTo(older)
	if n := p.admin.count(`SELECT COUNT(*) FROM members`); n != 0 {
		t.Fatalf("%d members in the older copy", n)
	}
	code, out := p.admin.call(http.MethodPost, target, map[string]any{})
	var refused openapi.ErrorResponse
	if err := json.Unmarshal(out, &refused); code != http.StatusConflict || err != nil || refused.Code == nil || *refused.Code != "REVOKE_LOSES_CHANGES" ||
		refused.UnknownScopes == nil || len(*refused.UnknownScopes) != len(dbpkg.Scopes) {
		t.Errorf("removal right after the switch: %d %s, want 409 with every area", code, out)
	}

	// The same with the recovery kit.
	ctx := context.Background()
	tr, err := transport.OpenLocalFolder(p.folder)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	conn := activeConn(p.admin.api)
	dev, err := identity.Load(ctx, conn, &identity.PassphraseFileStore{Dir: filepath.Join(filepath.Dir(p.admin.dbPath), "keys"),
		Passphrase: "admin-password", WorkFactor: 10})
	if err != nil {
		t.Fatal(err)
	}
	c, err := club.Open(ctx, conn, dev, tr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RevokeWithRoot(ctx, p.kit, p.other.deviceID(), nil); !errors.Is(err, club.ErrRevokeLosesChanges) {
		t.Errorf("removal with the kit right after the switch: %v", err)
	}
	if t.Failed() {
		return
	}

	// A complete sync brings the changes and lifts the warning.
	p.admin.sync()
	if n := p.admin.count(`SELECT COUNT(*) FROM members`); n != 1 {
		t.Errorf("%d members after the sync, want 1", n)
	}
	p.admin.must(http.StatusNoContent, http.MethodPost, target, map[string]any{})
}

// After a switch to an older copy, the device goes on behind its last own
// segment instead of using a sequence number again (§11.3).
func TestOwnStreamContinuesAfterSwitchToOlderCopy(t *testing.T) {
	p := newBoardPair(t)
	p.admin.member(1, "Anna")
	p.sync()
	older := p.admin.copyDatabase("older.db")
	p.admin.member(2, "Bert")
	p.sync()
	const ownSeq = `SELECT COALESCE(MAX(seq), 0) FROM sync_streams WHERE scope = 'members.core' AND device_id = ?`
	id := p.admin.deviceID()
	before := p.admin.count(ownSeq, id)

	p.admin.switchTo(older)
	if got := p.admin.count(ownSeq, id); got != before {
		t.Errorf("own seq after the switch %d, want %d: the next change gets a used number", got, before)
	}
	p.admin.member(3, "Cleo")
	p.sync()
	if got := p.admin.count(ownSeq, id); got != before+1 {
		t.Errorf("own seq after the next change %d, want %d", got, before+1)
	}
	if n := p.other.count(`SELECT COUNT(*) FROM members WHERE number = 3`); n != 1 {
		t.Error("the change made after the switch did not reach the other device")
	}
	if n := p.other.count(`SELECT COUNT(*) FROM sync_streams WHERE status <> 'ok'`); n != 0 {
		t.Errorf("%d streams stopped on the other device", n)
	}
}
