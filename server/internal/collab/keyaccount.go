package collab

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/atomicfile"
)

// Which local account opens the device keys, so that the app can name it while
// they are locked. The id of the account is kept in a small file next to the
// key file. It protects nothing: the key file alone decides which password
// opens the keys. Without the file, as before this was recorded, the account
// is unknown until its next login.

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

// keyAccount returns the id of the account that opens the keys of the device,
// or "" if it is unknown.
func (s *Service) keyAccount(deviceID string) string {
	path := s.accountFile(deviceID)
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("collab: read which account opens the device keys: %v", err)
		}
		return ""
	}
	return strings.TrimSpace(string(data))
}

// rememberKeyAccount records that the password of the account of ctx opens the
// keys of the device. A failure only means that the app cannot name it.
func (s *Service) rememberKeyAccount(ctx context.Context, deviceID string) {
	account, _ := ctx.Value(accountKey{}).(string)
	path := s.accountFile(deviceID)
	if account == "" || path == "" || s.keyAccount(deviceID) == account {
		return
	}
	if err := atomicfile.WriteFile(path, []byte(account+"\n")); err != nil {
		log.Printf("collab: record which account opens the device keys: %v", err)
	}
}

// forgetKeyAccount drops the record if it names the account of ctx, whose
// password does not open the keys (any more), e.g. after a password reset.
func (s *Service) forgetKeyAccount(ctx context.Context, deviceID string) {
	account, _ := ctx.Value(accountKey{}).(string)
	if account == "" || s.keyAccount(deviceID) != account {
		return
	}
	if err := os.Remove(s.accountFile(deviceID)); err != nil {
		log.Printf("collab: drop which account opens the device keys: %v", err)
	}
}
