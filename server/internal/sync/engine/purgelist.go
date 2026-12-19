package engine

import (
	"context"
	"database/sql"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// PurgeEntry is an entry of the purge list as the sync status shows it.
type PurgeEntry struct {
	replica.PurgeEntry
	// Warning is the security warning of ADR 0004 section 2.1: shown on
	// admin devices only (rw on admin), for a suspicious entry.
	Warning bool
}

// PurgeList returns every purge this device applied, newest first, with
// warnings when admin is true (the device has rw on admin in the current
// ACL). It reads only the local database.
func PurgeList(ctx context.Context, conn *sql.DB, admin bool) ([]PurgeEntry, error) {
	list, err := replica.ReadPurgeList(ctx, conn)
	if err != nil {
		return nil, err
	}
	out := make([]PurgeEntry, len(list))
	for i, e := range list {
		out[i] = PurgeEntry{PurgeEntry: e, Warning: admin && e.Suspicious}
	}
	return out, nil
}
