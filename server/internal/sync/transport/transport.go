// Package transport moves immutable protocol files between devices
// (docs/sync-protocol.md §18). Transports know nothing about the content;
// readers filter names with package layout and verify every file.
package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// ErrExists is returned by Create when the path already exists.
	ErrExists = errors.New("transport: file exists")
	// ErrNotExist is returned by Get when the path does not exist.
	ErrNotExist = errors.New("transport: file does not exist")
	// ErrInvalidPath is returned for paths that are not clean, relative,
	// slash-separated names inside the sync root.
	ErrInvalidPath = errors.New("transport: invalid path")
	// ErrTooLarge is returned by GetLimited when the file has more bytes
	// than the limit.
	ErrTooLarge = errors.New("transport: file larger than the limit")
	// ErrBlocked is returned by Create and NonDirs when something that is no
	// directory, also a link that leads nowhere or out of the folder, stands
	// where a directory of the path belongs. The message names it.
	ErrBlocked = errors.New("transport: not a directory")
	// ErrDenied is returned when the permissions of the folder do not allow the
	// operation. The message names the entry.
	ErrDenied = errors.New("transport: permission denied")
)

// EntryError names the entry of the folder an operation failed at.
type EntryError struct {
	// Kind is ErrBlocked or ErrDenied.
	Kind error
	// Path is relative to the sync root, separated by '/'.
	Path string
	// Err is the error of the system, if any.
	Err error
}

func (e *EntryError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("%v: %s", e.Kind, e.Path)
	}
	return fmt.Sprintf("%v: %s: %v", e.Kind, e.Path, e.Err)
}

func (e *EntryError) Unwrap() []error {
	if e.Err == nil {
		return []error{e.Kind}
	}
	return []error{e.Kind, e.Err}
}

// FileInfo describes one file.
type FileInfo struct {
	// Path is relative to the sync root, separated by '/'.
	Path    string
	Size    int64
	ModTime time.Time
}

// Transport is the interface of §18.1.
type Transport interface {
	// List returns the files under prefix, in any order. The prefix is matched
	// against the full relative path, so "acl/" lists the ACL directory and
	// "" lists everything.
	List(ctx context.Context, prefix string) ([]FileInfo, error)
	// NonDirs returns the names of the direct entries of the directory dir
	// that are anything but a directory. Unlike List it also reports links
	// and other special files. A directory that does not exist has none; if
	// dir itself or something above it is no directory, it fails with
	// ErrBlocked.
	NonDirs(ctx context.Context, dir string) ([]string, error)
	// Get reads a file. It fails with ErrNotExist also if something other than
	// a regular file has the name, or something other than a directory stands
	// where a directory of the path belongs.
	Get(ctx context.Context, path string) ([]byte, error)
	// GetLimited reads a file of at most limit bytes. It stops reading after
	// limit+1 bytes and fails with ErrTooLarge for a larger file, so a file
	// that grows between List and the read cannot exhaust memory.
	GetLimited(ctx context.Context, path string, limit int64) ([]byte, error)
	// Create writes a new file. It MUST fail with ErrExists if the path exists,
	// and with ErrBlocked if no directory can be made for it because something
	// else has its name.
	Create(ctx context.Context, path string, data []byte) error
	// Delete is used only for the deletions of §6 (compaction, join
	// requests, invite markers, enrollment checkpoints and completion
	// notes). Deleting a path that does not exist is not an error.
	Delete(ctx context.Context, path string) error
}

// CheckPath validates a path given to a transport.
func CheckPath(path string) error {
	if !fs.ValidPath(path) || path == "." || strings.Contains(path, `\`) {
		return fmt.Errorf("%w: %q", ErrInvalidPath, path)
	}
	return nil
}

// Memory is an in-memory transport for tests.
type Memory struct {
	mu    sync.Mutex
	files map[string][]byte
}

// NewMemory returns an empty in-memory transport.
func NewMemory() *Memory { return &Memory{files: map[string][]byte{}} }

func (m *Memory) List(_ context.Context, prefix string) ([]FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []FileInfo
	for _, p := range slices.Sorted(maps.Keys(m.files)) {
		if strings.HasPrefix(p, prefix) {
			out = append(out, FileInfo{Path: p, Size: int64(len(m.files[p]))})
		}
	}
	return out, nil
}

func (m *Memory) NonDirs(_ context.Context, dir string) ([]string, error) {
	if err := CheckPath(dir); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.files[dir]; ok {
		return nil, &EntryError{Kind: ErrBlocked, Path: dir}
	}
	var out []string
	for p := range m.files {
		if name, ok := strings.CutPrefix(p, dir+"/"); ok && !strings.Contains(name, "/") {
			out = append(out, name)
		}
	}
	return out, nil
}

func (m *Memory) Get(_ context.Context, path string) ([]byte, error) {
	if err := CheckPath(path); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.files[path]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotExist, path)
	}
	return slices.Clone(b), nil
}

func (m *Memory) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if err := CheckPath(path); err != nil {
		return nil, err
	}
	if limit < 0 {
		return nil, fmt.Errorf("transport: negative limit %d", limit)
	}
	b, err := m.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	return readLimited(bytes.NewReader(b), limit)
}

// readLimited reads r up to limit bytes. It reads at most limit+1 bytes and
// returns ErrTooLarge if there are more than limit. At math.MaxInt64 no
// file can be larger, so it reads at most limit bytes instead of
// overflowing limit+1.
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	n := limit
	if n < math.MaxInt64 {
		n++
	}
	b, err := io.ReadAll(io.LimitReader(r, n))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: more than %d bytes", ErrTooLarge, limit)
	}
	return b, nil
}

func (m *Memory) Create(_ context.Context, path string, data []byte) error {
	if err := CheckPath(path); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.files[path]; ok {
		return fmt.Errorf("%w: %s", ErrExists, path)
	}
	m.files[path] = slices.Clone(data)
	return nil
}

func (m *Memory) Delete(_ context.Context, path string) error {
	if err := CheckPath(path); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, path)
	return nil
}

// Put stores data at path, replacing any existing file. It simulates a sync
// client or an attacker overwriting a file and exists for tests only.
func (m *Memory) Put(path string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[path] = slices.Clone(data)
}
