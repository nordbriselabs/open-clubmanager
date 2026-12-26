package collab

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/atomicfile"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
)

// Which local account opens the device keys, so that the app can name it while
// they are locked, and ask before it is deleted (KeyLoss). The id of the
// account is kept in a small file next to the key file. It protects nothing and
// gives no rights: the key file alone decides which password opens the keys.
// Without the file, as before this was recorded, the account is unknown until
// its next login.

type accountKey struct{}

// WithAccount names the local account whose login password is given to the
// service with ctx. Without it nothing is recorded.
func WithAccount(ctx context.Context, accountID string) context.Context {
	return context.WithValue(ctx, accountKey{}, accountID)
}

// deviceID returns the id of the device identity in conn, or "" if there is
// none or it cannot be read.
func deviceID(ctx context.Context, conn *sql.DB) string {
	var id sql.NullString
	if err := conn.QueryRowContext(ctx, `SELECT device_id FROM sync_device WHERE id = 1`).Scan(&id); err != nil {
		return ""
	}
	return id.String
}

// accountFile is the file for the device with id deviceID, or "" if the id
// cannot be part of a file name.
func (s *Service) accountFile(deviceID string) string {
	name := "device-" + deviceID + ".account"
	if deviceID == "" || name != filepath.Base(name) {
		return ""
	}
	return filepath.Join(s.keyStore("").Dir, name)
}

// withoutPath returns err without the paths a file operation adds: they may
// contain the user's name.
func withoutPath(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return err
}

// logAccount logs that the file could not be used, but not the same failure
// again: the status is requested every few seconds. Callers hold s.mu.
func (s *Service) logAccount(what string, err error) {
	msg := what + " which account opens the device keys: " + withoutPath(err).Error()
	if msg != s.accountLogged {
		s.accountLogged = msg
		log.Printf("collab: %s", msg)
	}
}

// keyAccount returns the id of the account that opens the keys of the device,
// or "" if it is unknown. Callers hold s.mu.
func (s *Service) keyAccount(deviceID string) string {
	path := s.accountFile(deviceID)
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.logAccount("read", err)
		}
		return ""
	}
	return strings.TrimSpace(string(data))
}

// rememberKeyAccount records that the password of the account of ctx opens the
// keys of the device. A failure only means that the app cannot name it.
// Callers hold s.mu.
func (s *Service) rememberKeyAccount(ctx context.Context, deviceID string) {
	account, _ := ctx.Value(accountKey{}).(string)
	path := s.accountFile(deviceID)
	if account == "" || path == "" || s.keyAccount(deviceID) == account {
		return
	}
	if err := atomicfile.WriteFile(path, []byte(account+"\n")); err != nil {
		s.logAccount("record", err)
		// An unknown account is better than the wrong one: KeyLoss would let
		// the right one be deleted without a question.
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.logAccount("forget", err)
		}
	}
}

// forgetKeyAccount drops the record if it names the account of ctx, whose
// password does not open the keys (any more), e.g. after a password reset.
// Callers hold s.mu.
func (s *Service) forgetKeyAccount(ctx context.Context, deviceID string) {
	account, _ := ctx.Value(accountKey{}).(string)
	if account == "" || s.keyAccount(deviceID) != account {
		return
	}
	if err := os.Remove(s.accountFile(deviceID)); err != nil {
		s.logAccount("forget", err)
	}
}

// KeyLoss is what a person has to know before a local account is deleted
// whose password may be the only one that opens the device keys.
type KeyLoss struct {
	// AccountKnown: the account is recorded as the one that opens the keys.
	// Otherwise it is unknown which one does.
	AccountKnown bool
	// Locked: the keys are not open, so TakeOverKeys cannot save them.
	Locked bool
	// Mode is Status.Mode.
	Mode string
	// Unsent is the number of changes made here that are not in the storage
	// location yet, including those in files that wait for their upload.
	Unsent int
}

// unsentChanges counts the changes in the outbox, apart from entries with nothing
// left to send (replica.OutboxEmpty), and those in own segments
// that are written but not uploaded.
const unsentChanges = `SELECT (SELECT COUNT(*) FROM sync_outbox WHERE taken_back != 3) + (SELECT COUNT(*) FROM sync_history h
	WHERE h.device_id = (SELECT device_id FROM sync_device WHERE id = 1) AND EXISTS (SELECT 1 FROM sync_uploads u
		WHERE u.path = 'segments/' || h.device_id || '/' || h.scope || '/' || printf('%012d', h.seq) || '.seg'))`

// KeyLoss reports what is at stake if the local account accountID is deleted.
// It returns nil if that is nothing: this device has no club, neither
// pending nor in use, or another account, which exists, is recorded as the one
// that opens the keys. exists reports whether a local account does.
func (s *Service) KeyLoss(ctx context.Context, accountID string, exists func(id string) bool) (*KeyLoss, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn, err := s.current()
	if err != nil {
		return nil, err
	}
	loss := &KeyLoss{Locked: s.dev == nil}
	err = conn.QueryRowContext(ctx, `SELECT status FROM sync_club WHERE id = 1`).Scan(&loss.Mode)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	switch recorded := s.keyAccount(deviceID(ctx, conn)); {
	case recorded == accountID:
		loss.AccountKnown = true
	case recorded != "" && exists(recorded):
		return nil, nil
	}
	creating, err := club.CreationPending(ctx, conn)
	if err != nil {
		return nil, err
	}
	recovering, err := club.RecoveryPending(ctx, conn)
	if err != nil {
		return nil, err
	}
	switch {
	case creating:
		loss.Mode = ModeCreating
	case recovering:
		loss.Mode = ModeRecovering
	}
	if err := conn.QueryRowContext(ctx, unsentChanges).Scan(&loss.Unsent); err != nil {
		return nil, err
	}
	return loss, nil
}

// TakeOverKeys protects the open device keys with password, the login password
// of the account of ctx, whatever protected them before. The keys themselves
// stay the same. Afterwards only this password opens them.
//
// It fails with club.ErrNoClub without a club and with ErrLocked if the keys
// are not open; then nothing is changed. After any other error the former
// password still opens them, except for ErrKeysPassphraseUnknown: then the
// keys may be in memory only, and it should be called again before the app
// ends. It does not check whose password protected them; see KeyLoss.
func (s *Service) TakeOverKeys(ctx context.Context, password string) error {
	account, _ := ctx.Value(accountKey{}).(string)
	if password == "" || account == "" {
		return errors.New("collab: take over device keys: no password or account")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	conn, err := s.current()
	if err != nil {
		return err
	}
	if err := club.RequireNoClub(ctx, conn); err == nil {
		return club.ErrNoClub
	} else if !errors.Is(err, club.ErrAlreadyInClub) && !errors.Is(err, club.ErrRecoveryPending) && !errors.Is(err, club.ErrCreationPending) {
		return err
	}
	if s.dev == nil {
		return ErrLocked
	}
	dev, ks := s.dev, s.keyStore(password)
	var id, ref string
	if err := conn.QueryRowContext(ctx, `SELECT device_id, sign_key_ref FROM sync_device WHERE id = 1`).Scan(&id, &ref); err != nil {
		return err
	}
	if id != dev.ID || ref != ks.Ref(dev.ID) {
		// Save would write another file than the one the database names.
		return errors.New("collab: take over device keys: the open keys are not those of the database")
	}

	// The former password is not known, so the former file is kept as it is.
	// Without one the keys exist in memory only, and any file is a gain.
	path := ks.Path(dev.ID)
	former, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("collab: take over device keys: read the former file: %w", withoutPath(err))
	}
	failed := func(step string, err error) error {
		if former == nil {
			return fmt.Errorf("%w: %s: %v; there was no former file", ErrKeysPassphraseUnknown, step, withoutPath(err))
		}
		return fmt.Errorf("collab: take over device keys: %s: %w", step, withoutPath(err))
	}
	// If the app ends in between, the account is unknown, not the wrong one.
	// The record of the same account stays right whatever happens, and it is
	// needed to try again.
	recorded := s.keyAccount(dev.ID)
	if recorded != account {
		if err := os.Remove(s.accountFile(dev.ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return failed("forget the former account", err)
		}
	}
	restoreRecord := func() {
		if recorded != "" {
			s.rememberKeyAccount(WithAccount(ctx, recorded), dev.ID)
		}
	}
	if _, err := ks.Save(dev); err != nil {
		restoreRecord()
		return failed("write the new file", err)
	}
	if s.afterRewrap != nil {
		s.afterRewrap()
	}
	if err := opensKeys(ks, ref, dev); err != nil {
		if former != nil {
			if werr := atomicfile.WriteFile(path, former); werr != nil {
				return fmt.Errorf("%w: read the new file: %v; restore the former one: %v", ErrKeysPassphraseUnknown, withoutPath(err), withoutPath(werr))
			}
			restoreRecord()
		}
		return failed("read the new file", err)
	}
	s.rememberKeyAccount(ctx, dev.ID)
	return nil
}

// opensKeys checks that ks reads the keys of dev from ref.
func opensKeys(ks *identity.PassphraseFileStore, ref string, dev *identity.Device) error {
	k, err := ks.Load(ref)
	if err != nil {
		return err
	}
	stored := identity.NewDevice(k)
	defer stored.Wipe()
	if stored.ID != dev.ID || stored.AgeRecipient() != dev.AgeRecipient() {
		return errors.New("it holds other keys")
	}
	return nil
}
