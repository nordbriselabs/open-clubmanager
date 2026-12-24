package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Ensure returns this installation's device identity, creating it on first
// use (see Replace). Starting or entering a club takes Replace instead.
func Ensure(ctx context.Context, conn *sql.DB, ks KeyStore) (*Device, error) {
	d, err := Load(ctx, conn, ks)
	if errors.Is(err, ErrNoIdentity) {
		return Replace(ctx, conn, ks)
	}
	return d, err
}

// ErrIdentityInUse is returned by Replace while the database holds a club: it
// knows the device by its identity.
var ErrIdentityInUse = errors.New("identity: the device identity belongs to a club")

// Replace gives this installation a new device identity (§5.1), on a device
// without a club only (ErrIdentityInUse). The database may be a copy from
// before its identity was used in a club, and then lacks the state of the
// streams written with it, so an identity is never taken into another club.
//
// The new private keys are stored with ks and read back before the database
// names them. Device id, key references and the field clocks of this device
// (its former id, or NULL from before it had one, see migration 00002) change
// in one transaction; on an error the former identity stays. Its keys are kept
// in ks, as another database may still use them, and so is the local clock.
func Replace(ctx context.Context, conn *sql.DB, ks KeyStore) (*Device, error) {
	k, err := Generate()
	if err != nil {
		return nil, err
	}
	d := NewDevice(k)
	ref, err := storeKeys(ks, d)
	if err != nil {
		d.Wipe()
		return nil, fmt.Errorf("identity: store device keys: %w", err)
	}
	if err := setIdentity(ctx, conn, d, ref); err != nil {
		d.Wipe()
		return nil, err
	}
	return d, nil
}

// storeKeys saves the keys of d and checks that they can be read again.
func storeKeys(ks KeyStore, d *Device) (ref string, err error) {
	if ref, err = ks.Save(d); err != nil {
		return "", err
	}
	k, err := ks.Load(ref)
	if err != nil {
		return "", err
	}
	stored := NewDevice(k)
	defer stored.Wipe()
	if stored.ID != d.ID || stored.AgeRecipient() != d.AgeRecipient() {
		return "", errors.New("the stored keys are not the new ones")
	}
	return ref, nil
}

func setIdentity(ctx context.Context, conn *sql.DB, d *Device, ref string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var former sql.NullString
	var inUse bool
	if err := tx.QueryRowContext(ctx,
		`SELECT device_id, EXISTS (SELECT 1 FROM sync_club) FROM sync_device WHERE id = 1`).Scan(&former, &inUse); err != nil {
		return err
	}
	if inUse {
		return ErrIdentityInUse
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE sync_device SET device_id = ?, sign_key_ref = ?, enc_key_ref = ?, sign_pub = ?, age_recipient = ? WHERE id = 1`,
		d.ID, ref, ref, d.SignPubB64(), d.AgeRecipient()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE sync_field_clock SET device_id = ? WHERE device_id IS NULL OR device_id = ?`, d.ID, former); err != nil {
		return err
	}
	return tx.Commit()
}

// ErrNoIdentity is returned by Load before the device identity exists.
var ErrNoIdentity = errors.New("identity: device identity not created yet")

// Load returns the existing device identity.
func Load(ctx context.Context, conn *sql.DB, ks KeyStore) (*Device, error) {
	var id, ref sql.NullString
	if err := conn.QueryRowContext(ctx,
		`SELECT device_id, sign_key_ref FROM sync_device WHERE id = 1`).Scan(&id, &ref); err != nil {
		return nil, err
	}
	if !id.Valid {
		return nil, ErrNoIdentity
	}
	k, err := ks.Load(ref.String)
	if err != nil {
		return nil, err
	}
	d := NewDevice(k)
	if d.ID != id.String {
		return nil, fmt.Errorf("identity: stored keys belong to %s, not %s", d.ID, id.String)
	}
	return d, nil
}
