package collab

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// The status repeats what the last sync said about the snapshots the areas rest on (ADR
// 0015, section 2), and nothing once the club is no longer open.
func TestStatusNamesIncompleteBases(t *testing.T) {
	ctx := context.Background()
	a := newNode(t)
	if _, err := a.newClub(ctx, t.TempDir(), "Club", "A", "PC", "secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.New(a.conn).CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Erika", LastName: "Muster"}); err != nil {
		t.Fatal(err)
	}
	if st := a.sync(t); len(st.Bases) != 0 {
		t.Fatalf("notices %+v before anything is missing", st.Bases)
	}
	if _, err := a.conn.Exec(`INSERT OR REPLACE INTO sync_snapshot_verdicts (hash, acl_head, scope, path, verdict, segments)
		SELECT b.hash, c.acl_hash, b.scope, b.snapshot, 'lacking', json_array(json_object('d', d.device_id, 's', 1, 'h', 'x'))
		FROM sync_scopes b, sync_club c, sync_device d WHERE b.scope = 'members.core'`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		st := a.sync(t)
		if len(st.Bases) != 1 || st.Bases[0].Scope != db.ScopeMembersCore || !st.Bases[0].Completed || st.Bases[0].MayLack || st.Bases[0].Author != st.DeviceID {
			t.Fatalf("notices %+v, last error %q", st.Bases, st.LastError)
		}
	}
	if st := a.status(t); len(st.Bases) != 1 {
		t.Errorf("notices %+v without a sync", st.Bases)
	}

	// Anybody who may write to the folder can block an upload for good. That must not keep
	// the notices from changing.
	var next uint64
	if err := a.conn.QueryRow(`SELECT MAX(seq) + 1 FROM sync_streams JOIN sync_device USING (device_id) WHERE scope = 'members.core'`).Scan(&next); err != nil {
		t.Fatal(err)
	}
	st := a.status(t)
	path := filepath.Join(st.StoragePath, filepath.FromSlash(layout.SegmentPath(st.DeviceID, db.ScopeMembersCore, next)))
	if err := os.WriteFile(path, []byte("another file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.New(a.conn).CreateMember(ctx, store.MemberInput{Number: 2, FirstName: "Max", LastName: "Muster"}); err != nil {
		t.Fatal(err)
	}
	a.svc.mu.Lock()
	a.svc.bases = nil
	a.svc.mu.Unlock()
	if st := a.sync(t); len(st.Bases) != 1 || st.LastError == "" {
		t.Errorf("with a blocked upload: notices %+v, last error %q", st.Bases, st.LastError)
	}
	a.svc.mu.Lock()
	a.svc.dropClubLocked()
	a.svc.mu.Unlock()
	if st := a.status(t); len(st.Bases) != 0 {
		t.Errorf("notices %+v of a club that was left", st.Bases)
	}
}
