package collab

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// ErrClubExists is returned by Create when the target folder already holds a
// club; the user probably wants to join it instead (UX F2 step 1).
var ErrClubExists = errors.New("collab: the folder already contains a club")

// ErrClubCreateNotAvailable is returned by Create while the database holds
// purge marks (a member was erased in local mode) and this app version does
// not apply purges yet: the first snapshots of the club would carry the
// marks, and every joining device would refuse them (engine.PurgesApplied).
var ErrClubCreateNotAvailable = errors.New("collab: a club cannot be created from a database with erased members in this app version")

// refuseCreateWithPurges returns ErrClubCreateNotAvailable if a club created
// from conn now could not be joined (see ErrClubCreateNotAvailable).
func refuseCreateWithPurges(ctx context.Context, conn *sql.DB) error {
	if engine.PurgesApplied() {
		return nil
	}
	var marks bool
	if err := conn.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM sync_field_clock WHERE purged = 1)`).Scan(&marks); err != nil {
		return err
	}
	if marks {
		return ErrClubCreateNotAvailable
	}
	return nil
}

// ClubFolderName is the subfolder Create makes inside the chosen folder.
func ClubFolderName(clubName string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			return '-'
		}
		return r
	}, strings.TrimSpace(clubName))
	name = strings.Trim(name, ". ")
	if name == "" {
		name = "Verein"
	}
	return "Open ClubManager – " + name
}

// device returns the identity of this installation, for going on with an
// interrupted recovery. It fails with ErrLocked if another account began it
// and the keys are not open. Callers hold s.mu.
func (s *Service) device(ctx context.Context, password string) (*identity.Device, error) {
	if s.dev != nil {
		return s.dev, nil
	}
	dev, err := identity.Load(ctx, s.conn, s.keyStore(password))
	if errors.Is(err, identity.ErrWrongPassphrase) {
		return nil, ErrLocked
	}
	if err != nil {
		return nil, err
	}
	s.dev = dev
	s.rememberKeyAccount(ctx, dev.ID)
	return dev, nil
}

// newDevice gives this installation a new identity, protected with password,
// and returns it. Every club is created, joined or recovered with one
// (identity.Replace): the database may be a copy from before the present one
// was used in a club. Callers hold s.mu, have checked everything that can be
// checked before, and have written the backup.
func (s *Service) newDevice(ctx context.Context, password string) (*identity.Device, error) {
	dev, err := identity.Replace(ctx, s.conn, s.keyStore(password))
	if err != nil {
		return nil, err
	}
	// The former one is not wiped: a sync that is just ending may use it.
	s.dev = dev
	s.rememberKeyAccount(ctx, dev.ID)
	return dev, nil
}

// CreateResult is returned by Create.
type CreateResult struct {
	Path string
	// ClubID names the club for ConfirmCreate.
	ClubID      string
	RecoveryKit string
}

// Create sets up a new club in a subfolder of folder (UX F2). The recovery
// kit is returned once and not kept. The club is not in use yet: the device is in
// ModeCreating until ConfirmCreate, or UndoCreate if the kit was not kept. The same
// holds if Create fails after the club was stored.
func (s *Service) Create(ctx context.Context, folder, clubName, person, deviceName, password string) (*CreateResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn, err := s.current()
	if err != nil {
		return nil, err
	}
	if err := club.RequireNoClub(ctx, conn); err != nil {
		return nil, err
	}
	if err := refuseCreateWithPurges(ctx, conn); err != nil {
		return nil, err
	}
	// Before the folder of the club is made.
	if err := acl.CheckNames(strings.TrimSpace(person), strings.TrimSpace(deviceName)); err != nil {
		return nil, err
	}
	info, err := CheckFolder(folder)
	if err != nil {
		return nil, err
	}
	if !info.Writable {
		return nil, fmt.Errorf("%w: %s", ErrNotWritable, folder)
	}
	if info.Club != nil {
		return nil, ErrClubExists
	}
	dir, err := freeClubDir(ctx, conn, info.Path, clubName)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	tr, err := transport.OpenLocalFolder(dir)
	if err != nil {
		return nil, err
	}
	dev, err := s.newDevice(ctx, password)
	if err != nil {
		_ = tr.Close()
		return nil, err
	}
	var to transport.Transport = tr
	if s.createFolder != nil {
		to = s.createFolder(tr)
	}
	_, kit, err := club.CreateIn(ctx, s.conn, dev, to, dir, strings.TrimSpace(clubName), strings.TrimSpace(person), strings.TrimSpace(deviceName))
	if err != nil {
		_ = tr.Close()
		return nil, err
	}
	res := &CreateResult{Path: dir, ClubID: kit.ClubID, RecoveryKit: kit.Text()}
	kit.Wipe()
	// Nothing uses the club before ConfirmCreate, which opens it.
	_ = tr.Close()
	s.lastSync = s.Now()
	return res, nil
}

// ConfirmCreate takes the club clubID into use, which Create returned: the person
// confirmed that they keep its recovery kit. It can be repeated, and neither needs
// the folder nor the device keys: if one is missing, the club is opened later, like
// after a start of the app. For the errors see club.ConfirmCreate.
func (s *Service) ConfirmCreate(ctx context.Context, clubID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waitUnpausedLocked()
	conn, err := s.current()
	if err != nil {
		return err
	}
	folder, err := club.UnfinishedFolder(ctx, conn)
	if err != nil {
		return err
	}
	location := ""
	if folder != "" {
		location = club.FolderLocation(folder)
	}
	if err := club.ConfirmCreate(ctx, conn, clubID, location); err != nil {
		return err
	}
	if s.dev != nil && s.club == nil {
		// Also if the caller has gone meanwhile.
		if err := s.openClubLocked(context.WithoutCancel(ctx)); err != nil {
			s.lastErr = err.Error()
		}
	}
	return nil
}

// maxClubDirs is how many folder names freeClubDir tries.
const maxClubDirs = 100

// freeClubDir returns the subfolder of parent for a new club. A folder this
// device left behind when it did not finish creating a club is passed over: its
// files stay as they are, and the club gets the next name, "… (2)". Any other
// club there is ErrClubExists.
func freeClubDir(ctx context.Context, conn *sql.DB, parent, clubName string) (string, error) {
	name := ClubFolderName(clubName)
	for i := 1; i <= maxClubDirs; i++ {
		dir := filepath.Join(parent, name)
		if i > 1 {
			dir = filepath.Join(parent, fmt.Sprintf("%s (%d)", name, i))
		}
		if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 || errors.Is(err, fs.ErrNotExist) {
			return dir, nil
		}
		// Without a readable club.json only the noted path tells whose it is.
		found, clubID := readClub(dir), ""
		if found != nil {
			clubID = found.id
		}
		left, err := club.LeftUnfinished(ctx, conn, clubID, dir)
		switch {
		case err != nil:
			return "", err
		case left:
			continue
		case found != nil:
			return "", ErrClubExists
		}
		return dir, nil
	}
	return "", ErrClubExists
}

// UndoCreate gives up a club that was created on this device but not confirmed
// (ModeCreating), so that its data can be used again and a new club created
// (spec §17.1). It removes the local state of the club only, after a backup next
// to the database; club data and the files in the folder stay. If another device
// has already used the club, nothing is changed (club.ErrUnfinishedClubInUse).
//
// Somebody may have kept the recovery kit and used it on another device. So if the
// folder cannot be checked for that, nothing is changed either
// (club.ErrUnfinishedUnchecked), unless the person agreed to it: acceptUnchecked.
//
// The device keys are not needed: the club was never in use here, so afterwards the
// device is as before Create.
func (s *Service) UndoCreate(ctx context.Context, acceptUnchecked bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waitUnpausedLocked()
	conn, err := s.current()
	if err != nil {
		return err
	}
	if err := club.RequireNoClub(ctx, conn); err == nil {
		return club.ErrNoClub
	} else if !errors.Is(err, club.ErrCreationPending) {
		return err
	}
	folder, err := club.UnfinishedFolder(ctx, conn)
	if err != nil {
		return err
	}
	if err := s.checkUnfinished(ctx, conn, folder); err != nil && !(acceptUnchecked && errors.Is(err, club.ErrUnfinishedUnchecked)) {
		return err
	}
	backup, err := s.copyDatabase(ctx, db.CreateCopy, true, func(path string) error {
		return club.ForgetUnfinishedInCopy(ctx, conn, path)
	})
	if err != nil {
		return err
	}
	if err := undoCreate(ctx, conn); err != nil {
		if errors.Is(err, club.ErrNotUndone) {
			db.RemoveClubCopy(backup)
			return err
		}
		// The commit itself failed, so the club may be gone: the copy stays.
		// It is unencrypted, so the error names it.
		return &UndoCopyKeptError{Copy: backup, Err: err}
	}
	s.dropClubLocked()
	return nil
}

// checkUnfinished is club.CheckUnfinished for folder, "" if it is not known.
func (s *Service) checkUnfinished(ctx context.Context, conn *sql.DB, folder string) error {
	if folder == "" {
		return fmt.Errorf("%w: it is not known", club.ErrUnfinishedUnchecked)
	}
	tr, err := transport.OpenLocalFolder(folder)
	if err != nil {
		return fmt.Errorf("%w: %w", club.ErrUnfinishedUnchecked, err)
	}
	defer tr.Close()
	var from transport.Transport = tr
	if s.createFolder != nil {
		from = s.createFolder(tr)
	}
	return club.CheckUnfinished(ctx, conn, from)
}

// Join sends a join request to the club in folder (UX F4) and returns the
// join state: the safety code to read out appears once the admin device's
// challenge has arrived (ADR 0006). If replaceLocalData is set, synced
// tables that still hold data are backed up next to the database and cleared
// (spec §17.1), but only once the password, the folder and the invite are
// known to be right; otherwise such data makes Join fail with
// club.ErrLocalData. On a device that belongs to a club or joins one, Join
// fails with club.ErrAlreadyInClub before anything is changed.
func (s *Service) Join(ctx context.Context, folder, code, person, deviceName, password string, replaceLocalData bool) (*club.JoinState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn, err := s.current()
	if err != nil {
		return nil, err
	}
	// First of all: nothing else matters on a device that has a club.
	if err := club.RequireNoClub(ctx, conn); err != nil {
		return nil, err
	}
	if _, _, err := club.ParseInviteCode(code); err != nil {
		return nil, err
	}
	// Before the backup and the new device keys.
	if err := acl.CheckNames(strings.TrimSpace(person), strings.TrimSpace(deviceName)); err != nil {
		return nil, err
	}
	dir, err := clubDir(folder)
	if err != nil {
		return nil, err
	}
	tr, err := openChosenFolder(ctx, dir)
	if err != nil {
		return nil, err
	}
	c, err := s.joinNew(ctx, tr, code, strings.TrimSpace(person), strings.TrimSpace(deviceName), password, replaceLocalData)
	if err != nil {
		_ = tr.Close()
		return nil, err
	}
	s.joinRejected, s.joinFailed = false, nil
	if err := s.adopt(ctx, c, tr, dir); err != nil {
		return nil, err
	}
	return c.JoinState(ctx)
}

// joinNew is club.Join. Local data is backed up once the folder and the invite
// are known to be right, and cleared only directly before the request is
// written, with the device keys unlocked.
func (s *Service) joinNew(ctx context.Context, tr transport.Transport, code, person, deviceName, password string, replaceLocalData bool) (c *club.Club, err error) {
	if err := club.CheckJoin(ctx, s.conn, tr, code); err != nil {
		return nil, err
	}
	var room func(context.Context) error
	if replaceLocalData {
		// Before newDevice, so that the backup never holds the identity the
		// club will know.
		var done func(error) error
		if room, done, err = s.backupToMakeRoom(ctx, false); err != nil {
			return nil, err
		}
		defer func() { err = done(err) }()
	}
	if room == nil {
		if err := club.RequireNoLocalData(ctx, s.conn); err != nil {
			return nil, err
		}
	}
	// While the former identity is still known.
	if err := club.RemoveEarlierRequest(ctx, s.conn, tr); err != nil {
		return nil, err
	}
	dev, err := s.newDevice(ctx, password)
	if err != nil {
		return nil, err
	}
	if room != nil {
		return club.JoinMakingRoom(ctx, s.conn, dev, tr, code, person, deviceName, room)
	}
	return club.Join(ctx, s.conn, dev, tr, code, person, deviceName)
}

// CancelJoin withdraws the pending join request of this device (UX F4):
// the request file is deleted and the local club state removed, so the
// device can join again, e.g. with a corrected code. If the storage is not
// reachable, only the local state is removed.
func (s *Service) CancelJoin(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn, err := s.current()
	if err != nil {
		return err
	}
	if s.dev == nil {
		var n int
		if conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_club`).Scan(&n); n == 0 {
			return club.ErrNotJoining
		}
		return ErrLocked
	}
	if s.club == nil {
		// The storage could not be opened; maybe it is reachable now.
		_ = s.openClubLocked(ctx)
	}
	if s.club != nil {
		err = s.club.CancelJoin(ctx)
	} else {
		err = club.AbandonJoin(ctx, conn)
	}
	if err != nil {
		return err
	}
	s.dropClubLocked()
	s.joinRejected, s.joinFailed = false, nil
	return nil
}

// JoinState returns the state of this device's pending join request: the
// safety code once the admin's challenge is fixed, or that it still waits
// for the admin device (ADR 0006).
func (s *Service) JoinState(ctx context.Context) (*club.JoinState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dev == nil {
		return nil, ErrLocked
	}
	if s.club == nil {
		if err := s.openClubLocked(ctx); err != nil {
			return nil, err
		}
	}
	return s.club.JoinState(ctx)
}

// Recover uses the recovery kit (UX F12): on a device without a club it
// joins the club in folder as admin; on a member device it makes this
// device an admin device again. During a fork of the access list (Status.Fork)
// it resolves the fork for branch, the ID of one of its branches, or with ""
// for the one this device's own access list is the end of (club.Recover).
//
// confirmed is the StateID of the preview the person agreed to. If the access
// list or its branches differ by the time of signing, Recover fails with
// club.ErrStateChanged, and nothing was signed or cleared. nil signs without
// a confirmation. opts are further ones for the club, e.g. club.ResetRoles.
//
// After an interrupted recovery on a new device (ModeRecovering) Recover goes
// on with it, called as on a device without a club.
func (s *Service) Recover(ctx context.Context, folder, kitText, person, deviceName, password string, replaceLocalData bool, branch string, confirmed *string, opts ...club.RecoverOption) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.current(); err != nil {
		return err
	}
	if confirmed != nil {
		opts = append(opts, club.Confirmed(*confirmed))
	}
	if s.club != nil {
		_, err := s.club.Recover(ctx, kitText, strings.TrimSpace(person), strings.TrimSpace(deviceName), branch, opts...)
		return err
	}
	dir, err := clubDir(folder)
	if err != nil {
		return err
	}
	tr, err := openChosenFolder(ctx, dir)
	if err != nil {
		return err
	}
	c, err := s.recoverNew(ctx, tr, kitText, person, deviceName, password, replaceLocalData, branch, opts)
	if c == nil {
		_ = tr.Close()
		return err
	}
	// The club is kept, with err too: this device is in its access list.
	if adoptErr := s.adopt(ctx, c, tr, dir); adoptErr != nil || err != nil {
		return errors.Join(err, adoptErr)
	}
	_, err = c.Refresh(ctx)
	return err
}

// recoverNew is club.RecoverNew. Local data is backed up once the kit and the
// choice of the branch are known to be right, and cleared only directly
// before the new version is signed. An interrupted recovery goes on with the
// identity it started with: the access list may name it already. Any other one
// takes a new identity.
func (s *Service) recoverNew(ctx context.Context, tr transport.Transport, kitText, person, deviceName, password string, replaceLocalData bool, branch string, opts []club.RecoverOption) (c *club.Club, err error) {
	// Before the backup and the new device keys.
	if err := acl.CheckNames(strings.TrimSpace(person), strings.TrimSpace(deviceName)); err != nil {
		return nil, err
	}
	pending, err := club.RecoveryPending(ctx, s.conn)
	if err != nil {
		return nil, err
	}
	if pending {
		err = club.CheckInterrupted(ctx, s.conn, tr, kitText, branch, opts...)
	} else if err = club.CheckRecovery(ctx, tr, kitText, branch, opts...); err == nil {
		err = club.RequireNoClub(ctx, s.conn)
	}
	if err != nil {
		return nil, err
	}
	var dev *identity.Device
	if pending {
		if dev, err = s.device(ctx, password); err != nil {
			return nil, err
		}
	}
	var room func(context.Context) error
	if replaceLocalData {
		// Before newDevice and RecoverNew: the backup must hold neither the
		// identity the club will know nor the new club.
		var done func(error) error
		if room, done, err = s.backupToMakeRoom(ctx, true); err != nil {
			return nil, err
		}
		defer func() { err = done(err) }()
	}
	if room != nil {
		opts = append(opts, club.MakeRoom(room))
	} else if err := club.RequireNoLocalData(ctx, s.conn); err != nil {
		return nil, err
	}
	if !pending {
		// While the former identity is still known. A file that stays only
		// leaves a request the club can reject, which must not keep anyone
		// from recovering it.
		_ = club.RemoveEarlierRequest(ctx, s.conn, tr)
		if dev, err = s.newDevice(ctx, password); err != nil {
			return nil, err
		}
	}
	if s.recoverFolder != nil {
		tr = s.recoverFolder(tr)
	}
	c, _, err = club.RecoverNew(ctx, s.conn, dev, tr, kitText, strings.TrimSpace(person), strings.TrimSpace(deviceName), branch, opts...)
	return c, err
}

// RecoveryPreview is what a person checks before using the recovery kit.
type RecoveryPreview struct {
	// StateID names this state for Recover.
	StateID  string
	ClubName string
	// Version is the number of the access list Devices are from, or 0 if the
	// first version is already contested.
	Version uint64
	// Devices are the devices of the access list this device follows. During
	// a fork those of the chosen branch count, see Fork.
	Devices []DeviceInfo
	// NonDefaultRoles are the roles of that access list whose permissions
	// differ from acl.DefaultRoles; nil if Version is 0.
	NonDefaultRoles []RoleChange
	Fork            *ForkInfo
	// LostRevocations are warnings about Devices; those of a branch are in
	// Fork. Gaps says whether the access list in the folder is recognizably
	// incomplete. Neither blocks anything.
	LostRevocations []LostRevocation
	Gaps            club.Gaps
}

// PreviewRecovery reads the storage location anew and returns the access list
// the recovery kit would confirm now: of this device's club, or on a device
// without one, or with an interrupted recovery, of the club in folder. The kit
// is checked first. Nothing is written: not to the folder, not to the
// database, and no device keys are created.
func (s *Service) PreviewRecovery(ctx context.Context, folder, kitText string) (*RecoveryPreview, error) {
	// Not under s.mu while the folder is read: the status must stay available.
	c, err := s.openClub()
	me := ""
	var st *club.RecoveryState
	switch {
	case err == nil:
		me = c.Device().ID
		st, err = c.PreviewRecovery(ctx, kitText)
	case errors.Is(err, club.ErrNoClub):
		st, err = previewFolder(folder, func(tr transport.Transport) (*club.RecoveryState, error) {
			return club.PreviewRecovery(ctx, tr, kitText)
		})
	case errors.Is(err, club.ErrRecoveryPending):
		s.mu.Lock()
		conn, dev := s.conn, s.dev
		s.mu.Unlock()
		if dev == nil {
			return nil, ErrLocked // the database was switched meanwhile
		}
		me = dev.ID
		st, err = previewFolder(folder, func(tr transport.Transport) (*club.RecoveryState, error) {
			return club.PreviewInterrupted(ctx, conn, tr, kitText)
		})
	}
	if err != nil {
		return nil, err
	}
	out := &RecoveryPreview{
		StateID: st.ID, ClubName: st.ClubName, Devices: []DeviceInfo{}, Fork: NewForkInfo(st.Fork, me),
		LostRevocations: lostRevocations(st.LostRevocations(nil)), Gaps: st.Gaps,
	}
	if out.Fork != nil {
		for i := range out.Fork.Branches {
			b := &out.Fork.Branches[i]
			b.LostRevocations = lostRevocations(st.LostRevocations(st.Fork.Tip(b.ID)))
		}
	}
	if st.Head != nil {
		out.Version, out.Devices = st.Head.ACL.Version, deviceInfos(st.Head.ACL, me)
		out.NonDefaultRoles = nonDefaultRoles(st.Head.ACL)
	}
	return out, nil
}

func previewFolder(folder string, read func(transport.Transport) (*club.RecoveryState, error)) (*club.RecoveryState, error) {
	dir, err := clubDir(folder)
	if err != nil {
		return nil, err
	}
	tr, err := transport.OpenLocalFolder(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStorageMissing, err)
	}
	defer tr.Close()
	return read(tr)
}

// clubDir returns folder if it holds a club, or its only subfolder that does.
// It writes nothing.
func clubDir(folder string) (string, error) {
	info, err := inspectFolder(folder)
	if err != nil {
		return "", err
	}
	if info.Club != nil {
		return info.Path, nil
	}
	if len(info.ClubsInside) == 1 {
		return info.ClubsInside[0].Path, nil
	}
	return "", fmt.Errorf("%w: %s", ErrNoClubInFolder, folder)
}

// backupToMakeRoom writes a copy of the database next to it (spec §17.1
// "Joining with existing local data"). room then clears the synced tables,
// unless they changed since the copy; it is nil if there was nothing to back
// up. The caller calls done at the end: it removes the copy again if room was
// not called or certainly cleared nothing (club.ErrNotCleared). If it is not known
// whether the commit succeeded, the copy stays, and so it does once a call of room
// cleared or may have cleared the data, whatever a later call reports.
//
// done gets the error the caller ends with and returns what it has to return
// instead: a *LocalDataClearedError around it if the data is cleared, or if the
// commit reported an error and it cannot be read whether it is. recovery is as in
// backupLocalData.
func (s *Service) backupToMakeRoom(ctx context.Context, recovery bool) (room func(context.Context) error, done func(error) error, err error) {
	backup, mark, err := s.backupLocalData(ctx, recovery)
	if err != nil {
		return nil, nil, err
	}
	if backup == "" {
		return nil, func(err error) error { return err }, nil
	}
	untouched, cleared := true, false
	room = func(ctx context.Context) error {
		was := untouched
		untouched = false // also if clearing panics
		err := clearSyncedData(ctx, s.conn, mark)
		switch {
		case err == nil:
			cleared = true
		case errors.Is(err, club.ErrNotCleared):
			untouched = was
		}
		return err
	}
	done = func(err error) error {
		if untouched {
			db.RemoveClubCopy(backup)
			return err
		}
		if err == nil {
			return nil
		}
		if !cleared {
			// The commit reported an error. Leave the note out only if the data
			// is known to be still there. If that cannot be read, the data may
			// be only in the copy, and nobody would know of it otherwise.
			empty, emptyErr := s.syncedTablesEmpty(context.WithoutCancel(ctx))
			if emptyErr == nil && !empty {
				return err
			}
		}
		return &LocalDataClearedError{Copy: backup, Err: err}
	}
	return room, done, nil
}

// clearSyncedData and undoCreate are variables so tests can let the commit fail.
var (
	clearSyncedData = club.ClearSyncedData
	undoCreate      = club.UndoCreate
)

// LocalDataClearedError is the error of Join and Recover if a step failed after
// the local data was cleared to make room for the club, or may have been and that
// cannot be read. The data is then only in Copy, the unencrypted copy next to the
// database; trying again brings the device on, and the data comes back from the
// copy once it is packed as a backup (a restore takes a .zip only). Err is what
// failed.
type LocalDataClearedError struct {
	Copy string
	Err  error
}

// Error does not name the copy: its path holds the user's name.
func (e *LocalDataClearedError) Error() string {
	return "collab: after clearing the local data: " + e.Err.Error()
}

func (e *LocalDataClearedError) Unwrap() error { return e.Err }

// UndoCopyKeptError is the error of UndoCreate if the commit that removes the
// unfinished club reported an error: it is not known whether the club is gone.
// No data was cleared, but Copy, the unencrypted copy written before, stays next
// to the database until its deadline. Err is what failed.
type UndoCopyKeptError struct {
	Copy string
	Err  error
}

// Error does not name the copy: its path holds the user's name.
func (e *UndoCopyKeptError) Error() string {
	return "collab: undoing the unfinished club may have failed: " + e.Err.Error()
}

func (e *UndoCopyKeptError) Unwrap() error { return e.Err }

// backupLocalData writes a copy of the database next to it, for
// club.ClearSyncedData with mark. It returns "" if there is nothing to back
// up. The copy does not hold an interrupted recovery: whoever restores it wants
// the data, not a device that waits for the recovery kit.
//
// With recovery, the copy gets no deadline: the recovery can stay open for long,
// and until it ended the copy may be all there is of the data.
func (s *Service) backupLocalData(ctx context.Context, recovery bool) (path string, mark int64, err error) {
	empty, err := s.syncedTablesEmpty(ctx)
	if err != nil || empty {
		return "", 0, err
	}
	if mark, err = club.LocalChangeMark(ctx, s.conn); err != nil {
		return "", 0, err
	}
	path, err = s.copyDatabase(ctx, db.JoinCopy, !recovery, func(path string) error {
		pending, err := club.RecoveryPending(ctx, s.conn)
		if err == nil && pending {
			err = club.ForgetInterruptedInCopy(ctx, s.conn, path)
		}
		return err
	})
	if err != nil {
		return "", 0, err
	}
	return path, mark, nil
}

// flushCopy puts a copy on disk; a variable so tests can make it fail.
var flushCopy = db.FlushClubCopy

// copyDatabase writes a copy of the open database next to it (db.NewClubCopy),
// changes the copy with edit and returns its path once it is on disk. On an error
// no copy is left.
func (s *Service) copyDatabase(ctx context.Context, kind db.ClubCopyKind, deadline bool, edit func(path string) error) (string, error) {
	path, err := db.NewClubCopy(ctx, s.conn, kind, deadline, s.Now())
	if err != nil {
		return "", fmt.Errorf("collab: backup: %w", err)
	}
	if err = edit(path); err == nil {
		err = flushCopy(path)
	}
	if err != nil {
		db.RemoveClubCopy(path)
		return "", fmt.Errorf("collab: backup: %w", err)
	}
	return path, nil
}

func (s *Service) syncedTablesEmpty(ctx context.Context) (bool, error) {
	return tablesEmpty(ctx, s.conn)
}

// tablesEmpty reports whether no synced table holds a row; a variable so tests
// can make it fail.
var tablesEmpty = func(ctx context.Context, conn *sql.DB) (bool, error) {
	for _, t := range db.SyncedTables {
		var n int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t.Name).Scan(&n); err != nil {
			return false, err
		}
		if n > 0 {
			return false, nil
		}
	}
	return true, nil
}

// HasLocalData reports whether synced tables hold data, so joining would
// replace it.
func (s *Service) HasLocalData(ctx context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.current(); err != nil {
		return false, err
	}
	empty, err := s.syncedTablesEmpty(ctx)
	return !empty, err
}

// Invites lists open and used invites of this admin device.
func (s *Service) Invites(ctx context.Context) ([]club.Invite, error) {
	c, err := s.openClub()
	if err != nil {
		return nil, err
	}
	return c.Invites(ctx)
}

// CreateInvite creates an invite and returns it with its code (UX F3).
func (s *Service) CreateInvite(ctx context.Context, role, person string) (*club.Invite, error) {
	c, done, err := s.useClub()
	if err != nil {
		return nil, err
	}
	defer done()
	return c.CreateInvite(ctx, role, strings.TrimSpace(person), 0)
}

// WithdrawInvite deletes an unused invite.
func (s *Service) WithdrawInvite(ctx context.Context, inviteID string) error {
	c, done, err := s.useClub()
	if err != nil {
		return err
	}
	defer done()
	return c.WithdrawInvite(ctx, inviteID)
}

// Requests returns the pending join requests found by the last refresh,
// without their safety codes: the admin must type the code the new member
// reads out (UX F5).
func (s *Service) Requests() []club.JoinRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]club.JoinRequest, 0, len(s.requests))
	for _, r := range s.requests {
		r.SafetyCode = ""
		out = append(out, r)
	}
	return out
}

func normalizeCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, code)
}

// Approve admits a requesting device if safetyCode matches the code of its
// pinned request (club.Approve compares in constant time and counts wrong
// codes). After MaxApproveAttempts wrong codes the request is rejected.
func (s *Service) Approve(ctx context.Context, deviceID, safetyCode string) error {
	_, err := s.approve(ctx, deviceID, safetyCode)
	return err
}

// approve is Approve; it also returns the approval. It writes the device's
// enrollment checkpoint as well (ADR 0005). An approval returned with an
// error means the device is admitted: its request is handled, and the next
// sync finishes what is left.
func (s *Service) approve(ctx context.Context, deviceID, safetyCode string) (*club.Approval, error) {
	eng, done, err := s.useEngine()
	if err != nil {
		return nil, err
	}
	defer done()
	ap, err := eng.Approve(ctx, deviceID, normalizeCode(safetyCode))
	// Whatever became of the approval: it may have taken missed changes first.
	if eng.TakeFilled() {
		checkpointWAL(ctx, eng, "an approval")
	}
	if ap != nil || errors.Is(err, club.ErrTooManyAttempts) {
		s.dropRequest(deviceID)
	}
	return ap, err
}

// ReleaseCheckpointCode returns the confirmation code for the new member to
// type if receipt is the one the new device shows for exactly the checkpoint
// file this device wrote (ADR 0005, section 4; club.ReleaseCheckpointCode).
func (s *Service) ReleaseCheckpointCode(ctx context.Context, deviceID, receipt string) (string, error) {
	c, done, err := s.useClub()
	if err != nil {
		return "", err
	}
	defer done()
	return c.ReleaseCheckpointCode(ctx, deviceID, receipt)
}

// ShowCheckpointCode returns a confirmation code again that a matching
// receipt released before.
func (s *Service) ShowCheckpointCode(ctx context.Context, deviceID string) (string, error) {
	c, done, err := s.useClub()
	if err != nil {
		return "", err
	}
	defer done()
	return c.ShowCheckpointCode(ctx, deviceID)
}

// Reject deletes a join request.
func (s *Service) Reject(ctx context.Context, deviceID string) error {
	c, done, err := s.useClub()
	if err != nil {
		return err
	}
	defer done()
	if err := c.RejectRequest(ctx, deviceID); err != nil {
		return err
	}
	s.dropRequest(deviceID)
	return nil
}

func (s *Service) dropRequest(deviceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.requests[:0]
	for _, r := range s.requests {
		if r.DeviceID != deviceID {
			out = append(out, r)
		}
	}
	s.requests = out
}

// DeviceInfo is one device of the ACL (UX F6).
type DeviceInfo struct {
	DeviceID   string
	Person     string
	DeviceName string
	Role       string
	Active     bool
	Me         bool
	AddedIn    uint64
	// FormerWrite are the scopes the device could write earlier, but not now:
	// removing it loses all it wrote there (acl.FormerWrite). Only Devices sets
	// it; it is nil elsewhere.
	FormerWrite []db.Scope
	// Unknown are the scopes the device can write now whose changes this device
	// has not read completely: removing it can lose some (club.UnknownScopes).
	// Set for the same devices as FormerWrite.
	Unknown club.UnknownScopes
}

// Devices lists the devices of the current ACL, active ones first, grouped
// by person.
func (s *Service) Devices(ctx context.Context) ([]DeviceInfo, error) {
	c, err := s.openClub()
	if err != nil {
		return nil, err
	}
	chain := c.Chain()
	if len(chain) == 0 {
		return []DeviceInfo{}, nil
	}
	head := chain[len(chain)-1].ACL
	out := deviceInfos(head, c.Device().ID)
	for i := range out {
		d := &out[i]
		d.FormerWrite = append([]db.Scope{}, acl.FormerWrite(chain, d.DeviceID)...)
		d.Unknown = club.UnknownScopes{Unknown: []db.Scope{}, Unreadable: []db.Scope{}, Stopped: []db.Scope{}}
		if d.Me {
			continue // it cannot be removed here
		}
		unknown, err := c.UnknownScopes(ctx, head, d.DeviceID)
		if err != nil {
			return nil, err
		}
		d.Unknown.Unknown = append(d.Unknown.Unknown, unknown.Unknown...)
		d.Unknown.Unreadable = append(d.Unknown.Unreadable, unknown.Unreadable...)
		d.Unknown.Stopped = append(d.Unknown.Stopped, unknown.Stopped...)
	}
	return out, nil
}

// deviceInfos lists the devices of a, active ones first, grouped by person,
// for the device me.
func deviceInfos(a *acl.ACL, me string) []DeviceInfo {
	out := make([]DeviceInfo, 0, len(a.Devices))
	for _, d := range a.Devices {
		out = append(out, DeviceInfo{
			DeviceID: d.DeviceID, Person: d.Person, DeviceName: d.DeviceName, Role: d.Role,
			Active: d.Active(), Me: d.DeviceID == me, AddedIn: d.AddedIn,
		})
	}
	slices.SortStableFunc(out, compareDevices)
	return out
}

// compareDevices orders devices: active ones first, then by person and name.
func compareDevices(a, b DeviceInfo) int {
	if a.Active != b.Active {
		if a.Active {
			return -1
		}
		return 1
	}
	return cmp.Or(strings.Compare(a.Person, b.Person), strings.Compare(a.DeviceName, b.DeviceName))
}

// Roles returns the roles of the current ACL, or the default roles before
// the device is a member.
func (s *Service) Roles() map[string]acl.Role {
	if c, err := s.openClub(); err == nil && c.Head() != nil {
		return c.Head().Roles
	}
	return acl.DefaultRoles()
}

// ChangeRole gives another device a new role (UX F6).
func (s *Service) ChangeRole(ctx context.Context, deviceID, role string) error {
	c, done, err := s.useClub()
	if err != nil {
		return err
	}
	defer done()
	if deviceID == c.Device().ID {
		return ErrOwnDevice
	}
	_, err = c.ChangeRole(ctx, deviceID, role)
	return err
}

// Revoke removes another device (UX F6). The cutoff is computed by the club
// from the streams this device accepted. agreed names the scopes the person was
// shown and accepted a loss in (club.AcceptLost, club.AcceptUnknown); if
// another one is affected, Revoke fails with a *club.ChangeLossError and writes
// nothing.
func (s *Service) Revoke(ctx context.Context, deviceID string, agreed ...club.RevokeOption) error {
	c, done, err := s.useClub()
	if err != nil {
		return err
	}
	defer done()
	if deviceID == c.Device().ID {
		return ErrOwnDevice
	}
	_, err = c.Revoke(ctx, deviceID, nil, agreed...)
	return err
}
