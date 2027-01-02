package club

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// unreadFolder cannot read some files and folders.
type unreadFolder struct {
	transport.Transport
	get  string // a file
	list string // a folder
}

var errRead = errors.New("input/output error")

func (f unreadFolder) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == f.get {
		return nil, errRead
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

func (f unreadFolder) List(ctx context.Context, prefix string) ([]transport.FileInfo, error) {
	if f.list != "" && (strings.HasPrefix(f.list, prefix) || strings.HasPrefix(prefix, f.list)) {
		return nil, errRead
	}
	return f.Transport.List(ctx, prefix)
}

// Files of another device count also if a part of the folder cannot be read. Only
// without any, the person may decide.
func TestCheckUnfinishedWithReadErrors(t *testing.T) {
	const other = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	foreign := map[string]string{
		"request":     layout.RequestPath(other),
		"access list": layout.ACLPath(2, [32]byte{1}),
		"key":         layout.KeyPath(db.ScopeFinance, 1, other),
		"segment":     layout.SegmentPath(other, db.ScopeFinance, 1),
		"snapshot":    layout.SnapshotPath(db.ScopeFinance, 1, "0123456789ab-0000", other),
	}
	for name, broken := range map[string]unreadFolder{
		"club.json":     {get: layout.Genesis},
		"signature":     {get: layout.GenesisSig},
		"invites":       {list: layout.InvitesDir},
		"one key scope": {list: layout.KeysDir + string(db.ScopeAdmin) + "/"},
		"both":          {get: layout.Genesis, list: layout.InvitesDir},
	} {
		t.Run(name, func(t *testing.T) {
			tr := transport.NewMemory()
			n := newNode(t, "a", tr)
			kit := n.create("TSV")
			defer kit.Wipe()
			broken.Transport = tr
			if err := CheckUnfinished(ctx, n.conn, broken); !errors.Is(err, ErrUnfinishedUnchecked) || !errors.Is(err, errRead) {
				t.Errorf("nothing foreign: %v", err)
			}
			for what, path := range foreign {
				if err := tr.Create(ctx, path, []byte("x")); err != nil {
					t.Fatal(err)
				}
				if err := CheckUnfinished(ctx, n.conn, broken); !errors.Is(err, ErrUnfinishedClubInUse) {
					t.Errorf("%s: %v", what, err)
				}
				if err := tr.Delete(ctx, path); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// Only a club this device created and never used counts as an interrupted
// creation. One sign that it was used, or that this cannot be told, is enough
// for UndoCreate to leave it alone.
func TestCreationPending(t *testing.T) {
	const device = `(SELECT device_id FROM sync_device)`
	for _, tc := range []struct {
		name string
		more string
		want bool
	}{
		{"after everything but the location", ``, true},
		{"before the refresh", `UPDATE sync_club SET status = 'joining', acl_version = 0, acl_hash = NULL; DELETE FROM sync_acl; DELETE FROM sync_keys`, true},
		{"from before the folder was noted", `DELETE FROM sync_unfinished_clubs`, true},
		{"with local changes", `INSERT INTO sync_outbox (scope, hlc, op) VALUES ('finance', 'x', '{}')`, true},
		{"member", `UPDATE sync_club SET transport = '{"kind":"folder","path":"/gone"}'`, false},
		{"unreadable location", `UPDATE sync_club SET transport = ''`, false},
		{"revoked", `UPDATE sync_club SET status = 'revoked'`, false},
		{"join", `UPDATE sync_club SET join_invite_id = 'x'`, false},
		{"checkpoint", `UPDATE sync_club SET checkpoint_required = 1`, false},
		{"recovery", `DELETE FROM sync_scopes`, false},
		{"blocked after a restore", `UPDATE sync_club SET restore_blocked = 'unverified'`, false},
		{"further access list", `UPDATE sync_club SET acl_version = 2`, false},
		{"further access list stored", `INSERT INTO sync_acl (version, hash, body, sig) VALUES (2, 'x', x'', x'')`, false},
		{"branch", `INSERT INTO sync_acl_branches (hash, version, body, sig, seen_at) VALUES ('x', 1, x'', x'', 'x')`, false},
		{"own changes sent", `INSERT INTO sync_streams (device_id, scope, seq) VALUES (` + device + `, 'finance', 1)`, false},
		{"without an identity", `UPDATE sync_device SET device_id = NULL`, false},
		{"invite", `INSERT INTO sync_invites (invite_id, secret, role, created_at, expires_at) VALUES ('x', x'', 'board', 'x', 'x')`, false},
		{"snapshot of another device", `UPDATE sync_scopes SET snapshot = 'snapshots/finance/1/0-other.snap' WHERE scope = 'finance'`, false},
		{"snapshot of a later epoch", `UPDATE sync_scopes SET snapshot = 'snapshots/finance/2/0-' || ` + device + ` || '.snap' WHERE scope = 'finance'`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newNode(t, "a", transport.NewMemory())
			kit := n.create("TSV")
			defer kit.Wipe()
			if tc.more != "" {
				if _, err := n.conn.Exec(tc.more); err != nil {
					t.Fatal(err)
				}
			}
			got, err := CreationPending(ctx, n.conn)
			if err != nil || got != tc.want {
				t.Fatalf("pending %v, %v", got, err)
			}
			err = UndoCreate(ctx, n.conn)
			if tc.want && err != nil || !tc.want && !errors.Is(err, ErrAlreadyInClub) {
				t.Errorf("undo: %v", err)
			}
			if clubs := queryInt(t, n.conn, `SELECT COUNT(*) FROM sync_club`); (clubs == 0) != tc.want {
				t.Errorf("%d clubs", clubs)
			}
			if tc.want && queryInt(t, n.conn, `SELECT COUNT(*) FROM sync_unfinished_clubs`) != 1 {
				t.Error("the club was not noted")
			}
		})
	}
}

// A backup from before the club was confirmed does not take the confirmation back.
func TestRestoreKeepsConfirmation(t *testing.T) {
	const location = `{"kind":"folder","path":"/club"}`
	n := newNode(t, "a", transport.NewMemory())
	kit := n.create("TSV")
	defer kit.Wipe()
	path := backupOf(t, n.conn)
	pending := func(cur bool) bool {
		t.Helper()
		restored, reason := restoreOver(t, n.conn, path)
		got, err := CreationPending(ctx, restored)
		if err != nil || reason != "" {
			t.Fatalf("%v, blocked %q", err, reason)
		}
		if cur && queryString(t, restored, `SELECT transport FROM sync_club`) != location {
			t.Error("the storage location is not taken over")
		}
		return got
	}
	if !pending(false) {
		t.Error("confirmed by a restore")
	}
	if err := ConfirmCreate(ctx, n.conn, kit.ClubID, location); err != nil {
		t.Fatal(err)
	}
	if pending(true) {
		t.Error("the confirmation is gone")
	}
	setOwnStream(t, n.conn, n.dev.ID, db.ScopeFinance, 1, "x")
	if pending(true) {
		t.Error("the confirmation is gone after a change")
	}
}

// The same if a database without a club was in use in between, as far as the
// remembered marks show that the club was in use.
func TestRestoreKeepsConfirmationOverRemembered(t *testing.T) {
	for _, used := range []bool{true, false} {
		n := newNode(t, "a", transport.NewMemory())
		local := backupOf(t, n.conn)
		kit := n.create("TSV")
		defer kit.Wipe()
		// CreateIn notes the folder.
		if _, err := n.conn.Exec(`UPDATE sync_unfinished_clubs SET folder = '/club "1"'`); err != nil {
			t.Fatal(err)
		}
		location := FolderLocation(`/club "1"`)
		unconfirmed := backupOf(t, n.conn)
		if err := ConfirmCreate(ctx, n.conn, kit.ClubID, location); err != nil {
			t.Fatal(err)
		}
		if used {
			setOwnStream(t, n.conn, n.dev.ID, db.ScopeFinance, 1, "x")
		}
		plain, reason := restoreOver(t, n.conn, local)
		if reason != "" {
			t.Fatal(reason)
		}
		back, reason := restoreOver(t, plain, unconfirmed)
		if reason != "" {
			t.Fatal(reason)
		}
		pending, err := CreationPending(ctx, back)
		if err != nil || pending == used {
			t.Errorf("used %v: pending %v, %v", used, pending, err)
		}
		got, notes := queryString(t, back, `SELECT transport FROM sync_club`), queryInt(t, back, `SELECT COUNT(*) FROM sync_unfinished_clubs`)
		if used && (got != location || notes != 0) || !used && (got != "{}" || notes != 1) {
			t.Errorf("used %v: location %s, %d notes", used, got, notes)
		}
	}
}
