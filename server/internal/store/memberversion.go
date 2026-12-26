package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"slices"
	"strconv"
)

// ErrMemberChanged is returned when a member no longer has the state a write
// was made for. Nothing is written then.
var ErrMemberChanged = errors.New("member was changed in the meantime")

// MemberParts names the parts of a member that not every login may see.
type MemberParts struct{ Contact, Bank bool }

// covers reports whether p has every part of q.
func (p MemberParts) covers(q MemberParts) bool {
	return (p.Contact || !q.Contact) && (p.Bank || !q.Bank)
}

// MemberVersion is the state of a member a write was made for.
type MemberVersion struct {
	// Token is what Member.VersionToken returned for the state.
	Token string
	// Visible are the parts the login may see now. A token that covers another
	// one never fits: the answer would tell whether a guessed IBAN or address
	// is the stored one.
	Visible MemberParts
}

// versionHash makes a version token out of the values of a record.
type versionHash struct{ hash.Hash }

func newVersionHash() versionHash { return versionHash{sha256.New()} }

func (h versionHash) add(text string) { fmt.Fprintf(h, "%d:%s,", len(text), text) }

func (h versionHash) values(list ...sql.NullString) {
	h.add(strconv.Itoa(len(list)))
	for _, v := range list {
		h.add(strconv.FormatBool(v.Valid))
		h.add(v.String)
	}
}

// ids adds a set of ids; their order does not count. It sorts the list.
func (h versionHash) ids(list []string) {
	slices.Sort(list)
	h.add(strconv.Itoa(len(list)))
	for _, id := range list {
		h.add(id)
	}
}

func (h versionHash) token() string { return hex.EncodeToString(h.Sum(nil)) }

// VersionToken identifies the state of the member as a login sees it. It
// changes when any field an update of the member writes changes, and only then,
// but it does not depend in any way on the parts that are not in visible.
//
// The token has to be treated like the parts it covers: who has it can check a
// guessed IBAN or address against it. It goes only to logins that may see them,
// never into a log or an export.
//
// It is made of the stored values, not of the ones read from them: an
// unreadable date reads as none.
func (m Member) VersionToken(visible MemberParts) string {
	h := newVersionHash()
	h.add(strconv.FormatBool(visible.Contact))
	h.add(strconv.FormatBool(visible.Bank))
	h.add(m.ID)
	h.add(strconv.Itoa(m.Number))
	h.add(m.FirstName)
	h.add(m.LastName)
	h.values(m.stored...)
	for _, links := range [][]NamedEntity{m.Roles, m.Groups, m.Sections} {
		// Names are not unique, so their order is not stable. A new name of a
		// role is no change of its members.
		ids := make([]string, len(links))
		for i, l := range links {
			ids[i] = l.ID
		}
		h.ids(ids)
	}
	if visible.Contact {
		h.values(m.storedContact...)
	}
	if visible.Bank {
		h.values(m.storedBank...)
	}
	return h.token()
}

// checkMemberVersion returns ErrMemberChanged when member id is not in the
// state want, and ErrNotFound when it is not live. It has to run in the
// transaction of the write, before anything is written. changes are the
// parts the write sets: that takes a token that covers them.
func checkMemberVersion(w *writer, id string, want MemberVersion, changes MemberParts) error {
	m, err := loadMember(w.ctx, w.Tx, id)
	if err != nil {
		return err
	}
	// The login may see more now than when it loaded the member.
	for _, loaded := range []MemberParts{{Contact: true, Bank: true}, {Contact: true}, {Bank: true}, {}} {
		if want.Visible.covers(loaded) && loaded.covers(changes) && want.Token == m.VersionToken(loaded) {
			return nil
		}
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
