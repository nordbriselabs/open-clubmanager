package collab

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"

	"github.com/nordbriselabs/open-clubmanager/server/internal/atomicfile"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
)

// EarlierKeys are the key files of earlier entries of this computer in the
// club, encrypted anew for a password change (§5.1).
//
// They are prepared before the new password is stored and replaced after it.
// Until then every file fits the old password, so a change that is undone or
// cut off has nothing to put back. As the slow part is done before, the files
// follow the stored password within moments.
type EarlierKeys struct {
	files  []earlierFile
	failed int
	// afterRewrap is Service.afterRewrap.
	afterRewrap func()
}

// earlierFile is a key file, its content now and the one for the new password.
type earlierFile struct {
	id, path     string
	former, next []byte
}

// PrepareEarlierKeys encrypts the keys of earlier entries for newPassphrase.
// It writes nothing. What fails is logged and counted by Replace: it is no
// reason to refuse the new password.
//
// Earlier entries are the devices of the access list, removed ones included,
// whose key file is on this computer. Files of other devices may belong to
// another club and stay as they are, as do those the old password does not
// open. The caller holds the lock of the password changes, under which alone
// key files are written, until Replace has returned.
func (s *Service) PrepareEarlierKeys(ctx context.Context, oldPassphrase, newPassphrase string) *EarlierKeys {
	s.mu.Lock()
	out := &EarlierKeys{afterRewrap: s.afterRewrap}
	conn, err := s.current()
	if err != nil {
		s.mu.Unlock()
		if !errors.Is(err, ErrNoDatabase) {
			out.fail("", err)
		}
		return out
	}
	ids, err := earlierEntries(ctx, conn)
	from, to := s.keyStore(oldPassphrase), s.keyStore(newPassphrase)
	// Every file takes seconds; the collaboration goes on meanwhile.
	s.mu.Unlock()
	if err != nil {
		out.fail("", fmt.Errorf("read the access list: %w", err))
	}
	for _, id := range ids {
		f, err := prepareEarlier(from, to, id)
		if err != nil {
			out.fail(id, err)
		} else if f != nil {
			out.files = append(out.files, *f)
		}
	}
	return out
}

func (e *EarlierKeys) fail(id string, err error) {
	e.failed++
	log.Printf("collab: re-encrypt the keys of the earlier entry %q: %v", id, withoutPath(err))
}

// Replace writes the prepared files, each atomically, and reads them back. It
// is called once the new password is stored. It returns how many files could
// not be moved; the old password may still open them.
func (e *EarlierKeys) Replace() (failed int) {
	for _, f := range e.files {
		if err := e.replace(f); err != nil {
			e.fail(f.id, err)
		}
	}
	return e.failed
}

// earlierEntries returns the ids in the newest accepted access list, which
// names every device the club ever had, without the current id of this device.
func earlierEntries(ctx context.Context, conn *sql.DB) ([]string, error) {
	var body []byte
	var current sql.NullString
	err := conn.QueryRowContext(ctx, `SELECT body, (SELECT device_id FROM sync_device WHERE id = 1)
		FROM sync_acl ORDER BY version DESC LIMIT 1`).Scan(&body, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list struct {
		Devices []struct {
			DeviceID string `json:"device_id"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	var ids []string
	for _, d := range list.Devices {
		if d.DeviceID != current.String {
			ids = append(ids, d.DeviceID)
		}
	}
	return ids, nil
}

// prepareEarlier returns the new content of the key file of the device id, or
// nil if there is no file or from does not open it. The content is checked: to
// opens it, and it holds the same keys.
func prepareEarlier(from, to *identity.PassphraseFileStore, id string) (*earlierFile, error) {
	f := &earlierFile{id: id, path: from.Path(id)}
	var err error
	if f.former, err = os.ReadFile(f.path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	k, err := from.Open(f.former)
	if errors.Is(err, identity.ErrWrongPassphrase) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dev := identity.NewDevice(k)
	defer dev.Wipe()
	if dev.ID != id {
		return nil, errors.New("the file holds the keys of another device")
	}
	if f.next, err = to.Seal(dev); err != nil {
		return nil, err
	}
	if k, err = to.Open(f.next); err != nil {
		return nil, err
	}
	stored := identity.NewDevice(k)
	defer stored.Wipe()
	if stored.ID != dev.ID || stored.AgeRecipient() != dev.AgeRecipient() {
		return nil, errors.New("the new content holds other keys")
	}
	return f, nil
}

// replace writes f. If the file does not hold the new content afterwards, the
// former one is put back.
func (e *EarlierKeys) replace(f earlierFile) error {
	if now, err := os.ReadFile(f.path); err != nil {
		return err
	} else if !bytes.Equal(now, f.former) {
		return errors.New("the file has changed in the meantime")
	}
	if err := atomicfile.WriteFile(f.path, f.next); err != nil {
		return err // the former file is untouched
	}
	if e.afterRewrap != nil {
		e.afterRewrap()
	}
	err := holds(f.path, f.next)
	if err == nil {
		return nil
	}
	if rerr := atomicfile.WriteFile(f.path, f.former); rerr != nil {
		return fmt.Errorf("read the new file: %v; restore the former one: %v", withoutPath(err), withoutPath(rerr))
	}
	if rerr := holds(f.path, f.former); rerr != nil {
		return fmt.Errorf("read the new file: %v; read the restored one: %v", withoutPath(err), withoutPath(rerr))
	}
	return fmt.Errorf("read the new file, the former one is back: %w", withoutPath(err))
}

// holds checks that the file at path has the content want.
func holds(path string, want []byte) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, want) {
		return errors.New("it has another content")
	}
	return nil
}
