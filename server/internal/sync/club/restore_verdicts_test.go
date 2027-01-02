package club

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// A restore keeps what either database found out about snapshots (sync_snapshot_verdicts),
// also by way of a database without a club that only remembers it. If they say different
// things about the same snapshot and access list, the one that found more stands.
func TestRestoreKeepsSnapshotVerdicts(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	plain := backupOf(t, newNode(t, "p", transport.NewMemory()).conn)
	const seg1, seg2 = `{"d":"x","s":1,"h":"1"}`, `{"d":"x","s":2,"h":"2"}`
	record := func(hash, head, verdict string, gap int, segments string) {
		t.Helper()
		if _, err := a.conn.Exec(`INSERT INTO sync_snapshot_verdicts (hash, acl_head, scope, path, verdict, gap, segments) VALUES (?, ?, 'finance', 'p', ?, ?, ?)`,
			hash, head, verdict, gap, segments); err != nil {
			t.Fatal(err)
		}
	}
	record("a backup", "v1", "complete", 0, "[]")
	record("b both", "v1", "complete", 0, "[]")
	record("c replaced lacks", "v1", "complete", 0, "[]")
	record("d backup lacks", "v1", "lacking", 0, "["+seg1+"]")
	record("e gaps", "v1", "lacking", 1, "["+seg1+"]")
	record("f gap closed", "v1", "lacking", 1, "["+seg1+"]")
	record("g gap in the replaced one", "v1", "lacking", 0, "["+seg1+","+seg2+"]")
	backup := backupOf(t, a.conn)
	if _, err := a.conn.Exec(`DELETE FROM sync_snapshot_verdicts`); err != nil {
		t.Fatal(err)
	}
	record("b both", "v1", "complete", 0, "[]")
	record("b both", "v2", "complete", 0, "[]")
	record("c replaced lacks", "v1", "lacking", 0, "["+seg2+"]")
	record("d backup lacks", "v1", "complete", 0, "[]")
	record("e gaps", "v1", "lacking", 1, "["+seg2+"]")
	record("f gap closed", "v1", "lacking", 0, "["+seg1+","+seg2+"]")
	record("g gap in the replaced one", "v1", "lacking", 1, "["+seg2+"]")

	const list = `SELECT group_concat(hash || ' ' || acl_head || ' ' || verdict || ' ' || gap || ' ' || segments, '; ') FROM (SELECT * FROM sync_snapshot_verdicts ORDER BY hash, acl_head)`
	const want = "a backup v1 complete 0 []; b both v1 complete 0 []; b both v2 complete 0 []; " +
		"c replaced lacks v1 lacking 0 [" + seg2 + "]; d backup lacks v1 lacking 0 [" + seg1 + "]; " +
		"e gaps v1 lacking 1 [" + seg1 + "," + seg2 + "]; f gap closed v1 lacking 0 [" + seg1 + "," + seg2 + "]; " +
		"g gap in the replaced one v1 lacking 0 [" + seg1 + "," + seg2 + "]"
	restored, reason := restoreOver(t, a.conn, backup)
	if got := queryString(t, restored, list); reason != "" || got != want {
		t.Errorf("%q,\n%q, want\n%q", reason, got, want)
	}
	between, _ := restoreOver(t, a.conn, plain)
	restored, reason = restoreOver(t, between, backup)
	if got := queryString(t, restored, list); reason != "" || got != want {
		t.Errorf("remembered: %q,\n%q, want\n%q", reason, got, want)
	}
}
