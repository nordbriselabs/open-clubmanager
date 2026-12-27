package club

import (
	"context"
	"database/sql"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
)

// This file keeps the scope keys a restore finds no room for: sync_keys and
// sync_key_drafts hold one key of an epoch each, but after a fork of the access
// list the replaced database and the backup can have different ones (§8.4,
// ADR 0009, section 5). parkKey is no way out there: a restore has neither the
// folder nor the device's private key at hand.

// applyKeys brings the scope keys and drafts of trusted into the restored
// database. They take the place of a different key of the same epoch, which
// becomes a spare one. Keys of epochs trusted lacks stay as they are.
func applyKeys(ctx context.Context, tx *sql.Tx, trusted *RestoreMarks) error {
	for _, t := range []struct {
		table string
		draft bool
		keys  []markKey
	}{{"sync_keys", false, trusted.Keys}, {"sync_key_drafts", true, trusted.KeyDrafts}} {
		for _, k := range t.keys {
			if err := spareStored(ctx, tx, t.table, t.draft, k); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO `+t.table+` (scope, epoch, wrapped) VALUES (?, ?, ?)
				 ON CONFLICT (scope, epoch) DO UPDATE SET wrapped = excluded.wrapped`,
				k.Scope, k.Epoch, k.Wrapped); err != nil {
				return err
			}
		}
	}
	for _, k := range trusted.SpareKeys {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_spare_keys (scope, epoch, wrapped, draft) VALUES (?, ?, ?, ?)
			 ON CONFLICT (scope, epoch, wrapped) DO UPDATE SET draft = MIN(draft, excluded.draft)`,
			k.Scope, k.Epoch, k.Wrapped, k.Draft); err != nil {
			return err
		}
	}
	return nil
}

// spareStored keeps the key that table (sync_keys or sync_key_drafts) holds for
// the epoch of k as a spare one, unless it is k itself.
func spareStored(ctx context.Context, tx *sql.Tx, table string, draft bool, k markKey) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO sync_spare_keys (scope, epoch, wrapped, draft)
		 SELECT scope, epoch, wrapped, ? FROM `+table+` WHERE scope = ? AND epoch = ? AND wrapped != ?
		 ON CONFLICT (scope, epoch, wrapped) DO UPDATE SET draft = MIN(draft, excluded.draft)`,
		draft, k.Scope, k.Epoch, k.Wrapped)
	return err
}

// readSpares returns the spare keys in their stored order.
func readSpares(ctx context.Context, q queryer) ([]markKey, error) {
	var out []markKey
	err := scanAll(ctx, q, `SELECT scope, epoch, wrapped, draft FROM sync_spare_keys ORDER BY scope, epoch, wrapped`, func(r scanner) error {
		var k markKey
		err := r.Scan(&k.Scope, &k.Epoch, &k.Wrapped, &k.Draft)
		out = append(out, k)
		return err
	})
	return out, err
}

// settleSpares sorts the spare keys once the accepted version head is known. The
// key head commits to changes places with the one in sync_keys. A key stored
// twice goes, and so does a drafted one this device may not keep (mustDrop). All
// others stay: LostKey needs them, or the root key may still select their branch.
func (c *Club) settleSpares(ctx context.Context, head *acl.Version, lost []*acl.Version) error {
	spares, err := readSpares(ctx, c.db)
	if err != nil {
		return err
	}
	for _, k := range spares {
		if err := c.settleSpare(ctx, k, head, lost); err != nil {
			return err
		}
	}
	return nil
}

func (c *Club) settleSpare(ctx context.Context, spare markKey, head *acl.Version, lost []*acl.Version) error {
	s, e := db.Scope(spare.Scope), spare.Epoch
	k, err := keys.Unwrap(spare.Wrapped, c.dev.Age)
	if err != nil {
		return nil // nothing to decide by, so it stays
	}
	defer clear(k)
	check := keys.Check(s, e, k)
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	local, err := localKeys(ctx, tx, s, e)
	if err != nil {
		return err
	}
	same := func(w []byte) bool { return w != nil && c.verifyWrapped(w, s, e, check) == nil }
	switch {
	case same(local.cached), spare.Draft && (same(local.draft) || c.mustDrop(s, e, spare.Wrapped, head, lost)):
	case committed([]*acl.Version{head}, s, e, k) && (!spare.Draft || head.Perm(c.dev.ID, s).CanRead()):
		if err := spareStored(ctx, tx, "sync_keys", false, spare); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_keys (scope, epoch, wrapped) VALUES (?, ?, ?) ON CONFLICT (scope, epoch) DO UPDATE SET wrapped = excluded.wrapped`,
			s, e, spare.Wrapped); err != nil {
			return err
		}
	default:
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_spare_keys WHERE scope = ? AND epoch = ? AND wrapped = ?`, s, e, spare.Wrapped); err != nil {
		return err
	}
	return tx.Commit()
}
