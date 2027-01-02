package collab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// clubFolder is the transport of the open club: the folder at the stored path,
// not the directory that was there when the club was opened. An open directory
// follows a rename, so without this check the app would go on in a folder the
// sync client no longer looks at (docs/sync-protocol.md §18.2).
//
// Before every operation it compares the path with the open directory. If they
// differ, it opens the path again and goes on there, but only if that folder
// verifiably holds the same club; otherwise the operation fails with
// ErrStorageMissing and nothing is read from the club or written. A differing
// identity alone is therefore never an error: network drives and cloud clients
// may give the same folder a new one at any time.
type clubFolder struct {
	dir string
	// sameDir reports whether the open folder is the one at dir; tests replace
	// it to simulate file systems without stable identities.
	sameDir func(f *transport.LocalFolder, dir string) bool

	mu     sync.Mutex
	cur    *openFolder
	closed bool
	// genesis and head tell whether a folder holds this club; see verify.
	genesis *acl.Genesis
	head    *acl.Version
}

var _ transport.Transport = (*clubFolder)(nil)

// openFolder is a directory in use. It is closed when it was replaced and no
// operation uses it any more. The fields are protected by clubFolder.mu.
type openFolder struct {
	*transport.LocalFolder
	// verified is set once the folder is known to hold the club.
	verified bool
	users    int
	retired  bool
}

// openChosenFolder opens dir, which a person chose to join or recover the club
// in it. The club package checks what it holds.
func openChosenFolder(ctx context.Context, dir string) (*clubFolder, error) {
	f, err := openStoredFolder(dir)
	if err != nil {
		return nil, err
	}
	f.cur.verified = true
	// Until pin: without a valid club.json the folder cannot be found again if
	// it moves meanwhile, and joining or recovering fails.
	f.genesis, _ = readGenesis(ctx, f.cur.LocalFolder)
	return f, nil
}

// openStoredFolder opens dir, where the club was before. Nothing is read or
// written until pin named the club and the folder turned out to hold it: another
// folder can be there now, for example the empty mount point of a network drive.
func openStoredFolder(dir string) (*clubFolder, error) {
	lf, err := transport.OpenLocalFolder(dir)
	if err != nil {
		return nil, err
	}
	return &clubFolder{dir: dir, sameDir: (*transport.LocalFolder).IsAt, cur: &openFolder{LocalFolder: lf}}, nil
}

// pin sets the club the folder must hold and its newest known access list
// version, which may be nil.
func (f *clubFolder) pin(genesis *acl.Genesis, head *acl.Version) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.genesis, f.head = genesis, head
}

// Close releases the folder. It does not wait for running operations; later
// ones fail.
func (f *clubFolder) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	return f.cur.retire()
}

// retire closes the folder, or lets its last user do that. Callers hold
// clubFolder.mu.
func (o *openFolder) retire() error {
	o.retired = true
	if o.users > 0 {
		return nil
	}
	return o.LocalFolder.Close()
}

func (f *clubFolder) release(o *openFolder) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if o.users--; o.users == 0 && o.retired {
		_ = o.LocalFolder.Close()
	}
}

// use returns the folder at the path for one operation; the caller releases it.
// The file system is looked at without holding f.mu, so that an unreachable
// folder does not block Close.
func (f *clubFolder) use(ctx context.Context) (*openFolder, error) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil, os.ErrClosed
	}
	o, verified := f.cur, f.cur.verified
	genesis, head := f.genesis, f.head
	o.users++
	f.mu.Unlock()

	if verified && f.sameDir(o.LocalFolder, f.dir) {
		return o, nil
	}
	// The open folder is kept: it can come back to the path.
	f.release(o)
	lf, err := transport.OpenLocalFolder(f.dir)
	if err != nil {
		// Not wrapped: the club must not take it for a missing file.
		return nil, fmt.Errorf("%w: %v", ErrStorageMissing, err)
	}
	if err := verify(ctx, lf, genesis, head); err != nil {
		_ = lf.Close()
		return nil, fmt.Errorf("%w: %s does not hold this club: %v", ErrStorageMissing, f.dir, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		_ = lf.Close()
		return nil, os.ErrClosed
	}
	_ = f.cur.retire()
	f.cur = &openFolder{LocalFolder: lf, verified: true, users: 1}
	return f.cur, nil
}

// verify checks that the folder holds the club: its signed club.json, or, if that
// or its signature is missing, the newest access list version this device
// accepted. An invalid club.json is not a missing one. An empty or half-synced
// folder holds neither yet.
func verify(ctx context.Context, lf *transport.LocalFolder, genesis *acl.Genesis, head *acl.Version) error {
	if genesis == nil {
		return errors.New("club not known yet")
	}
	g, err := readGenesis(ctx, lf)
	if err == nil {
		return g.Matches(genesis.ClubID, genesis.RootSignPub)
	}
	if head == nil || !errors.Is(err, transport.ErrNotExist) {
		return err
	}
	raw, aclErr := lf.GetLimited(ctx, head.Path(), int64(len(head.Raw)))
	if aclErr != nil || !bytes.Equal(raw, head.Raw) {
		return err
	}
	return nil
}

func readGenesis(ctx context.Context, lf *transport.LocalFolder) (*acl.Genesis, error) {
	raw, err := club.ReadGenesisFile(ctx, lf, layout.Genesis)
	if err != nil {
		return nil, err
	}
	sig, err := club.ReadGenesisFile(ctx, lf, layout.GenesisSig)
	if err != nil {
		return nil, err
	}
	return acl.ParseGenesis(raw, sig)
}

// Check reports with ErrStorageMissing if the club's folder is not at its path.
func (f *clubFolder) Check(ctx context.Context) error {
	o, err := f.use(ctx)
	if err != nil {
		return err
	}
	f.release(o)
	return nil
}

func (f *clubFolder) List(ctx context.Context, prefix string) ([]transport.FileInfo, error) {
	o, err := f.use(ctx)
	if err != nil {
		return nil, err
	}
	defer f.release(o)
	return o.List(ctx, prefix)
}

func (f *clubFolder) NonDirs(ctx context.Context, dir string) ([]string, error) {
	o, err := f.use(ctx)
	if err != nil {
		return nil, err
	}
	defer f.release(o)
	return o.NonDirs(ctx, dir)
}

func (f *clubFolder) Get(ctx context.Context, path string) ([]byte, error) {
	o, err := f.use(ctx)
	if err != nil {
		return nil, err
	}
	defer f.release(o)
	return o.Get(ctx, path)
}

func (f *clubFolder) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	o, err := f.use(ctx)
	if err != nil {
		return nil, err
	}
	defer f.release(o)
	return o.GetLimited(ctx, path, limit)
}

// Create succeeds only if the file is in the folder at the path afterwards. If
// the folder moved during the write, the caller keeps the file as unsent and
// writes it again. ErrExists as well is only returned if the file is there:
// callers may take it for written.
func (f *clubFolder) Create(ctx context.Context, path string, data []byte) error {
	o, err := f.use(ctx)
	if err != nil {
		return err
	}
	defer f.release(o)
	err = o.Create(ctx, path, data)
	exists := errors.Is(err, transport.ErrExists)
	if err != nil && !exists || f.sameDir(o.LocalFolder, f.dir) {
		return err
	}
	if exists {
		at, useErr := f.use(ctx)
		if useErr != nil {
			return useErr
		}
		defer f.release(at)
		if at.Exists(path) {
			return err
		}
		return fmt.Errorf("%w: folder moved before writing %s", ErrStorageMissing, path)
	}
	// Moved, or an identity that is not stable: look for the file itself.
	got, err := f.GetLimited(ctx, path, int64(len(data)))
	if err == nil && bytes.Equal(got, data) {
		return nil
	}
	if errors.Is(err, ErrStorageMissing) {
		return err
	}
	return fmt.Errorf("%w: folder moved while writing %s", ErrStorageMissing, path)
}

func (f *clubFolder) Delete(ctx context.Context, path string) error {
	o, err := f.use(ctx)
	if err != nil {
		return err
	}
	defer f.release(o)
	return o.Delete(ctx, path)
}
