package club

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// genesisReads fails the test when club.json or its signature is read without a limit.
type genesisReads struct {
	*transport.Memory
	t *testing.T
}

func (r genesisReads) Get(ctx context.Context, path string) ([]byte, error) {
	if path == layout.Genesis || path == layout.GenesisSig {
		r.t.Errorf("%s read without a limit", path)
	}
	return r.Memory.Get(ctx, path)
}

// padGenesis fills club.json, signed again, or its signature with white space up to size
// bytes. Both stay valid but for their size.
func padGenesis(t *testing.T, tr *transport.Memory, kit *identity.RecoveryKit, file string, size int) {
	t.Helper()
	data, err := tr.Get(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.TrimRight(data, " ")
	data = append(data, bytes.Repeat([]byte(" "), size-len(data))...)
	tr.Put(file, data)
	if file == layout.Genesis {
		tr.Put(layout.GenesisSig, wire.Sign(kit.Root.Sign, data))
	}
}

// A club.json or signature that is too large counts as an invalid club.json, neither as a
// missing one nor as a folder that cannot be read, wherever the club is read. One of the
// largest size is fine.
func TestOversizedGenesis(t *testing.T) {
	for file, limit := range map[string]int{layout.Genesis: acl.MaxGenesisFile, layout.GenesisSig: acl.MaxSigFile} {
		t.Run(file, func(t *testing.T) {
			mem := transport.NewMemory()
			tr := genesisReads{mem, t}
			a, b := newNode(t, "a", tr), newNode(t, "b", tr)
			kit := a.create("TSV")
			defer kit.Wipe()

			padGenesis(t, mem, kit, file, limit+1)
			if err := CheckUnfinished(ctx, a.conn, tr); !errors.Is(err, ErrUnfinishedUnchecked) {
				t.Errorf("unfinished club: %v", err)
			}
			padGenesis(t, mem, kit, file, limit)
			if err := CheckUnfinished(ctx, a.conn, tr); err != nil {
				t.Errorf("largest file, unfinished club: %v", err)
			}
			if found, err := a.club.checkRemoteGenesis(ctx); !found || err != nil {
				t.Errorf("largest file, refresh: %v, %v", found, err)
			}
			if _, _, _, err := fetchGenesis(ctx, tr); err != nil {
				t.Errorf("largest file, join: %v", err)
			}
			code := a.invite(acl.RoleCoach)

			padGenesis(t, mem, kit, file, limit+1)
			_, refreshErr := a.club.Refresh(ctx)
			_, joinErr := Join(ctx, b.conn, b.dev, tr, code, "Anna", "PC")
			_, previewErr := PreviewRecovery(ctx, tr, kit.Text())
			for what, err := range map[string]error{"refresh": refreshErr, "join": joinErr, "preview": previewErr} {
				if !errors.Is(err, acl.ErrBadGenesis) || errors.Is(err, ErrFolderUnreadable) || errors.Is(err, transport.ErrNotExist) {
					t.Errorf("%s: %v", what, err)
				}
			}
			if err := RequireNoClub(ctx, b.conn); err != nil {
				t.Errorf("after the refused join: %v", err)
			}
		})
	}
}

// A club whose club.json no device would read is not created.
func TestCreateWithOversizedGenesis(t *testing.T) {
	mem := transport.NewMemory()
	n := newNode(t, "a", mem)
	name := string(bytes.Repeat([]byte("x"), acl.MaxGenesisFile))
	if _, _, err := Create(ctx, n.conn, n.dev, mem, name, "Anna", "PC"); !errors.Is(err, acl.ErrBadGenesis) {
		t.Errorf("create: %v", err)
	}
	if left, err := mem.List(ctx, ""); err != nil || len(left) != 0 {
		t.Errorf("create left %v, %v", left, err)
	}
	if err := RequireNoClub(ctx, n.conn); err != nil {
		t.Error(err)
	}
}
