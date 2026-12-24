package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// ErrMemberChanged is returned when a member no longer has the state a write
// was made for. Nothing is written then.
var ErrMemberChanged = errors.New("member was changed in the meantime")

// MemberVersion is the state of a member a write was made for.
type MemberVersion struct {
	// Token is what Member.VersionToken returned for the state.
	Token string
	// Bank says whether the login may see bank data now. Without it, a token
	// that covers bank data never fits: the answer would tell whether a guessed
	// IBAN is the stored one.
	Bank bool
}

// VersionToken identifies the state of the member as a login sees it, with or
// without the bank details. It changes when any field an update of the member
// writes changes, and only then. Without withBank it does not depend on the
// bank details in any way.
//
// It is made of the stored values, not of the ones read from them: an
// unreadable date reads as none.
func (m Member) VersionToken(withBank bool) string {
	h := sha256.New()
	add := func(text string) { fmt.Fprintf(h, "%d:%s,", len(text), text) }
	values := func(list []sql.NullString) {
		add(strconv.Itoa(len(list)))
		for _, v := range list {
			add(strconv.FormatBool(v.Valid))
			add(v.String)
		}
	}
	add(strconv.FormatBool(withBank))
	add(m.ID)
	add(strconv.Itoa(m.Number))
	add(m.FirstName)
	add(m.LastName)
	values(m.stored)
	for _, links := range [][]NamedEntity{m.Roles, m.Groups, m.Sections} {
		// Names are not unique, so their order is not stable. A new name of a
		// role is no change of its members.
		ids := make([]string, len(links))
		for i, l := range links {
			ids[i] = l.ID
		}
		slices.Sort(ids)
		add(strconv.Itoa(len(ids)))
		for _, id := range ids {
			add(id)
		}
	}
	if withBank {
		values(m.storedBank)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// checkMemberVersion returns ErrMemberChanged when member id is not in the
// state want, and ErrNotFound when it is not live. It has to run in the
// transaction of the write, before anything is written. changesBank says
// whether the write sets bank details: that takes a token that covers them.
func checkMemberVersion(w *writer, id string, want MemberVersion, changesBank bool) error {
	m, err := loadMember(w.ctx, w.Tx, id)
	if err != nil {
		return err
	}
	switch {
	case want.Bank && want.Token == m.VersionToken(true):
		return nil
	case (!want.Bank || !changesBank) && want.Token == m.VersionToken(false):
		return nil
	}
	return ErrMemberChanged
}

// loadMember returns a live member with its links.
func loadMember(ctx context.Context, q interface {
	queryer
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, id string) (Member, error) {
	m, err := scanMember(q.QueryRowContext(ctx, memberSelect+` AND m.id = ?`, id))
	if err != nil {
		return m, err
	}
	list := []Member{m}
	if err := loadMemberLinks(ctx, q, list); err != nil {
		return m, err
	}
	return list[0], nil
}
