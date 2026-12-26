package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// brokenStore is a store that fails to keep new keys.
type brokenStore struct {
	*PassphraseFileStore
	save error
	load func(ref string) (*KeyPair, error)
}

func (s brokenStore) Save(d *Device) (string, error) {
	if s.save != nil {
		return "", s.save
	}
	return s.PassphraseFileStore.Save(d)
}

func (s brokenStore) Load(ref string) (*KeyPair, error) {
	if s.load != nil {
		return s.load(ref)
	}
	return s.PassphraseFileStore.Load(ref)
}

// state returns the device row and the clocks.
func state(t *testing.T, conn *sql.DB) (out string) {
	t.Helper()
	var dev string
	if err := conn.QueryRow(`SELECT json_array(device_id, sign_key_ref, enc_key_ref, sign_pub, age_recipient, hlc) FROM sync_device`).Scan(&dev); err != nil {
		t.Fatal(err)
	}
	var clocks string
	if err := conn.QueryRow(`SELECT json_group_array(json_array(pk, hlc, device_id)) FROM sync_field_clock`).Scan(&clocks); err != nil {
		t.Fatal(err)
	}
	return dev + clocks
}

func TestReplace(t *testing.T) {
	ctx := context.Background()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ks := testStore(t)
	former, err := Replace(ctx, conn, ks)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_field_clock (tbl, pk, col, hlc, device_id) VALUES
		('members', 'a', 'first_name', '000000000001-0000', NULL),
		('members', 'b', 'first_name', '000000000002-0000', ?),
		('members', 'c', 'first_name', '000000000003-0000', 'otherdeviceaaaaaaaaaaaaaaa')`, former.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE sync_device SET hlc = 'ffff00000001-0000'`); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(ks.Dir, fileName(former.ID))
	keys, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	before := state(t, conn)
	refused := func(name string, ks KeyStore, want error) {
		t.Helper()
		if _, err := Replace(ctx, conn, ks); err == nil || (want != nil && !errors.Is(err, want)) {
			t.Errorf("%s: %v", name, err)
		}
		if got := state(t, conn); got != before {
			t.Errorf("%s: %s\nbefore: %s", name, got, before)
		}
	}
	full := errors.New("disk full")
	refused("not stored", brokenStore{PassphraseFileStore: ks, save: full}, full)
	refused("not readable", brokenStore{PassphraseFileStore: ks, load: func(string) (*KeyPair, error) { return nil, ErrNoKeys }}, ErrNoKeys)
	refused("other keys", brokenStore{PassphraseFileStore: ks, load: func(string) (*KeyPair, error) { return Generate() }}, nil)
	for _, sqlText := range []string{
		`CREATE TRIGGER stop_here BEFORE UPDATE ON sync_field_clock BEGIN SELECT RAISE(ABORT, 'stopped'); END`,
		`CREATE TRIGGER stop_here BEFORE UPDATE ON sync_device BEGIN SELECT RAISE(ABORT, 'stopped'); END`,
	} {
		if _, err := conn.Exec(sqlText); err != nil {
			t.Fatal(err)
		}
		refused("database", ks, nil)
		if _, err := conn.Exec(`DROP TRIGGER stop_here`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status)
		VALUES (1, 'c', 'TSV', 'x', 'x', x'00', x'00', 'joining')`); err != nil {
		t.Fatal(err)
	}
	refused("club", ks, ErrIdentityInUse)
	if _, err := conn.Exec(`DELETE FROM sync_club`); err != nil {
		t.Fatal(err)
	}

	d, err := Replace(ctx, conn, ks)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID == former.ID {
		t.Fatal("the same identity")
	}
	if got, err := Load(ctx, conn, ks); err != nil || got.ID != d.ID {
		t.Errorf("load: %v, %v", got, err)
	}
	ref := ks.Ref(d.ID)
	want := fmt.Sprintf(`["%s","%s","%s","%s","%s","ffff00000001-0000"]`, d.ID, ref, ref, d.SignPubB64(), d.AgeRecipient()) +
		fmt.Sprintf(`[["a","000000000001-0000","%s"],["b","000000000002-0000","%s"],["c","000000000003-0000","otherdeviceaaaaaaaaaaaaaaa"]]`, d.ID, d.ID)
	if got := state(t, conn); got != want {
		t.Errorf("state %s\nwant %s", got, want)
	}
	if now, err := os.ReadFile(file); err != nil || string(now) != string(keys) {
		t.Errorf("the former key file changed: %v", err)
	}
}
