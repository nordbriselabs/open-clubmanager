package club

import (
	"context"
	"errors"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// ReadGenesisFile reads club.json or its signature (layout.Genesis, layout.GenesisSig) up
// to its size limit (§7). Anybody who may write to the folder can put any file there. One
// that is too large comes back empty and without an error: acl.ParseGenesis then refuses
// it with ErrBadGenesis like any other invalid file, so it is not taken for a missing one.
func ReadGenesisFile(ctx context.Context, tr transport.Transport, path string) ([]byte, error) {
	limit := int64(acl.MaxGenesisFile)
	if path == layout.GenesisSig {
		limit = acl.MaxSigFile
	}
	data, err := tr.GetLimited(ctx, path, limit)
	if errors.Is(err, transport.ErrTooLarge) {
		return nil, nil
	}
	return data, err
}
