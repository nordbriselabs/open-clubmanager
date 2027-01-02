// Package engine exchanges data between the devices of a club
// (docs/sync-protocol.md §11–§15): it flushes the local outbox into signed,
// encrypted segments, discovers and verifies the segments of other devices,
// applies them, loads snapshots for joining devices, and rebuilds scopes when
// a revocation invalidates changes that were already applied.
//
// The identity layer (package club) provides the accepted ACL chain and the
// scope keys; package replica does the database work; package segment the
// file format.
package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// DefaultMaxAttempts is how often the next segment of a stream may fail
// verification before the stream is quarantined. Cloud clients deliver
// files piece by piece, so a file that is still arriving fails a few times
// first (§13.2 "Handling failures").
const DefaultMaxAttempts = 3

// maxSegmentPlain bounds the op JSON of one segment, well below the limits
// of §11.2, so that a large outbox is split into several segments.
const maxSegmentPlain = 4 << 20

// Stream statuses in sync_streams.
const (
	StatusOK          = "ok"
	StatusWaiting     = "waiting"
	StatusQuarantined = "quarantined"
)

// Engine syncs one club. It is safe for concurrent use; syncs are
// serialized.
type Engine struct {
	DB   *sql.DB
	Club *club.Club
	Tr   transport.Transport
	// Now is the wall clock, used for the drift check of §12.
	Now func() time.Time
	// MaxAttempts overrides DefaultMaxAttempts.
	MaxAttempts int
	// SnapshotSegments and SnapshotAge override DefaultSnapshotSegments and
	// DefaultSnapshotAge when positive (periodic snapshots, §15.1).
	SnapshotSegments int
	SnapshotAge      time.Duration

	mu   sync.Mutex
	keys map[keyRef][]byte // scope keys fetched during one sync
	// lost are keys of other branches of the ACL fetched during one sync, or nil
	// for a missing one. They only open this device's own segments (openOwn).
	lost map[lostKeyRef][]byte
	// missingKeys collects Report.MissingKeys during one sync (takeBack).
	missingKeys []club.KeyRef
	// settleRead is the number of own segments settleScope read back in one sync.
	settleRead int
	// scopeKey replaces Club.ScopeKey while the club calls back with its lock
	// held (scopeStarts); nil otherwise.
	scopeKey func(ctx context.Context, s db.Scope, epoch uint64) ([]byte, error)
	// seen caches the checks of snapshot files for periodic snapshots, by
	// path. It only decides whether a periodic snapshot is due and must never
	// be used to choose a base, pin a snapshot or skip a check of §15.1:
	// those always verify the file itself.
	seen map[string]snapSeen
	// checked caches checkSegment under the ACL head checkedHead.
	checked     map[segmentRef]segmentCheck
	checkedHead [32]byte
	// proofs caches proveSnapshot by complete-file hash under the ACL head
	// proofsHead, with the versions outside its chain known then, proofsLost, and the
	// bases of marked scopes, proofsMarked.
	proofs       map[string]proof
	proofsHead   [32]byte
	proofsLost   string
	proofsMarked string
	// found are the void and the invalid segments the checks met, by scope, device
	// and seq, until rememberBaseFinds recorded those below the base.
	found map[db.Scope]map[string]map[uint64]find
	// ownPrev caches the hash each of this device's own segments names for the
	// one before it, while some cannot be read back (readBackScope).
	ownPrev map[segmentRef]string
	// opens holds the results of checkComplete that are not final, by complete-file
	// hash of the snapshot.
	opens map[string]openCheck
	// fillWaits holds, by scope, what fillBelow found missing the last time.
	fillWaits map[db.Scope][]snapWait
	// baseWaits holds, by ACL head and hash of a base remembered as complete, what has to
	// arrive before it makes sense to ask again whether that holds after a removal.
	baseWaits map[string][]snapWait
	// otherBases holds, by hash of the base, the size and time of another file at its path
	// that baseComplete read.
	otherBases map[string]string
	// fillFinds holds, by scope, the void and the invalid segments fillBelow found until
	// they are stored.
	fillFinds map[db.Scope]unstoredFinds
	// startFilled is what TakeFilled returns next.
	startFilled atomic.Bool
	// keepBytes overrides maxKeptBytes when positive.
	keepBytes int
	// snapshotSize lowers the limits of a snapshot file in tests.
	snapshotSize segment.Limits
	// readFailed is set when checkSegment could not read a file that is there.
	readFailed bool
	// proven is set while revalidate rebuilds after a branch of the ACL was
	// left: this device's own stream positions then do not vouch for a
	// snapshot from after the fork (verifiedPosition).
	proven bool
	// branches is what revalidate found in this sync (unchecked).
	branches branchCheck
	// untyped caches unknownPins; nil until that is worked out.
	untyped map[db.Scope]checkpoint.SnapshotRef
	// firsts caches by path what firstFiles read. Like seen it must never be used to
	// choose a base. firstReads counts the reads.
	firsts     map[string]firstSeen
	firstReads uint64
	// conflicts is what firstConflicts returned last.
	conflicts []FirstSnapshotConflict
}

type keyRef struct {
	scope db.Scope
	epoch uint64
}

// New returns an engine for a club and its transport.
func New(conn *sql.DB, c *club.Club, tr transport.Transport) *Engine {
	return &Engine{DB: conn, Club: c, Tr: tr, Now: time.Now}
}

// Report describes what a sync did and what is left.
type Report struct {
	// Written is the number of segments created from the outbox.
	Written int
	// Uploaded is the number of files uploaded (segments and snapshots).
	Uploaded int
	// Applied is the number of segments of other devices applied.
	Applied int
	// ReadBack is the number of this device's own segments whose changes its
	// restored database lacked and which were applied again (§8.4).
	ReadBack int
	// Filled is the number of segments of other devices below the positions of this
	// one whose changes its state lacked and which were applied (fillBelow).
	Filled int
	// Loaded lists scopes whose starting snapshot was loaded.
	Loaded []db.Scope
	// Rebuilt lists scopes rebuilt after a revocation (§17.4) or after the
	// device left a branch of the ACL (§8.3).
	Rebuilt []db.Scope
	// Snapshots lists scopes this admin device wrote a periodic snapshot of
	// (§15.1 "Periodic snapshots").
	Snapshots []db.Scope
	// Incomplete lists readable scopes that have no verified starting state
	// (no valid snapshot yet, or a rebuild could not be done). They must not
	// be reported as converged. A scope whose rebuild after a revocation is
	// pending (sync_rebuild_pending) is listed on every sync until the
	// rebuild succeeds, and so is one that lacks changes of this device's own
	// segments (readBack) until they are read back.
	Incomplete []db.Scope
	// Unverified lists the readable scopes whose state is marked as not verified
	// (scopemarks.go). One that is not in Incomplete as well has reached all floors, but
	// nobody vouches for its state: it must not be reported as simply complete.
	Unverified []UnverifiedScope
	// MissingKeys lists the keys without which changes this device sent before
	// its database was restored cannot be taken from its own void segments
	// (settleOwn). Their scopes are incomplete until the key file is in the
	// folder again. It may be the key of a branch of the ACL that lost.
	MissingKeys []club.KeyRef
	// Starts explains, for every scope of the pinned enrollment checkpoint
	// that this run tried to start and could not start from the pinned base
	// as planned, why it is incomplete or which replacement it started
	// from (ADR 0005, sections 6 and 7).
	Starts []ScopeStart
	// Bases lists the readable scopes that rest on a snapshot that lacked changes or may
	// lack some (ADR 0015, section 2). It is repeated on every sync while that is so.
	Bases []BaseNotice
	// FloorForks lists the streams this run quarantined because a verified
	// segment at the seq of a floor of the pinned enrollment checkpoint has
	// another hash than the checkpoint names (ADR 0005, section 7). Each is a
	// security warning naming the device that signed it.
	FloorForks []FloorFork
	// BaseForks lists the streams quarantined because the segment right
	// after the pinned snapshot's frontier, signed by the stream's device,
	// names another predecessor than the snapshot's header while the floor
	// lies beyond it (ADR 0005, section 7). Each is a security warning naming
	// the snapshot author; it is reported on every sync from the stored state.
	BaseForks []BaseFork
	// FirstSnapshots lists the readable scopes with first snapshots of the club that
	// contradict each other (ADR 0014, section 5). Each is a security warning naming
	// their authors; it is repeated on every sync while the files are in the folder.
	FirstSnapshots []FirstSnapshotConflict
	// Unwritten is the number of outbox ops that could not be written:
	// the device lacks rw on their scope, the app is below min_schema, an op
	// holds a value the tables refuse (replica.CheckValues) or is a final
	// erasure this device may not send, the scope has to be checked first
	// after a change of branch (unchecked), the op has to get another clock
	// epoch first and could not yet (settleEpochs), or the accepted ACL changed
	// during the sync (flush).
	Unwritten int
	// Outdated is true when the ACL's min_schema is above this app's schema
	// version (§16): the device stops writing until it is updated.
	Outdated bool
	// UploadErr reports files that could not be uploaded; they are retried.
	UploadErr error
}

// Sync flushes the outbox, uploads, and pulls and applies the changes of
// other devices. The caller refreshes the club (ACL and keys) first. A
// device that is not an active member does nothing. While an ACL fork is
// undecided (§8.3), Sync does nothing and returns club.ErrACLFork: every
// segment names an ACL version, and either branch may revoke its author.
// Local changes wait in the outbox, since a segment written now could name a
// version that will not stand, and its seq is never used again.
func (e *Engine) Sync(ctx context.Context) (*Report, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.withKeys()()

	if e.Club.SyncBlocked() != "" {
		return nil, club.ErrSyncBlocked
	}
	rep := &Report{}
	chain, status, fork := e.Club.Accepted()
	if len(chain) == 0 || status != club.StatusMember {
		return rep, nil
	}
	if fork != nil {
		return nil, club.ErrACLFork
	}
	head := chain[len(chain)-1]
	if err := e.setClockEpochs(ctx, head); err != nil {
		return nil, err
	}
	// After the device left a branch of the ACL nothing is written in a scope
	// before the data applied there was checked, which revalidate does, and its
	// own stream settled then if possible (settle.go). The rest is sent first,
	// so that no error in between holds it back.
	e.branches, e.missingKeys, e.settleRead = branchCheck{}, nil, 0
	waiting, err := e.unchecked(ctx, chain)
	if err != nil {
		return nil, fmt.Errorf("engine: own streams: %w", err)
	}
	if err := e.send(ctx, chain, waiting, rep); err != nil {
		return nil, err
	}
	missing := rep.Incomplete // settling may help
	rep.Incomplete = nil
	// The pinned enrollment checkpoint chooses the bases of its scopes, on
	// joining and when rebuilding after a revocation (ADR 0005, section 6).
	cp, err := e.Club.PinnedCheckpoint(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: pinned checkpoint: %w", err)
	}
	if err := e.readPinnedTypes(ctx); err != nil {
		return nil, fmt.Errorf("engine: types of the pinned snapshots: %w", err)
	}
	// The floors as every check uses them, before a rebuild or a base load
	// checks them anew (ADR 0005, section 6).
	if err := e.syncFloors(ctx, head, cp); err != nil {
		return nil, fmt.Errorf("engine: checkpoint floors: %w", err)
	}
	// Once the check is done, a rebuild that fails holds only its own scopes
	// back: the others are settled and sent before the sync ends with its error.
	failed := e.revalidate(ctx, chain, cp, rep)
	if failed != nil {
		failed = fmt.Errorf("engine: revocation check: %w", failed)
		if !e.branches.known || ctx.Err() != nil {
			return nil, failed
		}
	}
	held, epochs, settled, err := e.settleOwn(ctx, chain)
	if err != nil {
		return nil, errors.Join(failed, fmt.Errorf("engine: own streams: %w", err))
	}
	// An error there changed nothing in its scopes, which are incomplete then.
	// It is returned at the end, so that every scope goes on receiving.
	rebuilt, unsettled := e.settleEpochs(ctx, chain, cp, epochs, rep)
	if unsettled != nil {
		unsettled = fmt.Errorf("engine: clock epochs: %w", unsettled)
		if ctx.Err() != nil {
			return nil, errors.Join(failed, unsettled)
		}
	}
	rep.MissingKeys = e.missingKeys
	rep.ReadBack += e.settleRead
	if settled || rebuilt || len(held) < len(waiting) {
		missing = nil // listed again
		if err := e.send(ctx, chain, held, rep); err != nil {
			return nil, errors.Join(failed, unsettled, err)
		}
	}
	if failed != nil {
		return nil, errors.Join(failed, unsettled)
	}
	for _, s := range append(missing, held...) {
		rep.Incomplete = addScope(rep.Incomplete, s)
	}
	// Like above, an error changed nothing, and every scope goes on receiving.
	if err := e.replaceBases(ctx, chain, cp, rep); err != nil {
		unsettled = errors.Join(unsettled, fmt.Errorf("engine: bases: %w", err))
		if ctx.Err() != nil {
			return nil, unsettled
		}
	}
	if err := e.pull(ctx, chain, cp, rep); err != nil {
		return nil, errors.Join(unsettled, fmt.Errorf("engine: pull: %w", err))
	}
	// Before any snapshot is written. Behind pull, which loads the bases.
	if err := e.fillScopes(ctx, chain, rep); err != nil {
		return nil, errors.Join(unsettled, fmt.Errorf("engine: changes below the positions: %w", err))
	}
	// Those any check above met; branchSnapshot does the same for later ones.
	for _, s := range readable(head, e.self()) {
		if err := e.rememberBaseFinds(ctx, chain, s); err != nil {
			return nil, errors.Join(unsettled, fmt.Errorf("engine: segments below the base: %w", err))
		}
	}
	if err := e.explainVoids(ctx, chain); err != nil {
		return nil, errors.Join(unsettled, fmt.Errorf("engine: void segments: %w", err))
	}
	if err := e.periodicSnapshots(ctx, chain, rep); err != nil {
		return nil, errors.Join(unsettled, fmt.Errorf("engine: periodic snapshots: %w", err))
	}
	if len(rep.Snapshots) > 0 {
		n, err := replica.Upload(ctx, e.DB, e.Tr)
		rep.Uploaded += n
		if err != nil {
			rep.UploadErr = errors.Join(rep.UploadErr, err)
		}
	}
	// Last, as a rebuild goes by what was recorded before its own sync.
	if err := e.recordFloorsReached(ctx, head); err != nil {
		return nil, errors.Join(unsettled, fmt.Errorf("engine: reached floors: %w", err))
	}
	if rep.FirstSnapshots, err = e.firstConflicts(ctx, chain); err != nil {
		return nil, errors.Join(unsettled, fmt.Errorf("engine: first snapshots: %w", err))
	}
	if rep.Unverified, err = e.unverified(ctx, head, cp); err != nil {
		return nil, errors.Join(unsettled, fmt.Errorf("engine: unverified scopes: %w", err))
	}
	if rep.Bases, err = e.baseNotices(ctx, chain); err != nil {
		return nil, errors.Join(unsettled, fmt.Errorf("engine: notices about the bases: %w", err))
	}
	if unsettled != nil {
		return nil, unsettled
	}
	return rep, nil
}

// send reads own changes back after a restore, writes the outbox into segments
// and uploads what waits. In the scopes held it writes nothing.
func (e *Engine) send(ctx context.Context, chain []*acl.Version, held []db.Scope, rep *Report) error {
	if err := e.readBack(ctx, chain, rep); err != nil {
		return fmt.Errorf("engine: own changes: %w", err)
	}
	if err := e.readBackErasures(ctx, chain, held, rep); err != nil {
		return fmt.Errorf("engine: own erasures: %w", err)
	}
	if err := e.flush(ctx, chain, held, rep); err != nil {
		return fmt.Errorf("engine: flush: %w", err)
	}
	n, err := replica.Upload(ctx, e.DB, e.Tr)
	rep.Uploaded += n
	rep.UploadErr = err
	return nil
}

// withKeys starts an empty cache of scope keys for one run and returns the
// function that wipes it. Callers hold e.mu.
func (e *Engine) withKeys() (wipe func()) {
	e.keys, e.lost = map[keyRef][]byte{}, map[lostKeyRef][]byte{}
	return func() {
		for _, k := range e.keys {
			clear(k)
		}
		for _, k := range e.lost {
			clear(k)
		}
		e.keys, e.lost = nil, nil
	}
}

// setClockEpochs records the head's clock epochs, which local writes stamp
// on their field clocks and outbox entries.
func (e *Engine) setClockEpochs(ctx context.Context, head *acl.Version) error {
	for _, s := range db.Scopes {
		ce := head.ClockEpochs[s]
		if ce == 0 {
			ce = 1
		}
		if _, err := e.DB.ExecContext(ctx,
			`INSERT INTO sync_clock_epochs (scope, clock_epoch) VALUES (?, ?)
			 ON CONFLICT (scope) DO UPDATE SET clock_epoch = excluded.clock_epoch`, s, ce); err != nil {
			return err
		}
	}
	return nil
}

// key returns K(scope, epoch), verified against the ACL, or nil if this
// device does not have it. Keys are fetched outside transactions: the
// database has a single connection.
func (e *Engine) key(ctx context.Context, s db.Scope, epoch uint64) ([]byte, error) {
	ref := keyRef{s, epoch}
	if k, ok := e.keys[ref]; ok {
		return k, nil
	}
	fetch := e.scopeKey
	if fetch == nil {
		fetch = e.Club.ScopeKey
	}
	k, err := fetch(ctx, s, epoch)
	if errors.Is(err, club.ErrMissingKey) {
		e.keys[ref] = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.keys[ref] = k
	return k, nil
}

// isKeyOf reports whether key is the current key of scope s in version v. key
// checks a key against the head at that moment. That may have been one of
// another branch, even if v is the head again when the key is used: several
// decisions of the root key can lead away from v and back (acl.Resolve).
func isKeyOf(v *acl.Version, s db.Scope, key []byte) bool {
	epoch, checks := v.Epochs[s], v.KeyChecks[s]
	return epoch >= 1 && epoch <= uint64(len(checks)) && keys.Verify(s, epoch, key, checks[epoch-1]) == nil
}

func (e *Engine) self() string { return e.Club.Device().ID }

func (e *Engine) maxAttempts() int {
	if e.MaxAttempts > 0 {
		return e.MaxAttempts
	}
	return DefaultMaxAttempts
}

// inTx runs fn in a transaction with deferred foreign keys (§13.3 step 5).
func (e *Engine) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// versionAt returns ACL version n of the chain, or nil.
func versionAt(chain []*acl.Version, n uint64) *acl.Version {
	if n < 1 || n > uint64(len(chain)) {
		return nil
	}
	return chain[n-1]
}

// readable returns the scopes this device may read in head, in registry
// order (members.core first, which the other scopes reference).
func readable(head *acl.Version, self string) []db.Scope {
	var out []db.Scope
	for _, s := range db.Scopes {
		if head.Perm(self, s).CanRead() {
			out = append(out, s)
		}
	}
	return out
}

// StreamCounts counts the streams of other devices by status.
type StreamCounts struct {
	OK, Waiting, Quarantined int
}

// Counts returns the number of streams per status, the number of changes
// waiting for missing rows, and the devices with a clock warning (§12).
func Counts(ctx context.Context, conn *sql.DB) (StreamCounts, int, []string, error) {
	var sc StreamCounts
	rows, err := conn.QueryContext(ctx,
		`SELECT status, COUNT(*) FROM sync_streams
		 WHERE device_id IS NOT (SELECT device_id FROM sync_device WHERE id = 1) GROUP BY status`)
	if err != nil {
		return sc, 0, nil, err
	}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			rows.Close()
			return sc, 0, nil, err
		}
		switch st {
		case StatusOK:
			sc.OK = n
		case StatusWaiting:
			sc.Waiting = n
		case StatusQuarantined:
			sc.Quarantined = n
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return sc, 0, nil, err
	}
	var pending int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_pending`).Scan(&pending); err != nil {
		return sc, 0, nil, err
	}
	rows, err = conn.QueryContext(ctx, `SELECT device_id FROM sync_clock_warnings ORDER BY device_id`)
	if err != nil {
		return sc, 0, nil, err
	}
	defer rows.Close()
	var warn []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return sc, 0, nil, err
		}
		warn = append(warn, d)
	}
	return sc, pending, warn, rows.Err()
}

func addScope(list []db.Scope, s db.Scope) []db.Scope {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}
