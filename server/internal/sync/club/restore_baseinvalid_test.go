package club

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// A restore keeps the invalid segments found below a base (sync_base_invalid) from
// both databases, also by way of a database without a club that only remembers them.
func TestRestoreKeepsBaseInvalid(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	plain := backupOf(t, newNode(t, "p", transport.NewMemory()).conn)
	record := func(base string, seq int) {
		t.Helper()
		if _, err := a.conn.Exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq, acl_head) VALUES ('finance', ?, 'd', ?, ?)`, base, seq, "v of "+base); err != nil {
			t.Fatal(err)
		}
	}
	record("both", 2)
	record("only the backup", 3)
	backup := backupOf(t, a.conn)
	if _, err := a.conn.Exec(`DELETE FROM sync_base_invalid WHERE base_hash = 'only the backup'`); err != nil {
		t.Fatal(err)
	}
	record("both", 5)
	record("only the replaced one", 4)

	const list = `SELECT group_concat(base_hash || ' ' || seq, '; ') FROM (SELECT * FROM sync_base_invalid WHERE acl_head = 'v of ' || base_hash ORDER BY base_hash, seq)`
	const want = "both 2; both 5; only the backup 3; only the replaced one 4"
	restored, reason := restoreOver(t, a.conn, backup)
	if got := queryString(t, restored, list); reason != "" || got != want {
		t.Errorf("%q, %q, want %q", reason, got, want)
	}
	between, _ := restoreOver(t, a.conn, plain)
	restored, reason = restoreOver(t, between, backup)
	if got := queryString(t, restored, list); reason != "" || got != want {
		t.Errorf("remembered: %q, %q, want %q", reason, got, want)
	}
}
