package checkpoint

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"filippo.io/age"
)

// MaxFileSize is the largest checkpoint file a reader accepts: the largest
// plaintext (262,216 bytes) plus age overhead (ADR 0005, section 3).
const MaxFileSize = 300_000

// Encrypt encrypts a framed plaintext with age to exactly one X25519
// recipient: the age_recipient of the pinned join request. The result is the
// content of the checkpoint file.
func Encrypt(plaintext []byte, recipient string) ([]byte, error) {
	if len(plaintext) > MaxPlaintext {
		return nil, fmt.Errorf("checkpoint: plaintext of %d bytes exceeds %d", len(plaintext), MaxPlaintext)
	}
	r, err := age.ParseX25519Recipient(recipient)
	if err != nil {
		return nil, fmt.Errorf("checkpoint: recipient: %w", err)
	}
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, r)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plaintext); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > MaxFileSize {
		return nil, fmt.Errorf("checkpoint: file of %d bytes exceeds %d", buf.Len(), MaxFileSize)
	}
	return buf.Bytes(), nil
}

// CheckSize checks the size the transport reports before download.
func CheckSize(reported int64) error {
	if reported < 0 || reported > MaxFileSize {
		return fmt.Errorf("%w: reported size %d", ErrTooLarge, reported)
	}
	return nil
}

// ReadCiphertext checks the reported size first and then reads r, stopping
// at MaxFileSize: a file that grew beyond the limit, or a transport that
// reported a wrong size, fails with ErrTooLarge after at most MaxFileSize+1
// bytes.
func ReadCiphertext(r io.Reader, reported int64) ([]byte, error) {
	if err := CheckSize(reported); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(r, MaxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxFileSize {
		return nil, fmt.Errorf("%w: more than %d bytes", ErrTooLarge, MaxFileSize)
	}
	return b, nil
}

// Decrypt decrypts a checkpoint file with the device's own X25519 identity
// and returns the plaintext, read at most up to MaxPlaintext. The caller
// parses it with Open.
func Decrypt(ciphertext []byte, id *age.X25519Identity) ([]byte, error) {
	if len(ciphertext) > MaxFileSize {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, len(ciphertext))
	}
	if id == nil {
		return nil, errors.New("checkpoint: no identity")
	}
	r, err := age.Decrypt(bytes.NewReader(ciphertext), id)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	plain, err := io.ReadAll(io.LimitReader(r, MaxPlaintext+1))
	if err != nil {
		// A truncated or modified payload fails its authentication here.
		return nil, fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	if len(plain) > MaxPlaintext {
		return nil, fmt.Errorf("%w: plaintext exceeds %d bytes", ErrFraming, MaxPlaintext)
	}
	return plain, nil
}
