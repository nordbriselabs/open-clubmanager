package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// backupEntry is the only archive entry BackupDatabase writes and
// RestoreDatabase reads.
const backupEntry = "clubmanager.db"

// Limits for a restore: the size of the uploaded request and of the unpacked
// database. Variables so tests can lower them.
var (
	maxUploadBytes  int64 = 100 << 20
	maxRestoreBytes int64 = 512 << 20
)

// preRestorePath names the copy of the current database that a restore keeps
// next to it, for example "club.pre-restore-20261215-101500.123.db".
var preRestorePath = func(dbPath string, now time.Time) string {
	ext := filepath.Ext(dbPath)
	return fmt.Sprintf("%s.pre-restore-%s%s", strings.TrimSuffix(dbPath, ext), now.UTC().Format("20060102-150405.000"), ext)
}

// dbFileSuffixes are the files that together make up an SQLite database.
var dbFileSuffixes = []string{"", "-wal", "-shm", "-journal"}

// BackupDatabase creates a ZIP archive containing a consistent snapshot of
// the SQLite database and streams it as a download. Only admins may call it.
func (a *API) BackupDatabase(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	a.dbMu.RLock()
	conn := a.conn
	a.dbMu.RUnlock()
	if conn == nil {
		writeJSON(w, http.StatusServiceUnavailable, openapi.ErrorResponse{Error: "database not configured yet"})
		return
	}

	// VACUUM INTO writes a consistent copy including data still in the WAL,
	// which copying the database file would miss.
	tmpDir, err := os.MkdirTemp("", "clubmanager-backup-")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to create temporary directory"})
		return
	}
	defer os.RemoveAll(tmpDir)
	snapshot := filepath.Join(tmpDir, backupEntry)
	if _, err := conn.ExecContext(r.Context(), `VACUUM INTO ?`, snapshot); err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to snapshot database: " + err.Error()})
		return
	}
	data, err := os.ReadFile(snapshot)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to read database snapshot: " + err.Error()})
		return
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	fw, err := zw.Create(backupEntry)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to create zip entry"})
		return
	}
	if _, err := fw.Write(data); err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to write zip entry"})
		return
	}
	if err := zw.Close(); err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to finalize zip archive"})
		return
	}

	filename := fmt.Sprintf("clubmanager-backup-%s.zip", time.Now().UTC().Format("2006-01-02"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", buf.Len()))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// restoreFailure is a restore error with the HTTP status and the code the UI
// translates.
type restoreFailure struct {
	status int
	code   string
	msg    string
}

func (f *restoreFailure) write(w http.ResponseWriter) {
	code := f.code
	writeJSON(w, f.status, openapi.ErrorResponse{Code: &code, Error: f.msg})
}

func invalidBackup(msg string) *restoreFailure {
	return &restoreFailure{http.StatusBadRequest, "BACKUP_INVALID", msg}
}

func backupTooLarge() *restoreFailure {
	return &restoreFailure{http.StatusRequestEntityTooLarge, "BACKUP_TOO_LARGE",
		fmt.Sprintf("backup is too large (upload limit %d MiB, database limit %d MiB)", maxUploadBytes>>20, maxRestoreBytes>>20)}
}

// RestoreDatabase accepts a multipart/form-data upload containing a ZIP backup
// and replaces the active SQLite database with it. Only admins may call it.
//
// The backup is unpacked with a size limit, and only its "clubmanager.db"
// entry is read. It must be an intact SQLite database whose schema is not
// newer than this build knows. Before switching, a copy of the current
// database is kept next to it. If a check, the copy or the switch fails, the
// previous database stays active and unchanged. Backups taken before the UUID
// schema are migrated on open.
func (a *API) RestoreDatabase(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	if a.cfg.DatabasePath == "" {
		writeJSON(w, http.StatusServiceUnavailable, openapi.ErrorResponse{Error: "database path is not configured"})
		return
	}
	dbPath := dbpkg.CleanPath(a.cfg.DatabasePath)

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			backupTooLarge().write(w)
			return
		}
		invalidBackup("failed to parse multipart form: " + err.Error()).write(w)
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()

	file, header, err := r.FormFile("backup")
	if err != nil {
		invalidBackup("backup file is required (field name: backup)").write(w)
		return
	}
	defer file.Close()

	staged, failure := stageBackup(file, header.Size, dbPath)
	if failure != nil {
		failure.write(w)
		return
	}
	defer func() {
		_ = os.Remove(staged)
		removeSideFiles(staged)
	}()

	if err := dbpkg.CheckRestorable(r.Context(), staged); err != nil {
		checkFailure(err).write(w)
		return
	}

	// From here on the request must not be cancelled half-way: a rollback
	// has to finish even if the client goes away.
	ctx := context.WithoutCancel(r.Context())
	a.dbMu.Lock()
	defer a.dbMu.Unlock()

	copyPath := preRestorePath(dbPath, time.Now())
	if err := copyCurrentDatabase(ctx, a.conn, dbPath, copyPath); err != nil {
		log.Printf("restore: copy of the current database failed: %v", err)
		(&restoreFailure{http.StatusInternalServerError, "RESTORE_COPY_FAILED",
			"failed to copy the current database, nothing was changed: " + err.Error()}).write(w)
		return
	}
	if err := a.swapInRestored(ctx, dbPath, staged); err != nil {
		log.Printf("restore: switching the database failed: %v", err)
		(&restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED",
			"failed to switch to the restored database, the previous database is still active: " + err.Error()}).write(w)
		return
	}
	log.Printf("restore: database restored, previous database kept at %s", copyPath)
	writeJSON(w, http.StatusOK, openapi.SuccessResponse{Success: true})
}

// stageBackup unpacks the database entry of the archive into a new file next
// to dbPath, so the final rename stays on one file system.
func stageBackup(src io.ReaderAt, size int64, dbPath string) (string, *restoreFailure) {
	zr, err := zip.NewReader(src, size)
	if err != nil && !(errors.Is(err, zip.ErrInsecurePath) && zr != nil) {
		// Entry names are never used as paths, so an insecure name elsewhere
		// in the archive does no harm.
		return "", invalidBackup("invalid zip file: " + err.Error())
	}
	var entry *zip.File
	for _, f := range zr.File {
		if f.Name != backupEntry {
			continue
		}
		if entry != nil {
			return "", invalidBackup("backup archive contains more than one " + backupEntry)
		}
		entry = f
	}
	if entry == nil {
		return "", invalidBackup("backup archive does not contain " + backupEntry)
	}
	if entry.UncompressedSize64 > uint64(maxRestoreBytes) {
		return "", backupTooLarge()
	}

	rc, err := entry.Open()
	if err != nil {
		return "", invalidBackup("failed to open " + backupEntry + " in the archive: " + err.Error())
	}
	defer rc.Close()

	out, err := os.CreateTemp(filepath.Dir(dbPath), filepath.Base(dbPath)+".restore-*")
	if err != nil {
		return "", &restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED", "failed to create staging file: " + err.Error()}
	}
	staged := out.Name()
	// The size in the archive header may lie; the limit applies to what is
	// actually unpacked.
	in := &readErrTracker{r: io.LimitReader(rc, maxRestoreBytes+1)}
	n, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	switch {
	case in.err != nil:
		_ = os.Remove(staged)
		return "", invalidBackup("failed to unpack " + backupEntry + ": " + in.err.Error())
	case n > maxRestoreBytes:
		_ = os.Remove(staged)
		return "", backupTooLarge()
	case copyErr != nil || closeErr != nil:
		_ = os.Remove(staged)
		return "", &restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED",
			fmt.Sprintf("failed to write staging file: %v", errors.Join(copyErr, closeErr))}
	}
	return staged, nil
}

// readErrTracker remembers read errors so they can be told apart from write
// errors after io.Copy.
type readErrTracker struct {
	r   io.Reader
	err error
}

func (t *readErrTracker) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && err != io.EOF {
		t.err = err
	}
	return n, err
}

func checkFailure(err error) *restoreFailure {
	switch {
	case errors.Is(err, dbpkg.ErrNotSQLite):
		return &restoreFailure{http.StatusBadRequest, "BACKUP_NOT_SQLITE", err.Error()}
	case errors.Is(err, dbpkg.ErrCorrupt):
		return &restoreFailure{http.StatusBadRequest, "BACKUP_CORRUPT", err.Error()}
	case errors.Is(err, dbpkg.ErrSchemaTooNew):
		return &restoreFailure{http.StatusBadRequest, "BACKUP_TOO_NEW", err.Error()}
	default:
		return &restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED", "failed to check backup: " + err.Error()}
	}
}

// copyCurrentDatabase keeps a copy of the current database at copyPath. With
// an open connection it writes a consistent snapshot; without one (the
// database failed to open at start) it copies the files as they are. Nothing
// is copied if there is no database yet.
func copyCurrentDatabase(ctx context.Context, conn *sql.DB, dbPath, copyPath string) error {
	if conn != nil {
		if _, err := conn.ExecContext(ctx, `VACUUM INTO ?`, copyPath); err != nil {
			return err
		}
		return os.Chmod(copyPath, 0o600)
	}
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for _, suffix := range dbFileSuffixes {
		if suffix == "-shm" {
			continue // shared-memory index, rebuilt on open
		}
		if _, err := os.Stat(dbPath + suffix); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := copyFile(dbPath+suffix, copyPath+suffix); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// swapInRestored replaces the database at dbPath with the staged file and
// opens it. On failure it puts the previous files back and reopens them. The
// caller holds a.dbMu.
func (a *API) swapInRestored(ctx context.Context, dbPath, staged string) error {
	aside := dbPath + ".restore-old"
	removeDBFiles(aside) // leftovers of an interrupted restore

	hadConn := a.conn != nil
	if hadConn {
		old := a.conn
		a.conn, a.st = nil, nil
		if err := old.Close(); err != nil {
			return a.reopen(ctx, dbPath, hadConn, fmt.Errorf("close current database: %w", err))
		}
	}

	moved, err := moveDBFiles(dbPath, aside)
	if err != nil {
		return a.rollback(ctx, dbPath, aside, moved, hadConn, fmt.Errorf("move current database aside: %w", err))
	}
	if err := os.Rename(staged, dbPath); err != nil {
		return a.rollback(ctx, dbPath, aside, moved, hadConn, fmt.Errorf("move restored database into place: %w", err))
	}
	conn, err := dbpkg.Open(ctx, dbPath)
	if err != nil {
		// Every file of the previous database was moved aside, so all files
		// at dbPath now belong to the restored one.
		removeDBFiles(dbPath)
		return a.rollback(ctx, dbPath, aside, moved, hadConn, fmt.Errorf("open restored database: %w", err))
	}
	a.conn, a.st = conn, store.New(conn)
	removeDBFiles(aside)
	return nil
}

// rollback moves the previous database files back and reopens them.
func (a *API) rollback(ctx context.Context, dbPath, aside string, moved []string, hadConn bool, cause error) error {
	for _, suffix := range moved {
		if err := os.Rename(aside+suffix, dbPath+suffix); err != nil {
			return fmt.Errorf("%w; moving the previous database back failed, it is at %s: %v", cause, aside, err)
		}
	}
	return a.reopen(ctx, dbPath, hadConn, cause)
}

// reopen opens the previous database again if one was open before.
func (a *API) reopen(ctx context.Context, dbPath string, hadConn bool, cause error) error {
	if !hadConn {
		return cause
	}
	conn, err := dbpkg.Open(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("%w; reopening the previous database failed: %v", cause, err)
	}
	a.conn, a.st = conn, store.New(conn)
	return cause
}

// moveDBFiles renames the database files at from to to and returns the
// suffixes it moved.
func moveDBFiles(from, to string) ([]string, error) {
	var moved []string
	for _, suffix := range dbFileSuffixes {
		if _, err := os.Stat(from + suffix); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := os.Rename(from+suffix, to+suffix); err != nil {
			return moved, err
		}
		moved = append(moved, suffix)
	}
	return moved, nil
}

func removeDBFiles(path string) {
	for _, suffix := range dbFileSuffixes {
		_ = os.Remove(path + suffix)
	}
}

func removeSideFiles(path string) {
	for _, suffix := range dbFileSuffixes[1:] {
		_ = os.Remove(path + suffix)
	}
}
