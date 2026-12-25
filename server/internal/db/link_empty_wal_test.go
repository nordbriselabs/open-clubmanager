package db

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Tests of a journal next to a link while the database at the target has an
// empty -wal of its own (#692). A start empties the -wal, and a kill leaves it
// there with its -shm. The empty file holds no changes, so it must not keep the
// journal next to the link from being taken over.

func writeData(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newEmptyWALAtTarget(t *testing.T) journalAtLink {
	t.Helper()
	j := newJournalAtLink(t)
	writeData(t, j.path+"-wal", "")
	return j
}

// key is the name of path in what files returns.
func (j journalAtLink) key(path string) string {
	return filepath.Join(filepath.Base(filepath.Dir(path)), filepath.Base(path))
}

// writeEmptiedIndex writes the -shm of a database whose -wal was just emptied,
// as a kill leaves it, to dest.
func writeEmptiedIndex(t *testing.T, dest string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src.db")
	conn, err := Open(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if info, err := os.Stat(src + "-wal"); err != nil || info.Size() != 0 {
		t.Fatalf("-wal after a start: %v, %v; the test needs an empty one", info, err)
	}
	copyTo(t, src+"-shm", dest)
	if info, err := os.Stat(dest); err != nil || info.Size() == 0 {
		t.Fatalf("-shm: %v, %v; the test needs a real one", info, err)
	}
}

func TestEmptyWALAtTargetDoesNotKeepLinkJournal(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, j journalAtLink){
		"empty -wal":          func(*testing.T, journalAtLink) {},
		"empty -wal and -shm": func(t *testing.T, j journalAtLink) { writeEmptiedIndex(t, j.path+"-shm") },
		"empty -wal, journal already written into the database": func(t *testing.T, j journalAtLink) { j.foldIntoMain(t) },
	} {
		t.Run(name, func(t *testing.T) {
			j := newEmptyWALAtTarget(t)
			prepare(t, j)
			before := j.files(t)
			j.assertGroup(t)

			// The database from before and the journal are both kept.
			after := j.files(t)
			kept := func(prefix, suffix string) string {
				for name, data := range after {
					if strings.HasPrefix(name, prefix+KeptJournalInfix) && strings.HasSuffix(name, suffix) {
						return data
					}
				}
				return "missing"
			}
			if kept(j.key(j.path), "") != before[j.key(j.path)] {
				t.Error("there is no copy of the database from before")
			}
			if kept(j.key(j.link), "-wal") != before[j.key(j.link+"-wal")] {
				t.Error("the journal next to the link was not kept")
			}
		})
	}
}

// Only an empty regular -wal does not count. With anything else at the target
// nothing is changed.
func TestOwnJournalAtTargetStillKeepsLinkJournal(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, j journalAtLink){
		"-wal with one byte":    func(t *testing.T, j journalAtLink) { writeData(t, j.path+"-wal", "x") },
		"empty -journal":        func(t *testing.T, j journalAtLink) { writeData(t, j.path+"-journal", "") },
		"-journal with content": func(t *testing.T, j journalAtLink) { writeData(t, j.path+"-journal", "journal") },
		"empty -wal and empty -journal": func(t *testing.T, j journalAtLink) {
			writeData(t, j.path+"-wal", "")
			writeData(t, j.path+"-journal", "")
		},
		"-wal that is a link to an empty file": func(t *testing.T, j journalAtLink) {
			empty := filepath.Join(t.TempDir(), "empty")
			writeData(t, empty, "")
			symlink(t, empty, j.path+"-wal")
		},
		"-wal that is a link to a copy of the journal": func(t *testing.T, j journalAtLink) {
			other := filepath.Join(t.TempDir(), "other")
			copyTo(t, j.link+"-wal", other)
			symlink(t, other, j.path+"-wal")
		},
		"-wal that is a link to nothing": func(t *testing.T, j journalAtLink) {
			symlink(t, filepath.Join(t.TempDir(), "none"), j.path+"-wal")
		},
	} {
		t.Run(name, func(t *testing.T) {
			j := newJournalAtLink(t)
			prepare(t, j)
			assertRefused(t, j, j.files(t))
		})
	}
	t.Run("-wal that is an empty folder", func(t *testing.T) {
		j := newJournalAtLink(t)
		want := j.files(t)
		if err := os.Mkdir(j.path+"-wal", 0o700); err != nil {
			t.Fatal(err)
		}
		if err := TakeOverLinkJournal(context.Background(), j.loc); !errors.Is(err, ErrLinkJournal) {
			t.Errorf("error %v, want ErrLinkJournal", err)
		}
		// It fails if the folder is gone.
		if err := os.Remove(j.path + "-wal"); err != nil {
			t.Error(err)
		}
		if !maps.Equal(j.files(t), want) {
			t.Error("files changed")
		}
	})
}

// assertRefused checks that the database does not open, and that the files next
// to it and to the link are want afterwards.
func assertRefused(t *testing.T, j journalAtLink, want map[string]string) {
	t.Helper()
	conn, err := Open(context.Background(), j.link)
	if err == nil {
		conn.Close()
	}
	if !errors.Is(err, ErrLinkJournal) {
		t.Fatalf("error %v, want ErrLinkJournal", err)
	}
	if strings.Contains(err.Error(), filepath.Dir(j.link)) || strings.Contains(err.Error(), filepath.Dir(j.path)) {
		t.Errorf("the error names the directory: %v", err)
	}
	// Not the -shm: it holds the locks of whoever has the database open.
	got, want := j.files(t), maps.Clone(want)
	for _, files := range []map[string]string{got, want} {
		delete(files, j.key(j.path+"-shm"))
	}
	if !maps.Equal(got, want) {
		t.Errorf("files %v, want %v (or other content)", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
}

// Wherever taking over fails, the journal next to the link and the database are
// unchanged, and the next start tries again. The empty -wal is touched only
// after the copy of the database is complete; it may be gone from then on.
func TestTakeOverNextToEmptyWALFails(t *testing.T) {
	diskFull := errors.New("disk full")
	for name, tc := range map[string]struct {
		breakIt func(t *testing.T, j journalAtLink)
		gone    bool // the empty -wal was removed before the failure
	}{
		"database cannot be kept": {func(t *testing.T, _ journalAtLink) {
			replaceHook(t, &linkFile, func(string, string) error { return fs.ErrExist })
		}, false},
		"copy of the database differs": {func(t *testing.T, _ journalAtLink) {
			replaceHook(t, &linkFile, func(from, to string) error {
				if err := os.Truncate(from, 4096); err != nil {
					t.Error(err)
				}
				return os.Link(from, to)
			})
		}, false},
		"directory not flushed after the copy of the database": {func(t *testing.T, _ journalAtLink) {
			replaceHook(t, &syncBackupDir, func(string) error { return diskFull })
		}, false},
		"empty -wal cannot be removed": {func(t *testing.T, _ journalAtLink) {
			replaceHook(t, &dropEmptyWAL, func(_ context.Context, path string) error {
				return &os.PathError{Op: "remove", Path: path + "-wal", Err: os.ErrPermission}
			})
		}, false},
		"journal cannot be copied": {func(t *testing.T, _ journalAtLink) {
			replaceHook(t, &linkFile, func(from, to string) error {
				if strings.HasSuffix(to, "-wal") {
					return fs.ErrExist
				}
				return os.Link(from, to)
			})
		}, true},
		"directory not flushed after the copy of the journal": {func(t *testing.T, j journalAtLink) {
			replaceHook(t, &syncBackupDir, func(string) error {
				if info, err := os.Stat(j.path + "-wal"); err == nil && info.Size() > 0 {
					return diskFull
				}
				return nil
			})
		}, true},
		"old journal cannot be renamed": {func(t *testing.T, _ journalAtLink) {
			replaceHook(t, &renameJournal, func(from, to string) error {
				return &os.LinkError{Op: "rename", Old: from, New: to, Err: os.ErrPermission}
			})
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			j := newEmptyWALAtTarget(t)
			want := j.files(t)
			if tc.gone {
				delete(want, j.key(j.path+"-wal"))
			}
			t.Run("first start", func(t *testing.T) { // its hooks end with it
				tc.breakIt(t, j)
				assertRefused(t, j, want)
			})
			j.assertGroup(t)
		})
	}
}

// Another program writes a -wal with content while the journal is taken over.
// It is never removed or written over.
func TestWALFilledDuringTakeOverStays(t *testing.T) {
	for name, fill := range map[string]func(t *testing.T, wal string){
		"while the database is copied": func(t *testing.T, wal string) {
			replaceHook(t, &linkFile, func(from, to string) error {
				writeData(t, wal, "changes")
				return os.Link(from, to)
			})
		},
		"after the empty one was removed": func(t *testing.T, wal string) {
			works := dropEmptyWAL
			replaceHook(t, &dropEmptyWAL, func(ctx context.Context, path string) error {
				if err := works(ctx, path); err != nil {
					return err
				}
				return os.WriteFile(wal, []byte("changes"), 0o600)
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			j := newEmptyWALAtTarget(t)
			want := j.files(t)
			want[j.key(j.path+"-wal")] = "changes"
			fill(t, j.path+"-wal")
			assertRefused(t, j, want)
		})
	}
}

// CheckLinkJournal reports what TakeOverLinkJournal would take over or refuse,
// and changes nothing.
func TestCheckLinkJournal(t *testing.T) {
	j := newEmptyWALAtTarget(t)
	check := func(path string, found bool) {
		t.Helper()
		before := j.files(t)
		if err := CheckLinkJournal(path); errors.Is(err, ErrLinkJournal) != found || !found && err != nil {
			t.Errorf("error %v, want ErrLinkJournal: %v", err, found)
		}
		if !maps.Equal(j.files(t), before) {
			t.Error("files changed")
		}
	}
	check(j.link, true)
	check(j.path, false)
	writeData(t, j.link+"-wal", "")
	check(j.link, false)
	writeData(t, j.link+"-journal", "journal")
	check(j.link, true)
}
