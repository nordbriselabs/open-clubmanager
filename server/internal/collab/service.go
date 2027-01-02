// Package collab connects the sync identity layer (internal/sync/club) to the
// HTTP API: it holds the unlocked device keys, the open club and its
// transport, refreshes the club in the background and turns the club's
// state into what the UI shows (docs/ux/collaboration-flows.md).
package collab

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// RefreshInterval is how often the club is refreshed in the background
// (spec §18.2: every 30 s while active).
const RefreshInterval = 30 * time.Second

// MaxApproveAttempts is the number of wrong safety codes after which a join
// request is rejected (UX F5). The count is kept with the pinned request.
const MaxApproveAttempts = club.MaxApproveAttempts

// Why a pending join of this device ended without admission (Status.JoinFailed).
const (
	// JoinFailedForeignChallenge: a challenge an honest admin never writes
	// was in the folder (ADR 0006); the person starts again with a new
	// invitation.
	JoinFailedForeignChallenge = "foreign_challenge"
	// JoinFailedRestored: the database was restored from a backup and the
	// pending join discarded; the person starts again with a new invitation.
	JoinFailedRestored = "restored"
)

var (
	// ErrLocked means the device keys exist but are not unlocked yet: the
	// user who set up collaboration has to log in.
	ErrLocked = errors.New("collab: device keys are locked")
	// ErrNoDatabase means no database is open.
	ErrNoDatabase = errors.New("collab: no database")
	// ErrWrongSafetyCode is returned by Approve for a code that does not match.
	ErrWrongSafetyCode = club.ErrWrongSafetyCode
	// ErrTooManyAttempts is returned by Approve after MaxApproveAttempts
	// wrong codes; the request has been rejected.
	ErrTooManyAttempts = club.ErrTooManyAttempts
	// ErrOwnDevice is returned when trying to revoke or demote this device.
	ErrOwnDevice = errors.New("collab: this device cannot be changed here")
	// ErrStorageMissing means the club's storage location is not reachable.
	ErrStorageMissing = errors.New("collab: storage location not reachable")
	// ErrKeysPassphraseUnknown is returned by ChangePassphrase when the keys
	// were re-encrypted with the new passphrase, could not be read back, and
	// the old protection could not be restored either: the key file may now
	// need the new passphrase, or may be unreadable. TakeOverKeys returns it
	// also if there was no key file and none could be written.
	ErrKeysPassphraseUnknown = errors.New("collab: device keys may be protected with the new passphrase")
)

// Service is the collaboration state of this installation.
type Service struct {
	// DB returns the currently open database, or nil.
	DB func() *sql.DB
	// DBPath returns the path of the open database; device keys are stored
	// next to it.
	DBPath func() string
	// WorkFactor is the scrypt work factor for the key file (0: default).
	WorkFactor int
	// Now is the wall clock, replaceable in tests.
	Now func() time.Time
	// afterRewrap runs in ChangePassphrase, TakeOverKeys and
	// EarlierKeys.Replace between writing the re-encrypted keys and reading
	// them back; tests use it to break the key folder.
	afterRewrap func()
	// recoverFolder replaces the storage location while recoverNew uses the
	// kit; tests use it to interrupt that.
	recoverFolder func(transport.Transport) transport.Transport
	// createFolder is the same for Create and for the check of UndoCreate.
	createFolder func(transport.Transport) transport.Transport

	mu       sync.Mutex
	conn     *sql.DB // database the state below belongs to
	dev      *identity.Device
	club     *club.Club
	engine   *engine.Engine
	tr       *clubFolder
	path     string
	lastSync time.Time
	lastErr  string
	requests []club.JoinRequest
	lostOwn  int
	badKeys  int
	// ownKeys are the keys the last sync lacked for own changes (Status).
	ownKeys []club.KeyRef
	syncing bool
	// folderMissing is set if the open club's folder was not at its path at the
	// last sync. The club stays open, so that people can go on working.
	folderMissing bool
	// busy counts sync runs and admin actions that use the club outside
	// s.mu; paused is set while Pause waits for them to end. idle is
	// signalled when busy drops or a pause ends.
	busy   int
	paused bool
	idle   *sync.Cond
	// incomplete are the readable scopes without a starting snapshot after
	// the last sync; Status adds the stored pending rebuilds.
	incomplete []db.Scope
	// bases are the notices of the last sync about snapshots that lack changes or may
	// lack some (ADR 0015, section 2).
	bases []engine.BaseNotice
	// joinRejected is set when an admin rejected this device's join request
	// and the device left the club; cleared by the next join attempt.
	joinRejected bool
	// joinFailed is set when this device's join failed at the enrollment
	// checkpoint (ADR 0005, section 7) or in the safety code exchange
	// (JoinFailedForeignChallenge, JoinFailedRestored; ADR 0006) and the
	// device left the club; cleared by the next join attempt.
	joinFailed *club.JoinFailedError
	// accountLogged is the last failure logged by logAccount.
	accountLogged string
}

// New returns a service. Call Run to start background refreshes.
func New(dbFn func() *sql.DB, pathFn func() string) *Service {
	s := &Service{DB: dbFn, DBPath: pathFn, Now: time.Now}
	s.idle = sync.NewCond(&s.mu)
	return s
}

// Pause waits until no sync run or admin action uses the club any more and
// keeps new ones from starting until resume is called. A database restore
// holds it while it reads the sync state of the current database and
// switches to the restored one (docs/sync-protocol.md §8.4), so that no
// segment, invite or ACL version is written in between. resume may be called
// more than once. The caller must not hold the lock behind the database
// getter DB: sync runs and admin actions take it while holding s.mu.
//
// Pause gives up with ctx's error when ctx ends first (a sync hanging on an
// unreachable folder); then nothing stays paused and resume is nil.
func (s *Service) Pause(ctx context.Context) (resume func(), err error) {
	// s.mu may be held by an operation that waits on the folder, so it is
	// taken without blocking past ctx. Contention is rare; polling is enough.
	for !s.mu.TryLock() {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	// Wake the wait below when ctx ends. The callback takes s.mu, so the
	// broadcast cannot slip in between the check of ctx and Wait.
	stop := context.AfterFunc(ctx, func() {
		s.mu.Lock()
		s.idle.Broadcast()
		s.mu.Unlock()
	})
	defer stop()
	s.paused = true
	for s.busy > 0 {
		if err := ctx.Err(); err != nil {
			s.paused = false
			s.idle.Broadcast()
			s.mu.Unlock()
			return nil, err
		}
		s.idle.Wait()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			s.paused = false
			s.idle.Broadcast()
			s.mu.Unlock()
		})
	}, nil
}

// waitUnpausedLocked blocks while a Pause waits for running work to end.
// Callers hold s.mu.
func (s *Service) waitUnpausedLocked() {
	for s.paused {
		s.idle.Wait()
	}
}

// done ends an admin action counted in s.busy (see useClub).
func (s *Service) done() {
	s.mu.Lock()
	s.busy--
	s.idle.Broadcast()
	s.mu.Unlock()
}

// Run refreshes the club every RefreshInterval until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(RefreshInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.Sync(ctx); worthLogging(err) {
				log.Printf("collab: background refresh: %v", err)
			}
		}
	}
}

// worthLogging reports whether a background refresh error is logged. States
// the status already shows and that last until the user acts (no club, keys
// locked, sync blocked after a restore, fork of the access list) would
// otherwise be logged every RefreshInterval.
func worthLogging(err error) bool {
	return err != nil && !errors.Is(err, club.ErrNoClub) && !errors.Is(err, ErrLocked) &&
		!errors.Is(err, club.ErrSyncBlocked) && !errors.Is(err, club.ErrACLFork)
}

// keyStore returns the key store for the open database, protected with the
// given passphrase (the login password of the user who set up collaboration).
func (s *Service) keyStore(passphrase string) *identity.PassphraseFileStore {
	return &identity.PassphraseFileStore{
		Dir:        filepath.Join(filepath.Dir(db.CleanPath(s.DBPath())), "keys"),
		Passphrase: passphrase,
		WorkFactor: s.WorkFactor,
	}
}

// current returns the open database and resets the in-memory state when the
// database was switched since the last call. Callers hold s.mu.
func (s *Service) current() (*sql.DB, error) {
	conn := s.DB()
	if conn == nil {
		return nil, ErrNoDatabase
	}
	if conn != s.conn {
		s.closeLocked()
		s.conn = conn
	}
	return conn, nil
}

func (s *Service) closeLocked() {
	if s.tr != nil {
		_ = s.tr.Close()
	}
	s.dev, s.club, s.engine, s.tr, s.path = nil, nil, nil, nil, ""
	s.requests, s.lostOwn, s.badKeys, s.ownKeys, s.lastErr, s.incomplete, s.bases = nil, 0, 0, nil, "", nil, nil
	s.lastSync, s.folderMissing = time.Time{}, false
	s.joinRejected, s.joinFailed = false, nil
}

// dropClubLocked forgets the open club after this device left it (join
// cancelled or rejected). Callers hold s.mu.
func (s *Service) dropClubLocked() {
	if s.tr != nil {
		_ = s.tr.Close()
	}
	s.club, s.engine, s.tr, s.path = nil, nil, nil, ""
	s.requests, s.lostOwn, s.badKeys, s.ownKeys, s.lastErr, s.incomplete, s.bases = nil, 0, 0, nil, "", nil, nil
	s.lastSync, s.folderMissing = time.Time{}, false
}

// Unlock loads the device keys with the login password and opens the club.
// It is called after every successful login. A wrong password (another local
// user) leaves the keys locked and is not an error.
func (s *Service) Unlock(ctx context.Context, password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn, err := s.current()
	if err != nil {
		return err
	}
	if s.dev != nil {
		return nil
	}
	dev, err := identity.Load(ctx, conn, s.keyStore(password))
	if errors.Is(err, identity.ErrWrongPassphrase) {
		s.forgetKeyAccount(ctx, deviceID(ctx, conn))
		return nil
	}
	if errors.Is(err, identity.ErrNoIdentity) {
		return nil
	}
	if errors.Is(err, identity.ErrNoKeys) && club.RequireNoClub(ctx, conn) == nil {
		// A copy of the database on another computer. The keys are not needed:
		// a club is started or entered with new ones.
		return nil
	}
	if err != nil {
		return err
	}
	s.dev = dev
	s.rememberKeyAccount(ctx, dev.ID)
	if err := s.openClubLocked(ctx); err != nil && !shownByMode(err) {
		s.lastErr = err.Error()
		return nil
	}
	return nil
}

// shownByMode reports whether err, of opening the club, is what Status.Mode
// already says: there is no club, a recovery was interrupted, or a new club is not
// confirmed.
func shownByMode(err error) bool {
	return errors.Is(err, club.ErrNoClub) || errors.Is(err, club.ErrRecoveryPending) || errors.Is(err, club.ErrCreationPending)
}

// ChangePassphrase re-encrypts the stored device keys from the old login
// password to the new one, so they still unlock after a password change. The
// keys themselves stay the same. Key files of earlier entries follow only when
// the new password is stored (EarlierKeys). It reports false without
// touching anything when there are no device keys yet or they are protected with
// another password (another local user set up collaboration). On an error the key
// file is unchanged (the file is replaced atomically), except for
// ErrKeysPassphraseUnknown.
func (s *Service) ChangePassphrase(ctx context.Context, oldPassphrase, newPassphrase string) (bool, error) {
	if newPassphrase == "" {
		return false, errors.New("collab: empty passphrase")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	conn, err := s.current()
	if errors.Is(err, ErrNoDatabase) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	dev, err := identity.Load(ctx, conn, s.keyStore(oldPassphrase))
	if errors.Is(err, identity.ErrNoIdentity) || errors.Is(err, identity.ErrWrongPassphrase) || errors.Is(err, identity.ErrNoKeys) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer dev.Wipe()

	var stored string
	if err := conn.QueryRowContext(ctx, `SELECT sign_key_ref FROM sync_device WHERE id = 1`).Scan(&stored); err != nil {
		return false, err
	}
	ks := s.keyStore(newPassphrase)
	if ref := ks.Ref(dev.ID); ref != stored {
		// Save would write a second copy of the keys next to the referenced
		// file instead of replacing it; write nothing.
		return false, fmt.Errorf("collab: device key reference %q does not match %q", stored, ref)
	}
	if _, err := ks.Save(dev); err != nil {
		return false, fmt.Errorf("collab: re-encrypt device keys: %w", err)
	}
	if s.afterRewrap != nil {
		s.afterRewrap()
	}
	check, err := identity.Load(ctx, conn, s.keyStore(newPassphrase))
	if err == nil {
		// Only the read-back counts; drop its copy of the keys.
		check.Wipe()
	}
	if err != nil {
		// Put the old protection back so the keys stay usable.
		if _, rerr := s.keyStore(oldPassphrase).Save(dev); rerr != nil {
			// Both causes are only text here, so whoever logs the error cannot
			// find the path of the key file in its chain: it goes now.
			return false, fmt.Errorf("%w: verify re-encrypted keys: %v; restore: %v", ErrKeysPassphraseUnknown, withoutPath(err), withoutPath(rerr))
		}
		return false, fmt.Errorf("collab: verify re-encrypted keys: %w", err)
	}
	s.rememberKeyAccount(ctx, dev.ID)
	return true, nil
}

// storage is the JSON in sync_club.transport (club.FolderLocation).
type storage struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
}

func (s *Service) openClubLocked(ctx context.Context) error {
	var raw string
	err := s.conn.QueryRowContext(ctx, `SELECT transport FROM sync_club WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return club.ErrNoClub
	}
	if err != nil {
		return err
	}
	var st storage
	if err := json.Unmarshal([]byte(raw), &st); err != nil || st.Path == "" {
		if err := club.RequireNothingPending(ctx, s.conn); err != nil {
			return err
		}
		return fmt.Errorf("collab: no storage location recorded: %w", ErrStorageMissing)
	}
	tr, err := openStoredFolder(st.Path)
	if err != nil {
		s.path = st.Path
		return fmt.Errorf("%w: %v", ErrStorageMissing, err)
	}
	c, err := club.Open(ctx, s.conn, s.dev, tr)
	if err != nil {
		_ = tr.Close()
		return err
	}
	tr.pin(c.Genesis(), c.Head())
	s.tr, s.club, s.path = tr, c, st.Path
	s.engine = engine.New(s.conn, c, tr)
	return nil
}

// adopt records a freshly joined or recovered club. Callers hold s.mu.
func (s *Service) adopt(ctx context.Context, c *club.Club, tr *clubFolder, path string) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE sync_club SET transport = ? WHERE id = 1`, club.FolderLocation(path)); err != nil {
		return err
	}
	// From now on the club is in use. It can be one this device gave up before.
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_unfinished_clubs WHERE club_id = (SELECT club_id FROM sync_club WHERE id = 1)`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.tr != nil && s.tr != tr {
		_ = s.tr.Close()
	}
	tr.pin(c.Genesis(), c.Head())
	s.club, s.tr, s.path, s.folderMissing = c, tr, path, false
	s.engine = engine.New(s.conn, c, tr)
	return nil
}

// Sync refreshes the club now ("Sync now", spec §23.2) and returns the new
// status.
func (s *Service) Sync(ctx context.Context) (*Status, error) {
	s.mu.Lock()
	s.waitUnpausedLocked()
	if _, err := s.current(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if s.dev == nil {
		s.mu.Unlock()
		return s.Status(ctx)
	}
	if s.club == nil {
		if err := s.openClubLocked(ctx); err != nil {
			if !shownByMode(err) {
				s.lastErr = err.Error()
			}
			s.mu.Unlock()
			return s.Status(ctx)
		}
	}
	c, eng, tr := s.club, s.engine, s.tr
	s.syncing = true
	s.busy++
	s.mu.Unlock()

	// While the club's folder is not at its path, nothing is read or written
	// and every change stays where it waits (spec §18.2). A club blocked after a
	// restore does not touch the folder at all.
	var res *club.RefreshResult
	var err error
	if c.SyncBlocked() == "" {
		tr.pin(c.Genesis(), c.Head())
		err = tr.Check(ctx)
	}
	// Refresh the ACL and keys, then exchange data (spec §13: flush the
	// outbox, upload, pull and apply). A joining device receives its
	// enrollment checkpoint and pins it once its code was typed (ADR 0005);
	// the engine exchanges nothing before that.
	if err == nil {
		res, err = c.Refresh(ctx)
	}
	if err == nil && c.Status() == club.StatusJoining && c.AwaitsCheckpoint() {
		_, err = c.JoinStep(ctx)
	}
	var rep *engine.Report
	var reqs []club.JoinRequest
	reqsRead := false
	if err == nil {
		var syncErr, finishErr, resumeErr, reqErr error
		rep, syncErr = eng.Sync(ctx)
		if mayHaveAppliedPurges(rep, syncErr) {
			checkpointWAL(ctx, eng, "sync")
		}
		if syncErr == nil && rep.UploadErr != nil {
			syncErr = rep.UploadErr
		}
		// A device that pinned its checkpoint writes its completion note
		// until it read it back, then deletes the checkpoint file, on every
		// sync (ADR 0005, section 3), also after a failed data exchange.
		// The first attempt was made right after pinning.
		finishErr = c.FinishJoin(ctx)
		// None of these errors keeps an admin device from seeing join
		// requests.
		if c.Status() == club.StatusMember && c.Head() != nil && c.Head().IsAdmin(c.Device().ID) {
			// Approvals interrupted before their enrollment checkpoint was in
			// the folder (ADR 0005, section 3), after the data exchange, so a
			// checkpoint built now names the newest positions.
			resumeErr = eng.ResumeApprovals(ctx)
			if eng.TakeFilled() {
				checkpointWAL(ctx, eng, "finishing an approval")
			}
			reqs, reqErr = c.JoinRequests(ctx)
		}
		reqsRead = reqErr == nil
		err = joinSyncErrors(syncErr, finishErr, resumeErr, reqErr)
	}
	// Key copies this device could not write are shown like any error, but the
	// sync itself succeeded.
	var copyErr error
	if res != nil {
		copyErr = res.CopyErr
	}

	s.mu.Lock()
	s.syncing = false
	s.busy--
	s.idle.Broadcast()
	if s.club == c && (errors.Is(err, club.ErrJoinRejected) || errors.Is(err, club.ErrJoinForeignChallenge) ||
		errors.Is(err, club.ErrJoinDiscarded)) {
		s.dropClubLocked()
		switch {
		case errors.Is(err, club.ErrJoinRejected):
			s.joinRejected = true
		case errors.Is(err, club.ErrJoinForeignChallenge):
			s.joinFailed = &club.JoinFailedError{Reason: JoinFailedForeignChallenge, SecurityWarning: true}
		default:
			s.joinFailed = &club.JoinFailedError{Reason: JoinFailedRestored}
		}
		s.mu.Unlock()
		return s.Status(ctx)
	}
	if s.club == c && s.joinFailedLocked(err) {
		s.mu.Unlock()
		return s.Status(ctx)
	}
	if s.club == c {
		if reqsRead {
			s.requests = reqs
		}
		s.lastErr = ""
		shown := joinSyncErrors(err, copyErr)
		if shown != nil {
			s.lastErr = shown.Error()
		}
		s.folderMissing = errors.Is(shown, ErrStorageMissing)
		if err == nil {
			if !s.folderMissing { // it can have been gone just for the key copies
				s.lastSync = s.Now()
			}
			// The files stay in the folder: every refresh reports all of them.
			s.lostOwn = len(res.LostOwn)
			s.badKeys = len(res.BadKeys)
			s.ownKeys = slices.Clone(rep.MissingKeys)
			s.incomplete = slices.Clone(rep.Incomplete)
		}
		// Also if a later step failed: anybody who may write to the folder can make each
		// upload fail.
		if rep != nil {
			s.bases = slices.Clone(rep.Bases)
		}
	}
	s.mu.Unlock()
	return s.Status(ctx)
}

// syncErrors are the errors of several steps of one sync. Its message names
// each distinct message once, since several steps often fail for the same
// reason (a blocked club, an unreachable folder) and the message is shown
// in the UI; Unwrap keeps every error for errors.Is and errors.As.
type syncErrors []error

func (e syncErrors) Error() string {
	var b strings.Builder
	seen := make(map[string]bool, len(e))
	for _, err := range e {
		msg := err.Error()
		if seen[msg] {
			continue
		}
		seen[msg] = true
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(msg)
	}
	return b.String()
}

func (e syncErrors) Unwrap() []error { return e }

// checkpointWAL takes the values that a purge received in step may have erased
// out of the WAL file (ADR 0004 section 2.2). A failure is retried after the
// next such step and on the next start (db.Open).
func checkpointWAL(ctx context.Context, eng *engine.Engine, step string) {
	if err := db.CheckpointWALAfterCommit(ctx, eng.DB); err != nil {
		log.Printf("collab: after %s: %v; retried after the next sync or on the next start", step, err)
	}
}

// mayHaveAppliedPurges reports whether a sync may have applied changes of
// other devices or read its own back, and with them purges: it applied
// segments, also missed ones, loaded a starting snapshot or rebuilt a scope, or
// it failed after it may have committed some of that. A sync the club blocked, or one stopped
// by an ACL fork, applied nothing.
func mayHaveAppliedPurges(rep *engine.Report, err error) bool {
	if err != nil {
		return !errors.Is(err, club.ErrSyncBlocked) && !errors.Is(err, club.ErrACLFork)
	}
	return rep != nil && (rep.Applied > 0 || rep.ReadBack > 0 || rep.Filled > 0 || len(rep.Loaded) > 0 || len(rep.Rebuilt) > 0)
}

// joinSyncErrors is errors.Join with a de-duplicated message: nil for no
// error, the error itself for one, else a syncErrors.
func joinSyncErrors(errs ...error) error {
	var out syncErrors
	for _, err := range errs {
		if err != nil {
			out = append(out, err)
		}
	}
	switch len(out) {
	case 0:
		return nil
	case 1:
		return out[0]
	}
	return out
}

// joinFailedLocked forgets the club if err says the join failed at the
// enrollment checkpoint; the club package already removed the local club
// state. It reports whether it did. Callers hold s.mu.
func (s *Service) joinFailedLocked(err error) bool {
	var jf *club.JoinFailedError
	if !errors.As(err, &jf) {
		return false
	}
	s.dropClubLocked()
	s.joinFailed = jf
	return true
}

// EnterCheckpointCode checks the confirmation code the new member typed on
// a joining device (ADR 0005, section 4) and pins the checkpoint once the
// checks pass. The returned status says whether the code matched, how many
// attempts are left and whether the device waits for the ACL version. If the
// join failed, the club is forgotten and the error is a
// *club.JoinFailedError; Status reports it.
func (s *Service) EnterCheckpointCode(ctx context.Context, code string) (*club.CheckpointStatus, error) {
	c, done, err := s.useClub()
	if err != nil {
		return nil, err
	}
	defer done()
	st, err := c.EnterCheckpointCode(ctx, code)
	s.mu.Lock()
	if s.club == c {
		s.joinFailedLocked(err)
	}
	s.mu.Unlock()
	return st, err
}

// Area permissions as the UI uses them.
const (
	PermNone  = "none"
	PermRead  = "read"
	PermWrite = "write"
)

// ModeRecovering is Status.Mode while a recovery on this new device was
// interrupted and has to be started again with the recovery kit
// (club.RecoveryPending). Until then the device may not read or change data.
const ModeRecovering = "recovering"

// ModeCreating is Status.Mode from Create until the person has confirmed that
// they keep the recovery kit (ConfirmCreate), or gave the club up (UndoCreate).
// The server cannot tell whether the kit is still shown. Until then the device may
// not read or change data (club.CreationPending). StoragePath is the folder its
// files are in, if known.
const ModeCreating = "creating"

// Status is what the UI shows about collaboration (UX F7).
type Status struct {
	// Mode is "local", "joining", "member", "revoked", ModeRecovering or
	// ModeCreating.
	Mode string
	// JoinRejected is true in local mode after an admin rejected this
	// device's join request.
	JoinRejected bool
	// JoinFailed is the reason in local mode after this device's join failed
	// at the enrollment checkpoint (club.JoinFailed*) or in the safety code
	// exchange (JoinFailedForeignChallenge, JoinFailedRestored), or "".
	// JoinFailedWarning is set when that failure is a security warning.
	JoinFailed        string
	JoinFailedWarning bool
	// Checkpoint is the state of receiving the enrollment checkpoint while
	// joining (receipt, attempts left), or nil.
	Checkpoint *club.CheckpointStatus
	// SyncBlocked is why sync is blocked after restoring a backup whose sync
	// state could not be checked (club.Block*), or "". Until a database the
	// block can be checked against is restored, nothing is exchanged with
	// the storage location.
	SyncBlocked string
	// Fork is set while competing versions of the access list are undecided
	// (security warning, §8.3): nothing is exchanged, no device approved and
	// no access changed until Recover chooses a branch.
	Fork *ForkInfo
	// BranchLeftAt is when this device last left accepted versions of the
	// access list because the recovery kit chose another branch, or nil.
	BranchLeftAt *time.Time
	Locked       bool
	// KeyAccount is the id of the local account whose login opens the locked
	// device keys (WithAccount), or "" if it is unknown.
	KeyAccount      string
	ClubName        string
	ClubID          string
	StoragePath     string
	StorageError    bool
	DeviceID        string
	Person          string
	DeviceName      string
	Role            string
	IsAdmin         bool
	Permissions     map[db.Scope]string
	LastSync        *time.Time
	LastError       string
	Syncing         bool
	PendingChanges  int
	PendingRequests int
	// Conflicts counts the values to resolve by the scope of their table: not
	// every account may see those of every scope.
	Conflicts   map[db.Scope]int
	LostChanges int
	BadKeys     int
	// MissingOwnKeys lists the keys without which changes this device sent
	// before its database was restored cannot be read back (spec §8.3).
	MissingOwnKeys []club.KeyRef
	// Sync core (spec §13): streams of other devices that wait or are
	// quarantined, received changes waiting for a referenced row, readable
	// areas without a starting snapshot, devices with a clock warning.
	WaitingStreams     int
	QuarantinedStreams int
	WaitingChanges     int
	IncompleteAreas    int
	ClockWarnings      int
	// Bases lists the areas that rest on a snapshot that lacked changes, or may lack some,
	// as of the last sync (ADR 0015, section 2). It is no warning. The API does not pass it
	// on yet (#999).
	Bases []engine.BaseNotice
	// SkippedSnapshots lists the areas that need a snapshot this device could not write,
	// with a fixed reason. It comes from the database, so also right after a start. The API
	// does not pass it on yet (#530).
	SkippedSnapshots []engine.SkippedSnapshot
	// Purges lists every purge this device applied, newest first; entries
	// carry a warning on admin devices only (ADR 0004 section 2.1).
	Purges []engine.PurgeEntry
	// Voids lists the change files without authority this device passed over
	// (spec §13.2); entries carry a warning on admin devices only.
	Voids []engine.VoidRun
	// Undone lists the rows whose final erasure did not count and has to be
	// repeated by an admin device (spec §8.3).
	Undone []engine.UndonePurge
	// Unsent lists the scopes in which changes made on this device wait
	// although it may not send them (spec §8.3).
	Unsent []engine.UnsentArea
	// KeyWarning is a security warning, on admin devices only and also during a
	// Fork: devices may have a key their role does not allow. LastError never
	// holds it, as the sync itself works.
	KeyWarning *KeyWarning
}

// Status returns the current status. In local mode every area is writable.
func (s *Service) Status(ctx context.Context) (*Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn, err := s.current()
	if err != nil {
		return nil, err
	}
	st := &Status{Mode: "local", Permissions: map[db.Scope]string{}, JoinRejected: s.joinRejected}
	if s.joinFailed != nil {
		st.JoinFailed, st.JoinFailedWarning = s.joinFailed.Reason, s.joinFailed.SecurityWarning
	}
	for _, sc := range db.Scopes {
		st.Permissions[sc] = PermWrite
	}
	var status, name, clubID string
	var blocked sql.NullString
	err = conn.QueryRowContext(ctx, `SELECT status, name, club_id, restore_blocked FROM sync_club WHERE id = 1`).
		Scan(&status, &name, &clubID, &blocked)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	st.Mode, st.ClubName, st.ClubID, st.SyncBlocked = status, name, clubID, blocked.String
	creating, err := club.CreationPending(ctx, conn)
	if err != nil {
		return nil, err
	}
	if creating {
		// Also with locked device keys: undoing it does not need them.
		st.Mode = ModeCreating
		for _, sc := range db.Scopes {
			st.Permissions[sc] = PermNone
		}
		st.StoragePath, err = club.UnfinishedFolder(ctx, conn)
		return st, err
	}
	recovering, err := club.RecoveryPending(ctx, conn)
	if err != nil {
		return nil, err
	}
	if recovering {
		st.Mode = ModeRecovering
	} else if status == club.StatusJoining {
		// Without a stored request (an older app) there is no checkpoint
		// state; the next sync fails the join.
		if cs, err := club.StoredCheckpointStatus(ctx, conn); err == nil {
			st.Checkpoint = cs
		}
	}
	_ = conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_outbox WHERE taken_back != 3`).Scan(&st.PendingChanges)
	if conflicts, err := store.New(conn).ListConflicts(ctx); err == nil {
		st.Conflicts = map[db.Scope]int{}
		for _, c := range conflicts {
			st.Conflicts[c.Scope()]++
		}
	}
	if sc, waiting, warn, err := engine.Counts(ctx, conn); err == nil {
		st.WaitingStreams, st.QuarantinedStreams = sc.Waiting, sc.Quarantined
		st.WaitingChanges, st.ClockWarnings = waiting, len(warn)
	}
	if st.BranchLeftAt, err = club.BranchLeftAt(ctx, conn); err != nil {
		return nil, err
	}
	// Without a known admin role no entry warns; see below.
	if st.Purges, err = engine.PurgeList(ctx, conn, false); err != nil {
		return nil, err
	}
	if st.Voids, err = engine.VoidRuns(ctx, conn, false); err != nil {
		return nil, err
	}
	if s.dev == nil {
		st.Locked = true
		st.KeyAccount = s.keyAccount(deviceID(ctx, conn))
		for _, sc := range db.Scopes {
			st.Permissions[sc] = PermNone
		}
		return st, nil
	}
	st.DeviceID = s.dev.ID
	st.StoragePath = s.path
	st.StorageError = s.club == nil && !recovering || s.folderMissing
	st.LastError, st.Syncing = s.lastErr, s.syncing
	st.LostChanges, st.BadKeys, st.MissingOwnKeys = s.lostOwn, s.badKeys, slices.Clone(s.ownKeys)
	st.IncompleteAreas = len(s.incomplete)
	st.Bases = slices.Clone(s.bases)
	if !s.lastSync.IsZero() {
		t := s.lastSync
		st.LastSync = &t
	}
	for _, r := range s.requests {
		if r.Err == nil {
			st.PendingRequests++
		}
	}
	var head *acl.Version
	if s.club != nil {
		head = s.club.Head()
		st.Mode = s.club.Status()
		st.Fork = NewForkInfo(s.club.Fork(), s.dev.ID)
	}
	for _, sc := range db.Scopes {
		st.Permissions[sc] = PermNone
	}
	if head == nil {
		return st, nil
	}
	if d := head.Device(s.dev.ID); d != nil {
		st.Person, st.DeviceName, st.Role = d.Person, d.DeviceName, d.Role
	}
	if st.Mode == club.StatusJoining {
		// An approved device has no rights before it pinned its enrollment
		// checkpoint (ADR 0005, section 5).
		return st, nil
	}
	st.IsAdmin = head.IsAdmin(s.dev.ID)
	if st.IsAdmin {
		if st.Purges, err = engine.PurgeList(ctx, conn, true); err != nil {
			return nil, err
		}
		if st.Voids, err = engine.VoidRuns(ctx, conn, true); err != nil {
			return nil, err
		}
		if st.KeyWarning, err = keyWarning(ctx, s.club); err != nil {
			return nil, err
		}
	}
	for _, sc := range db.Scopes {
		p := head.Perm(s.dev.ID, sc)
		switch {
		case p.CanWrite():
			st.Permissions[sc] = PermWrite
		case p.CanRead():
			st.Permissions[sc] = PermRead
		}
	}
	if st.Unsent, err = engine.UnsentAreas(ctx, conn, head, s.dev.ID); err != nil {
		return nil, err
	}
	if st.SkippedSnapshots, err = engine.SkippedSnapshots(ctx, conn, head, s.dev.ID); err != nil {
		return nil, err
	}
	if st.Undone, err = engine.UndonePurges(ctx, conn, s.club.Chain(), s.dev.ID); err != nil {
		return nil, err
	}
	// A readable scope whose rebuild is pending (§17.4) stays incomplete
	// until a rebuild succeeds; the stored state counts also after a restart
	// or a failed sync, when the last report is gone or old.
	pending, err := engine.PendingRebuildScopes(ctx, conn)
	if err != nil {
		return nil, err
	}
	// So does a scope with a floor of the pinned enrollment checkpoint not
	// reached yet (ADR 0005, section 6).
	floors, err := engine.UnreachedFloorScopes(ctx, conn)
	if err != nil {
		return nil, err
	}
	// And one that lacks changes this device sent before its database was
	// restored (§8.4).
	missing, err := engine.MissingOwnScopes(ctx, conn)
	if err != nil {
		return nil, err
	}
	// And one that may lack changes, or hold some that do not count, because its
	// base was not checked yet (§8.3).
	unchecked, err := engine.DueBaseScopes(ctx, conn)
	if err != nil {
		return nil, err
	}
	incomplete := slices.Clone(s.incomplete)
	for _, sc := range slices.Concat(pending, floors, missing, unchecked) {
		p := st.Permissions[sc]
		if (p == PermRead || p == PermWrite) && !slices.Contains(incomplete, sc) {
			incomplete = append(incomplete, sc)
		}
	}
	st.IncompleteAreas = len(incomplete)
	return st, nil
}

// CanWrite reports whether this device may change data of scope sc. In local
// mode everything is writable; in a club the ACL decides. It is used to
// reject local writes that other devices would ignore anyway. If the status
// cannot be read, the check fails closed.
func (s *Service) CanWrite(ctx context.Context, sc db.Scope) bool {
	ok, err := s.WriteAccess(ctx, sc)
	return err == nil && ok
}

// WriteAccess reports whether this device may write data of scope sc, like
// CanWrite, but returns the error when the status cannot be read. Callers
// that would otherwise go on with less data (e.g. drop the bank data of an
// import) use it to abort instead.
func (s *Service) WriteAccess(ctx context.Context, sc db.Scope) (bool, error) {
	st, err := s.Status(ctx)
	if err != nil {
		return false, err
	}
	return st.Permissions[sc] == PermWrite, nil
}

// openClub returns the open club, or an error explaining why there is none.
// It is for actions that only read; actions that write use useClub.
func (s *Service) openClub() (*club.Club, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openClubOrErrLocked()
}

// useClub is openClub for actions that write to the database or the storage
// location: a Pause waits until they call done.
func (s *Service) useClub() (c *club.Club, done func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waitUnpausedLocked()
	if c, err = s.openClubOrErrLocked(); err != nil {
		return nil, nil, err
	}
	s.busy++
	return c, s.done, nil
}

// useEngine is useClub for actions of the sync engine.
func (s *Service) useEngine() (eng *engine.Engine, done func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waitUnpausedLocked()
	if _, err = s.openClubOrErrLocked(); err != nil {
		return nil, nil, err
	}
	s.busy++
	return s.engine, s.done, nil
}

// openClubOrErrLocked is openClub; callers hold s.mu.
func (s *Service) openClubOrErrLocked() (*club.Club, error) {
	conn, err := s.current()
	if err != nil {
		return nil, err
	}
	if s.dev == nil {
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_club`).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, club.ErrNoClub
		}
		return nil, ErrLocked
	}
	if s.club == nil {
		if err := s.openClubLocked(context.Background()); err != nil {
			return nil, err
		}
	}
	return s.club, nil
}

// CanRead reports whether this device may read data of scope sc. In local
// mode everything is readable; in a club the ACL decides. If the status cannot
// be read, the check fails closed.
func (s *Service) CanRead(ctx context.Context, sc db.Scope) bool {
	st, err := s.Status(ctx)
	if err != nil {
		return false
	}
	return st.CanRead(sc)
}

// CanRead is Service.CanRead for a status that was already read.
func (st *Status) CanRead(sc db.Scope) bool {
	return st.Permissions[sc] == PermRead || st.Permissions[sc] == PermWrite
}
