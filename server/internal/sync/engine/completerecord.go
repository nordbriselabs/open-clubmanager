package engine

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// What checkComplete found about a snapshot is kept in sync_snapshot_verdicts (migration
// 70), by its complete-file hash, so that it outlasts the segments, a restart and a
// restore. Which segments count depends on the access list: a row holds only while the
// version it was found under (acl_head) is on the accepted chain. So nothing has to be
// deleted when the device leaves a branch, and a backup from a lost branch brings nothing
// that counts. Later versions change nothing about a segment that could be judged, but for
// the stream of a device they remove (stillCounts).

// storedSegment is a segmentRef as sync_snapshot_verdicts.segments holds it. The scope is
// that of the row.
type storedSegment struct {
	Device string `json:"d"`
	Seq    uint64 `json:"s"`
	Hash   string `json:"h"`
}

// recallVerdict returns what is stored about the snapshot with the given complete-file
// hash under the newest version of chain, or nil.
func (e *Engine) recallVerdict(ctx context.Context, chain []*acl.Version, hash string) (*completeness, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT acl_head, scope, verdict, gap, segments FROM sync_snapshot_verdicts WHERE hash = ?`, hash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	at := map[string]int{}
	for i, v := range chain {
		at[v.Hash()] = i
	}
	var out *completeness
	newest := -1
	for rows.Next() {
		var head, verdict, segments string
		var s db.Scope
		var gap bool
		if err := rows.Scan(&head, &s, &verdict, &gap, &segments); err != nil {
			return nil, err
		}
		i, ok := at[head]
		if !ok || i < newest {
			continue
		}
		newest = i
		out = &completeness{verdict: snapComplete, at: i}
		if verdict != "lacking" {
			continue
		}
		var stored []storedSegment
		if err := json.Unmarshal([]byte(segments), &stored); err != nil {
			return nil, err
		}
		out.verdict, out.gap = snapLacking, gap
		for _, r := range stored {
			out.changed = append(out.changed, segmentRef{r.Device, s, r.Seq, r.Hash})
		}
	}
	return out, rows.Err()
}

// completeSnapshots returns the hashes of the snapshots of scope s that are stored as
// complete under chain, by path.
func (e *Engine) completeSnapshots(ctx context.Context, chain []*acl.Version, s db.Scope) (map[string]string, error) {
	heads := make([]string, 0, len(chain))
	for _, v := range chain {
		heads = append(heads, v.Hash())
	}
	list, err := json.Marshal(heads)
	if err != nil {
		return nil, err
	}
	rows, err := e.DB.QueryContext(ctx,
		`SELECT path, hash FROM sync_snapshot_verdicts WHERE scope = ? AND verdict = 'complete' AND acl_head IN (SELECT value FROM json_each(?))`, s, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var path, hash string
		if err := rows.Scan(&path, &hash); err != nil {
			return nil, err
		}
		out[path] = hash
	}
	return out, rows.Err()
}

// storeVerdict stores what was found about the snapshot b under head, unless it is open
// or head is no longer the accepted version.
func (e *Engine) storeVerdict(ctx context.Context, head *acl.Version, s db.Scope, b *base, c *completeness) error {
	if c.verdict == snapOpen {
		return nil
	}
	return e.inTx(ctx, func(tx *sql.Tx) error { return putVerdict(ctx, tx, head, s, b.path, b.hash, c) })
}

// rememberComplete stores in tx that the snapshot with path and hash, which this device
// writes under head from a state that is complete (ADR 0015, section 6), is complete
// itself, also if an old segment file is gone.
func rememberComplete(ctx context.Context, tx *sql.Tx, head *acl.Version, s db.Scope, path, hash string) error {
	return putVerdict(ctx, tx, head, s, path, hash, &completeness{verdict: snapComplete})
}

func putVerdict(ctx context.Context, tx *sql.Tx, head *acl.Version, s db.Scope, path, hash string, c *completeness) error {
	if ok, err := onHead(ctx, tx, head.Hash()); err != nil || !ok {
		return err
	}
	verdict, stored := "complete", []storedSegment{}
	if c.verdict == snapLacking {
		verdict = "lacking"
		for _, r := range c.changed {
			stored = append(stored, storedSegment{r.device, r.seq, r.hash})
		}
	}
	segments, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO sync_snapshot_verdicts (hash, acl_head, scope, path, verdict, gap, segments) VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (hash, acl_head) DO UPDATE SET verdict = excluded.verdict, gap = excluded.gap, segments = excluded.segments`,
		hash, head.Hash(), s, path, verdict, c.gap, string(segments))
	return err
}
