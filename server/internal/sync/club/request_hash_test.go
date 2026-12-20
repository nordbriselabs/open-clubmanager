package club

import (
	"crypto/sha256"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

func storedRequestHash(t *testing.T, n *node) []byte {
	t.Helper()
	var h []byte
	if err := n.conn.QueryRow(`SELECT join_request_hash FROM sync_club WHERE id = 1`).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

// TestJoinStoresRequestHash checks that a joining device stores the SHA-256
// of the exact request bytes it wrote (ADR 0005, section 5, check 2), and
// that the device that created the club stores none.
func TestJoinStoresRequestHash(t *testing.T) {
	shared := t.TempDir()
	a := newNode(t, "a", folder(t, shared))
	b := newNode(t, "b", folder(t, shared))
	a.create("TSV Beispielstadt e.V.")
	if h := storedRequestHash(t, a); h != nil {
		t.Fatalf("creating device stores a request hash %x", h)
	}

	b.join(a.invite("board"))
	raw, err := b.tr.Get(ctx, layout.RequestPath(b.dev.ID))
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(raw)
	if got := storedRequestHash(t, b); string(got) != string(want[:]) {
		t.Fatalf("stored hash %x, want %x of the request file", got, want)
	}

	// The hash stays after the approval; the checkpoint is checked against
	// it once the device is in the ACL.
	if _, err := a.club.Approve(ctx, b.dev.ID); err != nil {
		t.Fatal(err)
	}
	b.refresh()
	if got := storedRequestHash(t, b); string(got) != string(want[:]) {
		t.Fatalf("hash after approval %x, want %x", got, want)
	}
}
