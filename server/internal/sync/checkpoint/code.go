package checkpoint

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"strings"
)

// Domain separation labels of ADR 0005, section 4.
const (
	codeLabel    = "ocm.checkpoint-code.v1\x00"
	receiptLabel = "ocm.checkpoint-receipt.v1\x00"

	// CodeDigits and ReceiptDigits are the lengths of the two values.
	CodeDigits    = 8
	ReceiptDigits = 4
)

// Code returns the confirmation code of a framed plaintext (including its
// signature) as eight digits:
//
//	u32be(SHA-256("ocm.checkpoint-code.v1\0" || plaintext)[0:4]) mod 100,000,000
func Code(plaintext []byte) string {
	h := sha256.New()
	h.Write([]byte(codeLabel))
	h.Write(plaintext)
	sum := h.Sum(nil)
	return fmt.Sprintf("%08d", binary.BigEndian.Uint32(sum[:4])%100_000_000)
}

// FormatCode shows an eight-digit code in two groups, e.g. "0731-4402".
func FormatCode(code string) string {
	if len(code) != CodeDigits {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// Receipt returns the receipt of the exact ciphertext bytes as four digits:
//
//	u16be(SHA-256("ocm.checkpoint-receipt.v1\0" || ciphertext)[0:2]) mod 10,000
func Receipt(ciphertext []byte) string {
	h := sha256.New()
	h.Write([]byte(receiptLabel))
	h.Write(ciphertext)
	sum := h.Sum(nil)
	return fmt.Sprintf("%04d", binary.BigEndian.Uint16(sum[:2])%10_000)
}

// MatchCode reports whether typed is the confirmation code want. Spaces and
// hyphens in typed are ignored, so "0731-4402" and "0731 4402" match
// "07314402". The digits are compared in constant time.
func MatchCode(want, typed string) bool { return match(want, typed, CodeDigits) }

// MatchReceipt reports whether typed is the receipt want, like MatchCode.
func MatchReceipt(want, typed string) bool { return match(want, typed, ReceiptDigits) }

func match(want, typed string, n int) bool {
	got := strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, typed)
	if len(want) != n || !digits(want) || len(got) != n || !digits(got) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
