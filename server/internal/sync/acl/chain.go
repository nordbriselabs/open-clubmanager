package acl

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Candidate is an ACL file found in the sync root or in the local cache.
type Candidate struct {
	// Path is acl/<version>-<hash>.json. Its version and hash prefix must
	// match the content.
	Path string
	Raw  []byte
	Sig  []byte
	// TooLarge is set instead of Raw for a file larger than MaxFile. Like a damaged
	// one it is rejected.
	TooLarge bool
}

// Rejection explains why a candidate is not part of the accepted chain.
type Rejection struct {
	Path string
	Err  error
	// Lost is set for a valid version on a branch the root key decided
	// against (Err is ErrLostConcurrent), so its author can be told to redo
	// it.
	Lost *Version
}

// Resolution is the outcome of Resolve.
type Resolution struct {
	// Chain is the chain this device follows, version 1 first.
	Chain []*Version
	// Fork is the lowest ACL fork the root key has not decided, or nil. While
	// it is set the chain does not advance and nothing that depends on it may
	// be exchanged (§8.3).
	Fork *Fork
	// Rejected lists invalid candidates and valid ones on losing branches.
	Rejected []Rejection
	// Remember are all valid versions outside Chain, by ascending number. They have
	// to be kept locally: an undecided fork stays known when its files vanish from
	// the folder, and after the decision the sync engine judges snapshots by the
	// rights every one of them gave (§8.3). One left out would hide them. So their
	// number is not limited: an admin can sign any number, but each one was read
	// from the folder and verified already.
	Remember []*Version
}

// Fork is an ACL fork: two or more valid versions with the same prev.
type Fork struct {
	// Version is the version number the branches compete for.
	Version uint64
	// Base is the version all branches follow, their last common state, or nil
	// if they compete for version 1.
	Base *Version
	// RootConflict is set when the root key signed extensions of several
	// branches and none is higher than all others.
	RootConflict bool
	// Tips are the ends of the branches, the ones continuing this device's
	// accepted chain first, then by version (highest first) and hash.
	Tips []*Tip
}

// Tip is the end of one branch of a fork. A root-signed successor of it
// decides every fork on its branch if its version is above Rival.
type Tip struct {
	*Version
	// Accepted is set if the branch continues the chain this device accepted.
	Accepted bool
	// Line are the versions from version 1 up to this tip, Branch those from
	// the competing one on.
	Line, Branch []*Version
	// Rival is the highest root-signed version that decides for a competing
	// branch, or 0.
	Rival uint64
}

// Tip returns the tip with the given hash. With an empty hash it returns the
// tip that continues the accepted chain, if there is exactly one.
func (f *Fork) Tip(hash string) *Tip {
	var own *Tip
	for _, t := range f.Tips {
		switch {
		case hash != "":
			if t.Hash() == hash {
				return t
			}
		case t.Accepted && own != nil:
			return nil
		case t.Accepted:
			own = t
		}
	}
	return own
}

// node is a valid ACL version in the tree of all valid versions.
type node struct {
	v        *Version
	parent   *node
	children []*node // by the part of the hash in the file name
	// root is the highest root-signed version below this node (not the node
	// itself), or nil.
	root *node
}

func (n *node) rootVersion() uint64 {
	if n.root == nil {
		return 0
	}
	return n.root.v.ACL.Version
}

// next returns the child the chain continues with. A single child does; of
// competing ones only the child whose descendants hold the highest
// root-signed version (§8.3). A root-signed version among the competitors
// decides nothing itself. open is set if the root key has not decided.
func (n *node) next() (child *node, open bool) {
	if len(n.children) == 1 {
		return n.children[0], false
	}
	var best uint64
	for _, c := range n.children {
		switch r := c.rootVersion(); {
		case r > best:
			best, child = r, c
		case r == best:
			child = nil
		}
	}
	return child, child == nil && len(n.children) > 0
}

// line returns the nodes from version 1 to n.
func (n *node) line() []*node {
	var out []*node
	for ; n != nil && n.v != nil; n = n.parent {
		out = append(out, n)
	}
	slices.Reverse(out)
	return out
}

// Folder are ACL files that are read one at a time, when it is their turn to be checked.
type Folder struct {
	// Paths are the names of the files, each once.
	Paths []string
	// Read returns the file with one of these names, or nil if it cannot be a candidate
	// now. An error ends ResolveFolder.
	Read func(path string) (*Candidate, error)
}

// buildTree verifies the files of the folder and the candidates, each against the version
// its prev names, and returns the virtual parent of version 1 and all valid versions by
// hash. Every file is verified once per distinct signature, whatever copies there are. A
// copy with a broken signature does not hide an intact one of the same version.
//
// The names say the version, so the files are checked in ascending order: the version a
// file follows was checked before it. So nothing of an invalid file has to be kept but its
// name and the reason.
func buildTree(g *Genesis, folder Folder, cands []Candidate) (*node, map[[32]byte]*node, []Rejection, error) {
	type file struct {
		path   string
		name   layout.Entry
		loaded *Candidate // nil for a file of the folder
	}
	var rejected []Rejection
	var files []file
	add := func(path string, loaded *Candidate) {
		if e, ok := layout.Parse(path); ok && e.Kind == layout.KindACL {
			files = append(files, file{path, e, loaded})
		} else {
			rejected = append(rejected, Rejection{Path: path, Err: fmt.Errorf("%w: file name", ErrMalformed)})
		}
	}
	for _, p := range folder.Paths {
		add(p, nil)
	}
	for i := range cands {
		add(cands[i].Path, &cands[i])
	}
	slices.SortStableFunc(files, func(a, b file) int {
		return cmp.Or(cmp.Compare(a.name.Version, b.name.Version), cmp.Compare(a.name.HashPrefix, b.name.HashPrefix))
	})

	type key struct {
		version  uint64
		sum, sig [32]byte
	}
	seen := map[key]bool{}
	genesis := &node{}
	valid := map[[32]byte]*node{}
	for _, f := range files {
		c, n := f.loaded, f.name.Version
		if c == nil {
			var err error
			if c, err = folder.Read(f.path); err != nil {
				return nil, nil, nil, err
			}
			if c == nil {
				continue
			}
		}
		if c.TooLarge {
			rejected = append(rejected, Rejection{Path: f.path, Err: ErrTooLarge})
			continue
		}
		sum := sha256.Sum256(c.Raw)
		if layout.ACLHashPrefix(sum) != f.name.HashPrefix {
			rejected = append(rejected, Rejection{Path: f.path, Err: fmt.Errorf("%w: hash in file name does not match content", ErrMalformed)})
			continue
		}
		k := key{n, sum, sha256.Sum256(c.Sig)}
		if seen[k] {
			continue
		}
		seen[k] = true
		if have := valid[sum]; have != nil && have.v.ACL.Version == n {
			continue
		}
		parent, err := parentOf(genesis, valid, c.Raw, n)
		var v *Version
		if err == nil {
			v, err = Verify(g, parent.v, c.Raw, c.Sig)
		}
		if err == nil && v.ACL.Version != n {
			err = fmt.Errorf("%w: version in file name does not match content", ErrMalformed)
		}
		if err != nil {
			rejected = append(rejected, Rejection{Path: f.path, Err: shortened(err)})
			continue
		}
		child := &node{v: v, parent: parent}
		valid[sum] = child
		parent.children = append(parent.children, child)
		if v.Author == AuthorRoot {
			// Versions are added in ascending order, so this one is the
			// highest so far below each of its ancestors.
			for a := parent; a != nil; a = a.parent {
				if a.rootVersion() < n {
					a.root = child
				}
			}
		}
	}
	return genesis, valid, rejected, nil
}

// maxReason is the length in bytes from which the text of a Rejection is cut.
const maxReason = 300

// shortened returns err with about maxReason bytes of text at most. An error can quote a
// name from the file that is as long as the file. errors.Is still finds the rule of §8.2
// it wraps.
func shortened(err error) error {
	text := err.Error()
	if len(text) <= maxReason {
		return err
	}
	rule := errors.Unwrap(err)
	for rule != nil && len(rule.Error()) > maxReason {
		rule = errors.Unwrap(rule)
	}
	// A copy: a part of the string would keep all of it in memory.
	return &shortError{strings.ToValidUTF8(strings.Clone(text[:maxReason]), "") + "…", rule}
}

type shortError struct {
	text string
	rule error
}

func (e *shortError) Error() string { return e.text }
func (e *shortError) Unwrap() error { return e.rule }

// parentOf returns the valid version n-1 that raw names in prev. Verify
// checks the content strictly; this only finds what to check it against.
func parentOf(genesis *node, valid map[[32]byte]*node, raw []byte, n uint64) (*node, error) {
	if n == 1 {
		return genesis, nil
	}
	var link struct {
		Prev *string `json:"prev"`
	}
	if err := json.Unmarshal(raw, &link); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if link.Prev != nil {
		if sum, err := wire.ParseHash(*link.Prev); err == nil {
			p := valid[sum]
			if p == nil {
				return nil, fmt.Errorf("%w: no valid version %d", ErrMissingPrev, n-1)
			}
			if p.v.ACL.Version == n-1 {
				return p, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: no valid version %d", ErrBadPrev, n-1)
}

// Resolve builds the chain this device follows from genesis (§8.3, §8.4).
// accepted is the hash of the newest version the device accepted before, or
// nil.
//
// Starting at version 1 the chain continues with the only valid successor.
// Where several valid versions have the same prev, only the root key
// decides (node.next): without a decision the chain ends before the fork,
// whatever arrived first and whatever the hashes are. A device that already
// accepted versions beyond that point keeps exactly those. It leaves them
// only for a branch a root-signed version decided for; otherwise the
// accepted chain only grows. If the accepted version cannot be verified from
// cands, Resolve fails with ErrRollback.
//
// The result does not depend on the order of cands.
func Resolve(g *Genesis, cands []Candidate, accepted *[32]byte) (*Resolution, error) {
	return ResolveFolder(g, Folder{}, cands, accepted)
}

// ResolveFolder is Resolve for the files of a folder together with cands. However many
// files there are, it has at most one of them in memory besides the valid versions.
func ResolveFolder(g *Genesis, folder Folder, cands []Candidate, accepted *[32]byte) (*Resolution, error) {
	genesis, valid, rejected, err := buildTree(g, folder, cands)
	if err != nil {
		return nil, err
	}
	var line []*node // the accepted chain
	if accepted != nil {
		head := valid[*accepted]
		if head == nil {
			return nil, fmt.Errorf("%w: the accepted version %s is missing", ErrRollback, wire.FormatHash(*accepted))
		}
		line = head.line()
	}

	end, open := genesis, false
	for {
		var child *node
		if child, open = end.next(); child == nil {
			break
		}
		end = child
	}
	decided := end.line()
	chain := decided
	// The first version in which decided differs from the accepted chain.
	i := 0
	for i < len(line) && i < len(decided) && line[i] == decided[i] {
		i++
	}
	if open && i < len(line) && !slices.ContainsFunc(decided[min(i+1, len(decided)):], func(n *node) bool { return n.v.Author == AuthorRoot }) {
		// Undecided at end, without a root-signed version after the point
		// where the two part (one at that point decides nothing): keep what
		// was accepted.
		chain = line
	}

	res := &Resolution{Rejected: rejected}
	in := map[*node]bool{}
	for _, n := range chain {
		res.Chain = append(res.Chain, n.v)
		in[n] = true
	}
	contested := map[*node]bool{}
	if open {
		res.Fork = newFork(end, line)
		for n := range below(end) {
			contested[n] = true
		}
	}
	for _, n := range decided {
		contested[n] = true // before the fork, not lost
	}
	var lost []*node
	for _, n := range valid {
		if !in[n] && !contested[n] {
			lost = append(lost, n)
		}
	}
	slices.SortFunc(lost, func(a, b *node) int { return compare(a.v, b.v) })
	for _, n := range lost {
		res.Rejected = append(res.Rejected, Rejection{Path: n.v.Path(), Err: ErrLostConcurrent, Lost: n.v})
	}
	for _, n := range valid {
		if !in[n] {
			res.Remember = append(res.Remember, n.v)
		}
	}
	slices.SortFunc(res.Remember, func(a, b *Version) int { return compare(b, a) })
	return res, nil
}

// compare orders versions by number, highest first, then by hash.
func compare(a, b *Version) int {
	if a.ACL.Version != b.ACL.Version {
		if a.ACL.Version > b.ACL.Version {
			return -1
		}
		return 1
	}
	return bytes.Compare(a.Sum[:], b.Sum[:])
}

// below yields every node below n.
func below(n *node) func(yield func(*node) bool) {
	return func(yield func(*node) bool) {
		stack := slices.Clone(n.children)
		for len(stack) > 0 {
			c := stack[len(stack)-1]
			stack = append(stack[:len(stack)-1], c.children...)
			if !yield(c) {
				return
			}
		}
	}
}

// newFork describes the fork below at; line is the accepted chain.
func newFork(at *node, line []*node) *Fork {
	f := &Fork{Version: at.children[0].v.ACL.Version, Base: at.v}
	rooted := 0
	for _, c := range at.children {
		if c.root != nil {
			rooted++
		}
	}
	f.RootConflict = rooted > 1
	depth := len(at.line())
	for n := range below(at) {
		if len(n.children) > 0 {
			continue
		}
		path := n.line()
		t := &Tip{Version: n.v, Accepted: len(line) > depth && len(path) >= len(line) && path[len(line)-1] == line[len(line)-1]}
		for _, x := range path {
			t.Line = append(t.Line, x.v)
		}
		t.Branch = t.Line[depth:]
		for _, x := range path[depth:] {
			for _, rival := range x.parent.children {
				if rival != x {
					t.Rival = max(t.Rival, rival.rootVersion())
				}
			}
		}
		f.Tips = append(f.Tips, t)
	}
	slices.SortFunc(f.Tips, func(a, b *Tip) int {
		if a.Accepted != b.Accepted {
			if a.Accepted {
				return -1
			}
			return 1
		}
		return compare(a.Version, b.Version)
	})
	return f
}
