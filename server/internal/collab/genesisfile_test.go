package collab

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// padGenesis fills club.json, signed again, or its signature in dir with white space up to
// size bytes. Both stay valid but for their size.
func padGenesis(t *testing.T, dir, kitText, file string, size int) {
	t.Helper()
	kit, err := identity.ParseRecoveryKit(kitText)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Wipe()
	path := filepath.Join(dir, file)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, bytes.Repeat([]byte(" "), size-len(data))...)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if file == layout.Genesis {
		if err := os.WriteFile(filepath.Join(dir, layout.GenesisSig), wire.Sign(kit.Root.Sign, data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// The folder picker skips a club whose club.json or signature is too large, and an open
// club does not go on with it: unlike a missing one (§7), it is no club.json of this club.
func TestOversizedGenesisInFolder(t *testing.T) {
	for file, limit := range map[string]int{layout.Genesis: acl.MaxGenesisFile, layout.GenesisSig: acl.MaxSigFile} {
		t.Run(file, func(t *testing.T) {
			shared := t.TempDir()
			n := newNode(t)
			made, err := n.newClub(context.Background(), shared, "TSV", "Petra", "Laptop", "pw")
			if err != nil {
				t.Fatal(err)
			}
			check := func(want bool) {
				t.Helper()
				info, err := CheckFolder(made.Path)
				if err != nil || (info.Club != nil) != want {
					t.Errorf("club found: %v, %v", info.Club != nil, err)
				}
				info, err = CheckFolder(shared)
				if err != nil || (len(info.ClubsInside) == 1) != want {
					t.Errorf("%d clubs inside, %v", len(info.ClubsInside), err)
				}
				n.restart(t, "pw")
				if st := n.sync(t); st.StorageError == want || (st.LastError == "") != want {
					t.Errorf("storage error %v, last error %q", st.StorageError, st.LastError)
				}
			}
			padGenesis(t, made.Path, made.RecoveryKit, file, limit)
			check(true)
			padGenesis(t, made.Path, made.RecoveryKit, file, limit+1)
			check(false)
		})
	}
}
