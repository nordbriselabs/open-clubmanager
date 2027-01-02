package transport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// TempPrefix starts the names of files LocalFolder is still writing. Readers
// ignore them because they match no pattern of §6.
const TempPrefix = ".tmp-"

// LocalFolder is the transport for a folder synced by a cloud client
// (§18.2). All access goes through an os.Root, so paths cannot escape the
// folder, also not through symbolic links.
type LocalFolder struct {
	root *os.Root
	// noLink forces the rename fallback of Create, for tests.
	noLink bool
}

// OpenLocalFolder opens dir, which must exist, as a sync root.
func OpenLocalFolder(dir string) (*LocalFolder, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open sync folder: %w", err)
	}
	return &LocalFolder{root: r}, nil
}

// IsAt reports whether the open folder is the directory at dir now. An open
// folder follows a rename on Linux and macOS; Windows usually refuses to rename
// it. false does not prove a move: some network and cloud file systems change
// the identity of a directory, and it is also the answer if one of the two
// cannot be looked at.
func (l *LocalFolder) IsAt(dir string) bool {
	at, err := os.Stat(dir)
	if err != nil {
		return false
	}
	held, err := l.root.Stat(".")
	return err == nil && os.SameFile(at, held)
}

// Close releases the folder.
func (l *LocalFolder) Close() error { return l.root.Close() }

func (l *LocalFolder) List(ctx context.Context, prefix string) ([]FileInfo, error) {
	// Walk the deepest directory named by the prefix, then filter by the
	// whole prefix.
	dir := "."
	if i := strings.LastIndex(prefix, "/"); i >= 0 {
		dir = prefix[:i]
		if err := CheckPath(dir); err != nil {
			return nil, err
		}
	}
	var out []FileInfo
	err := fs.WalkDir(l.root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == dir {
				return fs.SkipAll
			}
			return denied(p, err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !d.Type().IsRegular() || !strings.HasPrefix(p, prefix) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // removed while listing
			}
			return denied(p, err)
		}
		out = append(out, FileInfo{Path: p, Size: info.Size(), ModTime: info.ModTime()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (l *LocalFolder) NonDirs(_ context.Context, dir string) ([]string, error) {
	if err := CheckPath(dir); err != nil {
		return nil, err
	}
	info, err := l.root.Lstat(dir)
	if err != nil {
		// Also of a dir that does not exist: a directory made for it would
		// appear wherever a dead link above it leads.
		if at := l.obstacle(path.Dir(dir)); at != "" {
			return nil, &EntryError{Kind: ErrBlocked, Path: at}
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, denied(dir, err)
	}
	if !info.IsDir() {
		return nil, &EntryError{Kind: ErrBlocked, Path: dir}
	}
	d, err := l.root.OpenFile(dir, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, denied(dir, err)
	}
	defer d.Close()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return nil, denied(dir, err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// denied names the entry p in err if err is about missing permissions, and
// returns any other error as it is.
func denied(p string, err error) error {
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	return &EntryError{Kind: ErrDenied, Path: p, Err: err}
}

// existing returns the longest part of dir that can be seen, or "." if none.
func (l *LocalFolder) existing(dir string) string {
	for ; dir != "."; dir = path.Dir(dir) {
		if _, err := l.root.Lstat(dir); err == nil {
			break
		}
	}
	return dir
}

// obstacle returns the first part of dir that exists and is no directory, or
// "". A link counts as what it leads to, and as an obstacle if it leads
// nowhere or out of the folder. An entry that cannot be looked at is none: its
// own error is the one to report.
func (l *LocalFolder) obstacle(dir string) string {
	if dir == "." {
		return ""
	}
	for i := 0; i <= len(dir); i++ {
		if i < len(dir) && dir[i] != '/' {
			continue
		}
		part := dir[:i]
		info, err := l.root.Lstat(part)
		if err != nil {
			return ""
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			info, err = l.root.Stat(part)
			if errors.Is(err, fs.ErrPermission) {
				return ""
			}
		}
		if err != nil || !info.IsDir() {
			return part
		}
	}
	return ""
}

// notFile reports whether p exists but is a link that leads nowhere or out of
// the folder, or a special file.
func (l *LocalFolder) notFile(p string) bool {
	info, err := l.root.Lstat(p)
	if err != nil {
		return false
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		_, err := l.root.Stat(p)
		return err != nil && !errors.Is(err, fs.ErrPermission)
	}
	return info.Mode()&(fs.ModeDir|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeDevice) != 0
}

func (l *LocalFolder) Get(_ context.Context, p string) ([]byte, error) {
	if err := CheckPath(p); err != nil {
		return nil, err
	}
	f, err := l.openRegular(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// GetLimited reads from the open file, not by its reported size, so a file
// that grows meanwhile is still cut off after limit+1 bytes.
func (l *LocalFolder) GetLimited(_ context.Context, p string, limit int64) ([]byte, error) {
	if err := CheckPath(p); err != nil {
		return nil, err
	}
	if limit < 0 {
		return nil, fmt.Errorf("transport: negative limit %d", limit)
	}
	f, err := l.openRegular(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimited(f, limit)
}

// openRegular opens p for reading only if it is a regular file. Anyone with
// access to the folder can swap a file for a named pipe between List and
// open; a plain open would then wait for a writer forever. On Unix the open
// does not block (O_NONBLOCK), and the type is checked on the open file, so
// the check and the read see the same file. Anything but a regular file is
// reported as ErrNotExist, like a file that vanished after List.
func (l *LocalFolder) openRegular(p string) (*os.File, error) {
	f, err := l.root.OpenFile(p, os.O_RDONLY|openNonblock, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotExist, p)
	}
	if err != nil {
		// The error of a blocked path depends on the system and on what is in
		// the way, so look at the path itself.
		if l.obstacle(path.Dir(p)) != "" || l.notFile(p) {
			return nil, fmt.Errorf("%w: %s: %w", ErrNotExist, p, err)
		}
		return nil, denied(p, err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrNotExist, p)
	}
	return f, nil
}

// Exists reports whether there is anything with the name p, so that Create would
// fail with ErrExists. It is false also if that cannot be seen.
func (l *LocalFolder) Exists(p string) bool {
	_, err := l.root.Lstat(p)
	return err == nil
}

// Create writes the file as required by §18.2: into a ".tmp-<random>" file in
// the target directory, fsync, then hard-link to the target name (which fails
// if it exists), then remove the temp file. If the file system does not
// support hard links it falls back to a rename after an existence check; that
// fallback is not atomic against a concurrent writer of the same name.
func (l *LocalFolder) Create(_ context.Context, p string, data []byte) error {
	if err := CheckPath(p); err != nil {
		return err
	}
	// MkdirAll would make the target of a dead link and go on there.
	if at := l.obstacle(path.Dir(p)); at != "" {
		return &EntryError{Kind: ErrBlocked, Path: at}
	}
	err := l.create(p, data)
	if err != nil && !errors.Is(err, ErrExists) {
		if at := l.obstacle(path.Dir(p)); at != "" {
			return &EntryError{Kind: ErrBlocked, Path: at, Err: err}
		}
		return denied(l.existing(path.Dir(p)), err)
	}
	return err
}

func (l *LocalFolder) create(p string, data []byte) error {
	dir := path.Dir(p)
	if err := l.root.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if _, err := l.root.Lstat(p); err == nil {
		return fmt.Errorf("%w: %s", ErrExists, p)
	}

	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := path.Join(dir, TempPrefix+hex.EncodeToString(rnd[:]))
	f, err := l.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer l.root.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	linkErr := errors.New("hard links disabled")
	if !l.noLink {
		linkErr = l.root.Link(tmp, p)
	}
	switch {
	case linkErr == nil:
	case errors.Is(linkErr, fs.ErrExist):
		return fmt.Errorf("%w: %s", ErrExists, p)
	default:
		// Hard links are not supported (e.g. FAT, some network or FUSE file
		// systems): rename with an existence check.
		if _, err := l.root.Lstat(p); err == nil {
			return fmt.Errorf("%w: %s", ErrExists, p)
		}
		if err := l.root.Rename(tmp, p); err != nil {
			return err
		}
	}
	l.syncDir(dir)
	return nil
}

// syncDir makes the new directory entry durable where the platform allows
// it. Failures are ignored: the file content itself is already synced.
func (l *LocalFolder) syncDir(dir string) {
	if d, err := l.root.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

func (l *LocalFolder) Delete(_ context.Context, p string) error {
	if err := CheckPath(p); err != nil {
		return err
	}
	if err := l.root.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
