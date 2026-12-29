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
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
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
	return fmt.Sprintf("%s.pre-restore-%s%s", strings.TrimSuffix(dbPath, ext), now.UTC().Format(copyStampLayout), ext)
}

// dbFileSuffixes are the files that together make up an SQLite database.
var dbFileSuffixes = []string{"", "-wal", "-shm", "-journal"}

// dbFileSuffixesMainLast lists the same files with the main file last.
var dbFileSuffixesMainLast = []string{"-wal", "-shm", "-journal", ""}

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
// database is kept next to it; once the switch succeeded, older copies are
// deleted and the answer names the new one. The sync high-water marks of the current
// database are carried over to the restored one, so a restore never rolls
// the sync state back; where that is not safely possible, sync of the
// restored club is blocked (club.CarryOverSyncState). Sync runs and admin
// actions of the collaboration service are paused meanwhile. If a check, the
// copy, the switch or the carry-over fails, the previous database stays
// active and unchanged. If the database was switched while the upload was
// checked, it answers 409 RESTORE_DATABASE_SWITCHED and changes neither file.
// If journal files are aside that no start could keep with a copy of the
// database, and this fails again, it answers 500 RESTORE_JOURNAL_NOT_KEPT and
// changes nothing (keepUnstampedJournals).
// If the setup is done, no database is open and the file at the saved path is
// missing, it answers 409 DATABASE_FILE_MISSING and writes nothing, unless the
// query has confirmMissing=true (missing.go). If there is a journal file without
// a database, it answers 409 DATABASE_EMPTY_WITH_JOURNAL and writes nothing,
// confirmed or not (journalWithoutDatabase). In both cases it reads the upload to
// its end first, without keeping it, so that the answer reaches the client.
// Backups taken before the UUID schema are migrated on open.
func (a *API) RestoreDatabase(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	configured := a.databasePath()
	if configured == "" {
		writeJSON(w, http.StatusServiceUnavailable, openapi.ErrorResponse{Error: "database path is not configured"})
		return
	}
	// If the configured path is a link, everything happens at its target.
	loc, err := dbpkg.Locate(configured)
	if err != nil {
		nothingChanged(err, configured).write(w)
		return
	}
	dbPath := loc.Path

	// Before the upload is written: a restore that is not confirmed writes
	// nothing where the database file is missing, also no part of the backup.
	// The same if the previous database may be aside next to the link, which
	// recoverMissing refuses below, confirmed or not: the upload would be in the
	// folder of the target by then. And the same if there is a journal without a
	// database (journalWithoutDatabase).
	confirmMissing := r.URL.Query().Get(confirmMissingParam) == "true"
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	a.dbMu.RLock()
	closed := a.conn == nil
	a.dbMu.RUnlock()
	if closed {
		refused := previousBesideLink(loc)
		if refused == nil {
			refused = journalWithoutDatabase(configured)
		}
		if refused != nil || (!confirmMissing && a.savedDatabaseMissing()) {
			if failure := discardUpload(r); failure != nil {
				failure.write(w)
			} else if refused != nil {
				refuseRestore(w, refused, configured)
			} else {
				refuseMissing(w, "restore")
			}
			return
		}
	}

	archive, failure := receiveUpload(r, dbPath)
	if failure != nil {
		failure.write(w)
		return
	}
	defer func() { _ = os.Remove(archive) }()

	staged, failure := stageArchive(archive, dbPath)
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
	// No sync run or admin action may write a segment, invite or ACL
	// version until the switch is done: the sync state of the current
	// database is read only after its last connection is closed, and a
	// sync still running then could commit afterwards, so the restored
	// database would hand out the same seq again. The pause is taken before
	// a.dbMu, the order sync runs use.
	// A sync hanging on an unreachable folder must not hang the restore, which
	// could then finish unnoticed much later: it gives up before any copy.
	if beforeRestorePause != nil {
		beforeRestorePause()
	}
	pauseCtx, cancel := context.WithTimeout(ctx, restorePauseTimeout)
	resume, err := a.collab.Pause(pauseCtx)
	cancel()
	if err != nil {
		log.Printf("restore: collaboration still busy after %s, nothing was changed: %v", restorePauseTimeout, err)
		(&restoreFailure{http.StatusServiceUnavailable, "RESTORE_SYNC_BUSY",
			"synchronisation is still running, nothing was changed; try again later"}).write(w)
		return
	}
	defer resume()
	a.dbMu.Lock()
	defer a.dbMu.Unlock()

	// The upload was checked against the path read at the start. A database
	// switch in between (it holds the same pause, so it is either done or
	// not started) would make the restore overwrite and reactivate the old
	// file while config.json names the new one. Nothing is changed then; the
	// deferred cleanup removes the staging files.
	if current := a.databasePath(); current != configured {
		databaseSwitched().write(w)
		return
	}

	// An earlier restore may have been cut off and its previous database still
	// be aside, as the only copy. It is moved back first, so that it is copied
	// like in every restore.
	if a.conn == nil {
		if err := recoverMissing(configured); err != nil {
			nothingChanged(err, configured).write(w)
			return
		}
		// Again, now that nothing else changes the files: the database may
		// have gone missing while the upload was checked. The deferred cleanup
		// removes the staging files.
		if err := journalWithoutDatabase(configured); err != nil {
			refuseRestore(w, err, configured)
			return
		}
		if !confirmMissing && a.savedDatabaseMissing() {
			refuseMissing(w, "restore")
			return
		}
	}
	// The same for a link that was turned to another file in the meantime, or
	// that recoverMissing has just moved back.
	if now, err := dbpkg.Locate(configured); err != nil {
		nothingChanged(err, configured).write(w)
		return
	} else if now.Path != dbPath {
		databaseSwitched().write(w)
		return
	}
	// With the configured path, since only here the names of the links are known,
	// and before anything is copied or closed: swapInRestored could not reopen
	// the current database either, so this holds for an open one too.
	if err := dbpkg.CheckMisplaced(configured); err != nil {
		nothingChanged(err, configured, dbPath).write(w)
		return
	}
	if len(loc.Links) > 0 {
		if err := a.checkLinkedDatabase(ctx, loc); err != nil {
			nothingChanged(err, configured, dbPath).write(w)
			return
		}
	}

	// Before the copy, so that nothing is left if this fails.
	if err := a.keepUnstampedJournals(loc, time.Now()); err != nil {
		log.Printf("restore: nothing was changed, journal files aside could not be kept with a copy of the database: %v", LogErr(err, configured, dbPath))
		(&restoreFailure{http.StatusInternalServerError, "RESTORE_JOURNAL_NOT_KEPT",
			"journal files that may hold the last changes could not be kept together with a copy of the database, nothing was changed: " + err.Error()}).write(w)
		return
	}

	// While sync of the current database is blocked, an older copy may be
	// the only one whose marks lift the block: none is deleted then.
	keepOlder := previousSyncBlocked(ctx, a.conn)
	copyPath := preRestorePath(dbPath, time.Now())
	copied, err := copyCurrentDatabase(ctx, a.conn, dbPath, copyPath)
	if err != nil {
		log.Printf("restore: copy of the current database failed: %v", LogErr(err, configured, dbPath))
		(&restoreFailure{http.StatusInternalServerError, "RESTORE_COPY_FAILED",
			"failed to copy the current database, nothing was changed: " + err.Error()}).write(w)
		return
	}
	if beforeSwap != nil {
		beforeSwap()
	}
	if err := a.swapInRestored(ctx, dbPath, staged); err != nil {
		// The answer names the paths, the log only the files (#597).
		log.Printf("restore: switching the database failed: %v", LogErr(err, configured, dbPath))
		(&restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED",
			"failed to switch to the restored database, the previous database is still active: " + err.Error()}).write(w)
		return
	}
	resp := restoreResponse{Success: true}
	if copied {
		log.Printf("restore: database restored, previous database kept as %s", filepath.Base(copyPath))
		// Only the newest copy is kept: older ones hold data that deletions
		// in the app no longer reach. Under a block they are all kept.
		if keepOlder {
			log.Printf("restore: sync of the previous database was blocked or its state unknown, older pre-restore copies are kept")
		} else {
			err := removeOtherPreRestoreCopies(dbPath, copyPath)
			if len(loc.Links) > 0 {
				err = errors.Join(err, removeOtherPreRestoreCopies(loc.Links[0], copyPath))
			}
			if err != nil {
				log.Printf("restore: some older pre-restore copies could not be deleted")
			}
		}
		resp.PreRestoreCopy = newPreRestoreCopyInfo(dbPath, copyPath)
	} else {
		log.Printf("restore: database restored, there was no previous database to keep")
	}
	writeJSON(w, http.StatusOK, resp)
}

// discardUpload reads the upload of a restore that is refused before it is
// received, up to the limit of r.Body, and writes it nowhere. A server that
// answers and closes the connection while the client still sends makes some
// clients, WebKit among them, report a network error in place of the answer,
// and the user would not be asked. An upload above the limit is not read to its
// end; the result is the answer for it then, as if it had been received.
func discardUpload(r *http.Request) *restoreFailure {
	if _, err := io.Copy(io.Discard, r.Body); isTooBig(err) {
		return backupTooLarge()
	}
	return nil
}

// nothingChanged is a restore that stopped before it changed anything. The
// log names the files without their directory, which it finds through dbPaths
// (LogErr); the answer keeps the paths.
func nothingChanged(err error, dbPaths ...string) *restoreFailure {
	log.Printf("restore: nothing was changed: %v", LogErr(err, dbPaths...))
	return &restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED", "nothing was changed: " + err.Error()}
}

// refuseRestore answers a restore that is refused because of what is at the
// configured path, before anything was changed: 409 DATABASE_EMPTY_WITH_JOURNAL
// for a journal without a database, otherwise nothingChanged.
func refuseRestore(w http.ResponseWriter, err error, configured string) {
	failure := nothingChanged(err, configured)
	if isJournalWithoutDatabase(err) && !errors.Is(err, ErrPreviousDatabaseAside) {
		writeJournalWithoutDatabase(w, err)
		return
	}
	failure.write(w)
}

func databaseSwitched() *restoreFailure {
	log.Printf("restore: the database was switched during the restore, nothing was changed")
	return &restoreFailure{http.StatusConflict, "RESTORE_DATABASE_SWITCHED",
		"the database was switched while the backup was being checked, nothing was changed; restore the backup again"}
}

// keepUnstampedJournals keeps the journal files that are still aside without
// their main file, because a start could not copy the database file, together
// with a copy of it, as that start would have done (keepJournalsAside). They may
// hold the last changes, and the restore is about to replace the only database
// file they fit to. On an error the database must not be replaced; it and the
// journal files are as they were.
//
// Earlier versions left such files next to the configured link, too. Left alone
// are journal files with their main file aside, a -shm alone, which holds no
// changes, and all of them if there is no database to copy: those next to the
// database get their time stamp in keepLeftovers. The caller holds a.dbMu.
func (a *API) keepUnstampedJournals(loc dbpkg.Location, now time.Time) error {
	if there, err := fileExists(loc.Path); err != nil {
		return fmt.Errorf("look for %s: %w", filepath.Base(loc.Path), unwrapPathError(err))
	} else if !there {
		return nil
	}
	copyDatabase := keepDatabaseCopy
	if a.conn != nil {
		copyDatabase = func(path, kept string) error {
			release, err := keepOpenDatabaseCopy(path, kept)
			a.openCopies = append(a.openCopies, release)
			return err
		}
	}
	for _, path := range placesOfJournals(loc) {
		journals, err := unstampedJournals(path)
		if err != nil {
			return err
		}
		if len(journals) == 0 {
			continue
		}
		if err := keepJournalsAsideWith(path, now, copyDatabase); err != nil {
			return err
		}
	}
	return nil
}

// placesOfJournals returns the paths next to which journal files of the
// database at loc can be aside: the database itself and the configured link
// (recoverBesideLinks).
func placesOfJournals(loc dbpkg.Location) []string {
	if len(loc.Links) == 0 {
		return []string{loc.Path}
	}
	return []string{loc.Path, loc.Links[0]}
}

// unstampedJournals returns the paths of the journal files aside next to dbPath
// that can hold changes, if their main file is not aside with them. It reads
// only file names.
func unstampedJournals(dbPath string) ([]string, error) {
	aside := dbPath + asideSuffix
	if there, err := nameExists(aside); err != nil {
		return nil, fmt.Errorf("look for %s: %w", filepath.Base(aside), unwrapPathError(err))
	} else if there {
		return nil, nil
	}
	var found []string
	for _, suffix := range []string{"-wal", "-journal"} {
		if there, err := fileExists(aside + suffix); err != nil {
			return nil, fmt.Errorf("look for %s: %w", filepath.Base(aside+suffix), unwrapPathError(err))
		} else if there {
			found = append(found, aside+suffix)
		}
	}
	return found, nil
}

// checkLinkedDatabase makes sure that a restore through a link replaces the
// database it copies before, with its last changes. The open one must be the
// file at loc: if the link was turned to another file since, that file would be
// replaced without a copy. If none is open, changes in a journal next to the
// link are taken over first. The caller holds a.dbMu.
func (a *API) checkLinkedDatabase(ctx context.Context, loc dbpkg.Location) error {
	if a.conn == nil {
		return dbpkg.TakeOverLinkJournal(ctx, loc)
	}
	file, err := dbpkg.MainFile(ctx, a.conn)
	if err != nil {
		return err
	}
	if !dbpkg.SameFile(file, loc.Path) {
		return errors.New("the link at the database path leads to another file than the open database; choose the database again in the settings")
	}
	return nil
}

// restoreResponse is the answer to a successful restore.
type restoreResponse struct {
	Success bool `json:"success"`
	// PreRestoreCopy is where the copy of the previous database is kept;
	// absent if there was no previous database.
	PreRestoreCopy *preRestoreCopyInfo `json:"preRestoreCopy,omitempty"`
}

// preRestoreCopyInfo tells the UI where the copy of the previous database is
// and from when on it is deleted.
type preRestoreCopyInfo struct {
	Path        string    `json:"path"`
	DeleteAfter time.Time `json:"deleteAfter"`
}

func newPreRestoreCopyInfo(dbPath, copyPath string) *preRestoreCopyInfo {
	path := copyPath
	if abs, err := filepath.Abs(copyPath); err == nil {
		path = abs
	}
	info := &preRestoreCopyInfo{Path: path}
	if created, ok := preRestoreCopyTime(dbPath, filepath.Base(copyPath)); ok {
		info.DeleteAfter = created.Add(preRestoreRetention)
	} else {
		info.DeleteAfter = time.Now().UTC().Add(preRestoreRetention)
	}
	return info
}

// receiveUpload streams the "backup" part of the multipart request into a new
// file next to dbPath. Unlike ParseMultipartForm it never spills the upload,
// which holds member and bank data, into the system temp directory.
func receiveUpload(r *http.Request, dbPath string) (string, *restoreFailure) {
	mr, err := r.MultipartReader()
	if err != nil {
		return "", invalidBackup("expected a multipart/form-data upload: " + err.Error())
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return "", invalidBackup("backup file is required (field name: backup)")
		}
		if err != nil {
			if isTooBig(err) {
				return "", backupTooLarge()
			}
			return "", invalidBackup("failed to parse multipart form: " + err.Error())
		}
		if part.FormName() != "backup" {
			_ = part.Close()
			continue
		}
		path, failure := writeStagingFile(part, dbPath, maxUploadBytes, "upload")
		_ = part.Close()
		return path, failure
	}
}

func isTooBig(err error) bool {
	var tooBig *http.MaxBytesError
	return errors.As(err, &tooBig)
}

// writeStagingFile copies src into a new file next to dbPath, so the final
// rename stays on one file system, and syncs it to disk. More than limit
// bytes fail with BACKUP_TOO_LARGE; what names the source in messages.
func writeStagingFile(src io.Reader, dbPath string, limit int64, what string) (string, *restoreFailure) {
	out, err := os.CreateTemp(filepath.Dir(dbPath), filepath.Base(dbPath)+".restore-*")
	if err != nil {
		return "", &restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED", "failed to create staging file: " + err.Error()}
	}
	staged := out.Name()
	// Sizes in headers may lie; the limit applies to what is actually read.
	in := &readErrTracker{r: io.LimitReader(src, limit+1)}
	n, copyErr := io.Copy(out, in)
	var syncErr error
	if copyErr == nil {
		syncErr = out.Sync()
	}
	closeErr := out.Close()
	switch {
	case in.err != nil && isTooBig(in.err):
		_ = os.Remove(staged)
		return "", backupTooLarge()
	case in.err != nil:
		_ = os.Remove(staged)
		return "", invalidBackup("failed to read " + what + ": " + in.err.Error())
	case n > limit:
		_ = os.Remove(staged)
		return "", backupTooLarge()
	case copyErr != nil || syncErr != nil || closeErr != nil:
		_ = os.Remove(staged)
		return "", &restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED",
			fmt.Sprintf("failed to write staging file: %v", errors.Join(copyErr, syncErr, closeErr))}
	}
	return staged, nil
}

// stageArchive unpacks the database entry of the uploaded archive at path
// into a new file next to dbPath.
func stageArchive(path, dbPath string) (string, *restoreFailure) {
	f, err := os.Open(path)
	if err != nil {
		return "", &restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED", "failed to open uploaded backup: " + err.Error()}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", &restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED", "failed to open uploaded backup: " + err.Error()}
	}
	return stageBackup(f, info.Size(), dbPath)
}

// stageBackup unpacks the database entry of the archive into a new file next
// to dbPath.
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
	return writeStagingFile(rc, dbPath, maxRestoreBytes, backupEntry)
}

// RemoveRestoreStaging deletes staging files that a restore interrupted by a
// crash or power loss left next to dbPath: "club.db.restore-<digits>" and
// their journal files, which are uploads or unpacked backups that were never
// switched in, at whatever step of their preparation, and
// "club.db.discarded-restore-<stamp>.tmp" with its journal files, a copy of
// such a backup that was not finished. Finished copies and the files of a
// previous database moved aside during a restore ("club.db.restore-old…") are
// kept. If dbPath is a link, it does so at its target and next to the link.
func RemoveRestoreStaging(dbPath string) {
	loc, err := dbpkg.Locate(dbPath)
	if err != nil {
		log.Printf("restore: could not look for leftover staging files: %v", err)
		return
	}
	removeRestoreStagingAt(loc.Path, func(path string) bool { return isDatabaseFile(path, loc.Path) })
	if len(loc.Links) > 0 {
		removeRestoreStagingAt(loc.Links[0], func(path string) bool {
			return isDatabaseFile(path, loc.Path) || belongsToTarget(path, loc.Links[0], loc.Path)
		})
	}
}

// removeRestoreStagingAt deletes the staging files next to dbPath and with its
// name, except those keep reports.
func removeRestoreStagingAt(dbPath string, keep func(path string) bool) {
	dir, base := filepath.Split(dbPath)
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		staging := !e.IsDir() && isStagingName(base, e.Name())
		if !staging && !(e.Type().IsRegular() && isUnfinishedRestoredBackup(dbPath, e.Name())) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if keep(path) {
			continue
		}
		if err := os.Remove(path); err != nil {
			log.Printf("restore: could not remove leftover staging file %s: %v", e.Name(), unwrapPathError(err))
			continue
		}
		log.Printf("restore: removed leftover staging file %s", e.Name())
	}
}

// isStagingName reports whether name is exactly that of a staging file of the
// database named base (os.CreateTemp with ".restore-*"), or of one of its journal
// files. A name that goes on after the digits belongs to something else: a link
// may be called "club.db.restore-7", and "club.db.restore-7.restore-old" is then a
// previous database set aside next to it.
func isStagingName(base, name string) bool {
	digits, ok := strings.CutPrefix(name, base+".restore-")
	if !ok {
		return false
	}
	for _, suffix := range dbFileSuffixes[1:] {
		if main, ok := strings.CutSuffix(digits, suffix); ok {
			digits = main
			break
		}
	}
	return digits != "" && strings.Trim(digits, "0123456789") == ""
}

// isUnfinishedRestoredBackup reports whether name is the temporary copy of a
// restored database that was being written before its migration
// (restoredBackupPath), or one of its journal files. The restored database was
// not changed yet then, and it was not in use.
func isUnfinishedRestoredBackup(dbPath, name string) bool {
	for _, suffix := range dbFileSuffixes[1:] {
		if main, ok := strings.CutSuffix(name, suffix); ok {
			name = main
			break
		}
	}
	name, ok := strings.CutSuffix(name, dbpkg.TempBackupSuffix)
	if !ok {
		return false
	}
	_, ok = restoreDiscardedKind.created(dbPath, name)
	return ok
}

// asideSuffix is added to the name of the database a restore moves out of the
// way. Only a database that a cut-off restore has not replaced yet keeps this
// name; one that was replaced gets a time stamp (keepLeftovers).
const asideSuffix = ".restore-old"

// ErrPreviousDatabaseAside: a cut-off restore had moved the database aside, and
// it, or a journal file with its last changes, could not be moved back. No
// database may be opened or created at its path then: the next start would take
// the previous one for a leftover and let it expire, or the changes in the
// journal would be lost.
var ErrPreviousDatabaseAside = errors.New("the previous database could not be moved back after an interrupted restore")

// RecoverInterruptedRestore cleans up on start after a restore that was
// interrupted by a crash or power loss.
//
// If the restore had already moved the previous database aside
// ("club.db.restore-old"), but not yet replaced it by the restored one, it
// moves the previous one back. Without this the app would find no database at
// dbPath and start the first-run setup. If that fails, the error is an
// ErrPreviousDatabaseAside.
//
// If only journal files are aside, an earlier version was cut off while it
// moved the previous database back: recoverJournalAfterRollback. Next to an
// empty file at dbPath they stay where they are, and nothing may be created
// there (journalWithoutDatabase).
//
// If a database exists at dbPath too, the switch was finished, and it is never
// undone: the restored database got the sync state of the previous one before
// it was moved to dbPath (swapInRestored), so it is complete, and carrying that
// state over again could block a club that has long worked on. The previous one
// is a leftover then. It gets the time stamp now (keepLeftovers), so it expires
// after 30 days and is never moved back later, when its sync state would be out
// of date. If that fails, the next start tries again.
//
// It never deletes a file with content or overwrites one: journal files in the
// way are kept under a name with a time stamp. Errors name files without their
// directory, which may hold the name of a person.
//
// If dbPath is a link, all of this happens at its target, also if an earlier
// version had moved the link itself aside (recoverThroughLink). If the link
// cannot be followed, the error is a dbpkg.ErrLink, and nothing was moved.
func RecoverInterruptedRestore(dbPath string, now time.Time) error {
	return recoverThroughLink(dbPath, func(path string) error { return recoverAt(path, now) })
}

func recoverAt(dbPath string, now time.Time) error {
	aside := dbPath + asideSuffix
	asideThere, err := nameExists(aside)
	if err != nil {
		return fmt.Errorf("look for %s: %w", filepath.Base(aside), unwrapPathError(err))
	}
	if !asideThere {
		// Not next to an empty file: the journal would be taken for that of
		// the empty file, or get a time stamp and expire.
		dbThere, err := databaseExists(dbPath)
		if errors.Is(err, ErrEmptyWithJournal) {
			return nil // the caller looks for that itself
		}
		if err != nil {
			return fmt.Errorf("look for %s: %w", filepath.Base(dbPath), unwrapPathError(err))
		}
		if dbThere {
			return recoverJournalAfterRollback(dbPath, aside, now)
		}
		return nil
	}
	dbThere, err := databaseExists(dbPath)
	if err != nil {
		return fmt.Errorf("%w: look for %s: %w", ErrPreviousDatabaseAside, filepath.Base(dbPath), unwrapPathError(err))
	}
	if dbThere {
		_, err := keepLeftovers(dbPath, now)
		return err
	}
	if err := movePreviousBack(dbPath, aside, now); err != nil {
		return fmt.Errorf("%w: it is still at %s: %w", ErrPreviousDatabaseAside, filepath.Base(aside), err)
	}
	return nil
}

// databaseExists reports whether there is a database at dbPath. An empty file
// is none: it holds no data, and a restore never puts one there. Earlier
// versions created one when they checked the path (validateSQLitePath). With
// a journal next to it, it cannot be told whose journal that is, and the
// result is an ErrEmptyWithJournal.
func databaseExists(dbPath string) (bool, error) {
	info, err := os.Stat(dbPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 0 {
		return true, nil
	}
	for _, suffix := range dbFileSuffixes[1:] {
		if there, err := fileExists(dbPath + suffix); err != nil {
			return false, err
		} else if there {
			return false, fmt.Errorf("%w: %s", ErrEmptyWithJournal, filepath.Base(dbPath+suffix))
		}
	}
	return false, nil
}

// recoverMissing runs RecoverInterruptedRestore if there is no database at
// dbPath, or if journal files of the one there may still be aside, before
// something opens or creates one there. An error means that neither may happen.
// The caller holds a.dbMu, so no restore is running, and makes sure that the
// database at dbPath is not open, also not under another name: its -wal, even
// an empty one, must not be replaced while it is in use. A database open
// elsewhere, as during a switch (openDatabase), does not matter.
func recoverMissing(dbPath string) error {
	return recoverThroughLink(dbPath, recoverMissingAt)
}

func recoverMissingAt(dbPath string) error {
	if there, err := nameExists(dbPath + asideSuffix); err == nil && !there {
		err := recoverAt(dbPath, time.Now())
		if err != nil && !errors.Is(err, ErrPreviousDatabaseAside) {
			// Like on start, the database can be opened.
			log.Printf("restore: %v", LogErr(err, dbPath))
			return nil
		}
		return err
	}
	if there, err := databaseExists(dbPath); err == nil && there {
		return nil
	}
	return recoverAt(dbPath, time.Now())
}

// errNotEmpty: removeEmptyFile found something other than an empty file.
var errNotEmpty = errors.New("no longer empty")

// removeEmptyFile deletes the empty file at path, if there is one. It checks
// right before that the file is still empty. If it is not, or if it is a link,
// the error is an errNotEmpty.
func removeEmptyFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look for %s: %w", filepath.Base(path), unwrapPathError(err))
	}
	if !info.Mode().IsRegular() || info.Size() > 0 {
		return fmt.Errorf("%s is %w", filepath.Base(path), errNotEmpty)
	}
	if err := removeFile(path); err != nil {
		return fmt.Errorf("remove the empty file %s: %w", filepath.Base(path), unwrapPathError(err))
	}
	return nil
}

// movePreviousBack moves the previous database from aside back to dbPath,
// where no database is. The main file goes last: until then there is no database
// at dbPath, and if this fails or is cut off, the next call goes on. The main
// file is never at dbPath without its journal files, except for a -journal that
// it does not need and with which SQLite could empty it (keepForeignJournals).
func movePreviousBack(dbPath, aside string, now time.Time) error {
	// First, so that no journal file ever stands next to an empty file
	// (databaseExists).
	if err := removeEmptyFile(dbPath); err != nil {
		return err
	}
	if err := keepForeignJournals(dbPath, aside, now); err != nil {
		return err
	}
	// Moving the previous database aside renamed each of its files away from
	// dbPath, so a journal file at dbPath whose counterpart is aside belongs
	// to the restored database: removing it after a failed open was cut off
	// after the main file. Keep it out of the way. A journal file without a
	// counterpart aside is the previous database's own, not yet moved.
	var orphans []string
	for _, suffix := range dbFileSuffixes[1:] {
		atAside, err := fileExists(aside + suffix)
		if err != nil {
			return fmt.Errorf("look for %s: %w", filepath.Base(aside+suffix), unwrapPathError(err))
		}
		atDB, err := fileExists(dbPath + suffix)
		if err != nil {
			return fmt.Errorf("look for %s: %w", filepath.Base(dbPath+suffix), unwrapPathError(err))
		}
		if atAside && atDB {
			orphans = append(orphans, suffix)
		}
	}
	if len(orphans) > 0 {
		kept, err := freeCopyPath(dbPath, &restoreFailedKind, now)
		if err != nil {
			return err
		}
		for _, suffix := range orphans {
			if err := renameFile(dbPath+suffix, kept+suffix); err != nil {
				return fmt.Errorf("move %s out of the way: %w", filepath.Base(dbPath+suffix), unwrapPathError(err))
			}
			log.Printf("restore: journal file %s of the restored database kept as %s", filepath.Base(dbPath+suffix), filepath.Base(kept+suffix))
		}
	}
	if err := moveTogether(aside, dbPath, dbFileSuffixesMainLast); err != nil {
		return err
	}
	logSyncDir(filepath.Dir(dbPath))
	log.Printf("restore: an interrupted restore had moved the database aside; moved it back from %s to %s", filepath.Base(aside), filepath.Base(dbPath))
	return nil
}

// keepForeignJournals keeps a -journal that could empty the previous database out
// of the way before that comes back from aside to dbPath, whether the journal is
// aside too or at dbPath. It gets a name with a time stamp,
// "club.db.restore-failed-<stamp>-journal", and expires (RemoveExpiredCopies);
// nothing is deleted.
//
// Such a journal can come from creating a database in an empty file at dbPath.
// SQLite rolls it back before it looks at the WAL mode or the -wal: it cuts the
// database to the size the journal names, 0 pages, and deletes the -wal, without
// an error (TestJournalOfEmptyFileEmptiesAnotherDatabase).
//
//   - Previous database in WAL mode, as the app leaves every one: no -journal
//     comes back. Its changes go to the -wal. Only the switch to WAL mode itself
//     writes a -journal, and that one is dispensable: the switch changes nothing
//     but the version bytes and counters in the header on page 1 (known from
//     SQLite, not reproduced in a test).
//   - Not in WAL mode: it may need its -journal, so that comes back, unless it
//     says that the database had 0 pages (dbpkg.JournalEmptiesDatabase).
//
// If the -journal has to be read for that and cannot be, this fails, and the
// previous database stays aside.
func keepForeignJournals(dbPath, aside string, now time.Time) error {
	// The one aside last. If both are there, the one at dbPath belongs to the
	// restored database (movePreviousBack). Left alone after a cut-off, it would
	// be taken for the one of the previous database.
	var journals []string
	for _, path := range []string{dbPath + "-journal", aside + "-journal"} {
		there, err := fileExists(path)
		if err != nil {
			return fmt.Errorf("look for %s: %w", filepath.Base(path), unwrapPathError(err))
		}
		if there {
			journals = append(journals, path)
		}
	}
	if len(journals) == 0 {
		return nil
	}
	wal, err := inWALMode(aside)
	if err != nil {
		return fmt.Errorf("look at %s: %w", filepath.Base(aside), unwrapPathError(err))
	}
	if !wal {
		// The last one is the one that would come back.
		if empties, err := emptiesDatabase(aside, journals[len(journals)-1]); err != nil || !empties {
			return err
		}
	}
	for _, path := range journals {
		// A time stamp for each: they have the same suffix.
		kept, err := freeCopyPath(dbPath, &restoreFailedKind, now)
		if err != nil {
			return err
		}
		if err := renameFile(path, kept+"-journal"); err != nil {
			return fmt.Errorf("move %s out of the way: %w", filepath.Base(path), unwrapPathError(err))
		}
		log.Printf("restore: journal file %s not put back next to the previous database, kept as %s", filepath.Base(path), filepath.Base(kept+"-journal"))
	}
	// On disk before the database comes back, so that a power failure does not
	// leave the two next to each other.
	logSyncDir(filepath.Dir(dbPath))
	return nil
}

// emptiesDatabase reports whether the database file has content and SQLite would
// empty it with the rollback journal at journal (dbpkg.JournalEmptiesDatabase).
func emptiesDatabase(database, journal string) (bool, error) {
	info, err := os.Stat(database)
	if err != nil {
		return false, fmt.Errorf("look at %s: %w", filepath.Base(database), unwrapPathError(err))
	}
	if info.Size() == 0 {
		return false, nil
	}
	empties, err := dbpkg.JournalEmptiesDatabase(journal)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", filepath.Base(journal), unwrapPathError(err))
	}
	return empties, nil
}

// recoverJournalAfterRollback handles journal files that are still aside while
// the main file is at dbPath. Earlier versions left them when moving the
// previous database back was cut off after the main file; this one moves the
// main file last. The last changes may be only in them, so they are moved back,
// and if that fails, the error is an ErrPreviousDatabaseAside: the database must
// not be opened without them.
//
// They stay out of the way if the database went on without them: if it has
// journal files of its own, or if it was written to since or SQLite could empty
// it with them (journalBelongs). Next to a database they do not belong to,
// SQLite would overwrite newer data with them. They are then kept under a name
// with a time stamp, together with a copy of the database file
// (keepJournalsAside), so that they expire and the UI can tell the user
// (keptJournalNotices). If that fails, they stay where they are, and the error
// is an ordinary one, so that the database can be opened; the next start tries
// again.
//
// An empty -wal of the database holds no changes and does not count as a
// journal file of its own (journalInTheWay): a start empties the -wal, and a
// kill leaves it there. It is removed right before the journal comes back.
// A -shm, which is only an index of the -wal, does not count either if the -wal
// is empty or missing. It stays, since nothing with content is written over, and
// a -shm aside gets a time stamp instead of coming back. SQLite builds the index
// again when it opens the database.
func recoverJournalAfterRollback(dbPath, aside string, now time.Time) error {
	var back []string
	foreign := false
	for _, suffix := range dbFileSuffixes[1:] {
		there, err := fileExists(aside + suffix)
		if err != nil {
			return fmt.Errorf("%w: look for %s: %w", ErrPreviousDatabaseAside, filepath.Base(aside+suffix), unwrapPathError(err))
		}
		if !there {
			continue
		}
		belongs, err := journalBelongs(dbPath, aside, suffix)
		if err != nil {
			return fmt.Errorf("%w: look at %s: %w", ErrPreviousDatabaseAside, filepath.Base(aside+suffix), unwrapPathError(err))
		}
		if belongs {
			back = append(back, suffix)
		} else {
			foreign = true
		}
	}
	if len(back) == 0 && !foreign {
		return nil
	}
	ownIndex, err := fileExists(dbPath + "-shm")
	if err != nil {
		return fmt.Errorf("%w: look for %s: %w", ErrPreviousDatabaseAside, filepath.Base(dbPath+"-shm"), unwrapPathError(err))
	}
	isIndex := func(suffix string) bool { return suffix == "-shm" }
	changes := slices.ContainsFunc(back, func(suffix string) bool { return !isIndex(suffix) })
	inTheWay, err := journalInTheWay(dbPath, changes)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPreviousDatabaseAside, err)
	}
	if inTheWay != "" {
		// None of them can come back, whatever the times say.
		log.Printf("restore: journal files of %s not moved back: %s exists", filepath.Base(aside), inTheWay)
		return keepJournalsAside(dbPath, now)
	}
	indexStaysAside := ownIndex && slices.ContainsFunc(back, isIndex)
	if indexStaysAside {
		back = slices.DeleteFunc(back, isIndex)
	}
	var indexErr error
	for _, suffix := range back {
		err := renameFile(aside+suffix, dbPath+suffix)
		if err == nil {
			continue
		}
		err = fmt.Errorf("move journal file %s back: %w", filepath.Base(aside+suffix), unwrapPathError(err))
		if suffix != "-shm" {
			return fmt.Errorf("%w: %w", ErrPreviousDatabaseAside, err)
		}
		indexErr = err // holds no data, SQLite builds it again
	}
	if len(back) > 0 {
		logSyncDir(filepath.Dir(dbPath))
		log.Printf("restore: an interrupted rollback had left journal files of %s; moved them back next to %s", filepath.Base(aside), filepath.Base(dbPath))
	}
	if foreign {
		log.Printf("restore: %s goes on without the journal files left at %s; they do not seem to belong to it", filepath.Base(dbPath), filepath.Base(aside))
	}
	if foreign || indexStaysAside {
		if err := keepJournalsAside(dbPath, now); err != nil {
			return err
		}
	}
	return indexErr
}

// journalInTheWay returns the name of a journal file next to the database at
// dbPath that keeps those aside from coming back, or "" if there is none. With
// changes, that is, if a -wal or -journal is to come back, only a -journal or a
// -wal that is not an empty file is in the way, and an empty -wal is removed.
// Without changes, every journal file is in the way, and nothing is removed.
func journalInTheWay(dbPath string, changes bool) (string, error) {
	suffixes := dbFileSuffixes[1:]
	if changes {
		suffixes = []string{"-journal"}
	}
	for _, suffix := range suffixes {
		if there, err := fileExists(dbPath + suffix); err != nil {
			return "", fmt.Errorf("look for %s: %w", filepath.Base(dbPath+suffix), unwrapPathError(err))
		} else if there {
			return filepath.Base(dbPath + suffix), nil
		}
	}
	if !changes {
		return "", nil
	}
	err := removeEmptyFile(dbPath + "-wal")
	if errors.Is(err, errNotEmpty) {
		return filepath.Base(dbPath + "-wal"), nil
	}
	return "", err
}

// keepDatabaseCopy copies a database file, flushed and compared; a variable so
// tests can make it fail.
var keepDatabaseCopy = dbpkg.KeepDatabase

// keepOpenDatabaseCopy is the same for the database the app has open.
var keepOpenDatabaseCopy = dbpkg.KeepOpenDatabase

// keepJournalsAside renames the journal files that are still aside without
// their main file to "club.db.restore-aside-<stamp>-wal" and so on, so that
// they expire (RemoveExpiredCopies). The database at dbPath goes on without
// them.
//
// Whether they belong to it cannot be told for sure (journalBelongs), and then
// the database lacks changes that are only in them. So the database file is
// first copied as it is, without journal files of its own, to
// "club.db.restore-aside-<stamp>", flushed and compared; only then are the
// journal files renamed. Under one time stamp the two can be opened together
// by hand, and they expire together.
//
// dbPath can be a link to the database, next to which an earlier version left
// the journal files (recoverBesideLinks). The copy holds the whole database in
// clear text, so it is always written next to the database itself and named
// after it, never into the folder of the link, which the user did not choose
// for the database. The journal files stay in the folder they are in and get
// the name of the link with the same time stamp, like a journal that is taken
// over from there (dbpkg.TakeOverLinkJournal).
//
// A -shm alone holds no changes: it only gets a time stamp, as
// "club.db.restore-failed-<stamp>-shm", without a copy of the database.
//
// If the copy fails, nothing is renamed. If a rename fails, the others go back
// and the copy is removed; if one of them cannot go back either, the copy
// stays with it. If this is cut off in between, the copy stays alone and
// expires, and the next call makes a new one.
//
// A restore does the same before it replaces the database
// (keepUnstampedJournals).
func keepJournalsAside(dbPath string, now time.Time) error {
	return keepJournalsAsideWith(dbPath, now, keepDatabaseCopy)
}

// keepJournalsAsideWith is keepJournalsAside with the function that copies the
// database file.
func keepJournalsAsideWith(dbPath string, now time.Time, copyDatabase func(path, kept string) error) error {
	aside := dbPath + asideSuffix
	var present []string
	changes := false
	for _, suffix := range dbFileSuffixes[1:] {
		there, err := fileExists(aside + suffix)
		if err != nil {
			return fmt.Errorf("look for %s: %w", filepath.Base(aside+suffix), unwrapPathError(err))
		}
		if there {
			present = append(present, suffix)
			changes = changes || suffix != "-shm"
		}
	}
	if len(present) == 0 {
		return nil
	}
	if !changes {
		kept, err := freeCopyPath(dbPath, &restoreFailedKind, now)
		if err != nil {
			return err
		}
		if err := moveTogether(aside, kept, present); err != nil {
			return err
		}
		logSyncDir(filepath.Dir(dbPath))
		log.Printf("restore: %s, which holds no changes, kept as %s", filepath.Base(aside+"-shm"), filepath.Base(kept+"-shm"))
		return nil
	}
	loc, err := dbpkg.Locate(dbPath)
	if err != nil {
		return fmt.Errorf("journal files of %s stay there: %w", filepath.Base(aside), err)
	}
	kept, keptDatabase, err := freeAsidePaths(dbPath, loc.Path, now)
	if err != nil {
		return err
	}
	if err := copyDatabase(loc.Path, keptDatabase); err != nil {
		return fmt.Errorf("journal files of %s stay there: copy %s to %s: %w",
			filepath.Base(aside), filepath.Base(loc.Path), filepath.Base(keptDatabase), unwrapPathError(err))
	}
	if err := moveTogether(aside, kept, present); err != nil {
		// A journal file that could not go back has its time stamp. Without the
		// copy nothing would tell the user about it.
		for _, suffix := range dbFileSuffixes[1:] {
			if there, lerr := nameExists(kept + suffix); there || lerr != nil {
				log.Printf("restore: %s could not be renamed back; the copy %s of %s stays with it",
					filepath.Base(kept+suffix), filepath.Base(keptDatabase), filepath.Base(loc.Path))
				return err
			}
		}
		if rerr := removeFile(keptDatabase); rerr != nil {
			log.Printf("restore: could not remove %s again: %v", filepath.Base(keptDatabase), unwrapPathError(rerr))
		}
		return err
	}
	logSyncDir(filepath.Dir(dbPath))
	log.Printf("restore: journal files left at %s kept as %s, with a copy of %s as it is now next to it as %s; changes that are only in them are missing in the database",
		filepath.Base(aside), filepath.Base(kept), filepath.Base(loc.Path), filepath.Base(keptDatabase))
	return nil
}

// freeAsidePaths returns the names keepJournalsAside gives the journal files
// that are aside next to dbPath, and the copy of the database at target, which
// dbPath is or leads to: both with the same time stamp, and neither in use. If
// a name is taken, it tries the next time stamp.
func freeAsidePaths(dbPath, target string, now time.Time) (journals, database string, err error) {
	kind := &restoreAsideKind
	for i := range maxCopyNameTries {
		at := now.Add(time.Duration(i) * kind.step())
		journals = filepath.Join(filepath.Dir(dbPath), kind.fileName(dbPath, at))
		database = filepath.Join(filepath.Dir(target), kind.fileName(target, at))
		if !anyDBFileExists(journals) && !anyDBFileExists(database) && !anyDBFileExists(database+dbpkg.TempBackupSuffix) {
			return journals, database, nil
		}
	}
	return "", "", fmt.Errorf("no free name for the %s", kind.what)
}

// journalBelongs reports whether the journal file aside with this suffix can
// still belong to the database at dbPath, that is, whether that one was not
// written to without it:
//
//   - "-wal": the database has not changed after it. Changes go to the -wal
//     first, and a database closed in good order has none. Exception: a
//     checkpoint writes the database after the -wal too. One that was cut off
//     leaves the database newer than a -wal it still needs, and this rule
//     takes that -wal for a foreign one. The two cannot be told apart by
//     their times, so a -wal that does not come back is kept with a copy of
//     the database file (keepJournalsAside).
//   - "-journal": the database is not in WAL mode, and the journal is not one
//     written for an empty file, with which SQLite would empty the database.
//     The reasons are the same as in keepForeignJournals. The time says nothing
//     here, since SQLite writes this file before the database.
//   - "-shm": it goes with the -wal.
func journalBelongs(dbPath, aside, suffix string) (bool, error) {
	if suffix == "-journal" {
		wal, err := inWALMode(dbPath)
		if err != nil || wal {
			return false, err
		}
		empties, err := emptiesDatabase(dbPath, aside+suffix)
		return err == nil && !empties, err
	}
	journal, err := os.Stat(aside + "-wal")
	if suffix == "-shm" && errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	main, err := os.Stat(dbPath)
	if err != nil {
		return false, err
	}
	return !main.ModTime().After(journal.ModTime()), nil
}

// inWALMode reads from the header of the database file at path whether it is in
// WAL mode (https://www.sqlite.org/fileformat.html, "File format version
// numbers").
func inWALMode(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	header := make([]byte, 20)
	if _, err := io.ReadFull(f, header); errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return header[18] == 2, nil
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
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
	case errors.Is(err, dbpkg.ErrUnexpectedSchema):
		return invalidBackup(err.Error())
	default:
		return &restoreFailure{http.StatusInternalServerError, "RESTORE_FAILED", "failed to check backup: " + err.Error()}
	}
}

// copyCurrentDatabase keeps a copy of the current database at copyPath, only
// readable by the owner and synced to disk. With an open connection it writes
// a consistent snapshot; without one (the database failed to open at start)
// it copies the files as they are and then tries to fold the journal into the
// copy. Nothing is copied if there is no database yet; copied reports whether
// a copy was written. On failure no part of the copy is left behind.
func copyCurrentDatabase(ctx context.Context, conn *sql.DB, dbPath, copyPath string) (copied bool, err error) {
	if conn == nil {
		if _, statErr := os.Stat(dbPath); errors.Is(statErr, os.ErrNotExist) {
			return false, nil
		} else if statErr != nil {
			return false, statErr
		}
	}
	// Create the file first with tight permissions: VACUUM INTO accepts an
	// existing empty file and would otherwise create it with the default
	// mode. O_EXCL also keeps an existing file from being overwritten, so it
	// is only removed below once it is ours.
	f, err := os.OpenFile(copyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(copyPath)
		return false, err
	}
	defer func() {
		if err != nil {
			removeDBFiles(copyPath)
		}
	}()

	if conn != nil {
		if _, err := conn.ExecContext(ctx, `VACUUM INTO ?`, copyPath); err != nil {
			return false, err
		}
	} else {
		if err := copyRawDatabase(dbPath, copyPath); err != nil {
			return false, err
		}
		consolidateCopy(ctx, copyPath)
	}
	for _, suffix := range dbFileSuffixes {
		if _, statErr := os.Stat(copyPath + suffix); errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if err := syncFile(copyPath + suffix); err != nil {
			return false, err
		}
	}
	logSyncDir(filepath.Dir(copyPath))
	return true, nil
}

// copyRawDatabase copies the database files at dbPath to copyPath, whose main
// file already exists and is empty.
func copyRawDatabase(dbPath, copyPath string) error {
	for _, suffix := range dbFileSuffixes {
		if suffix == "-shm" {
			continue // shared-memory index, rebuilt on open
		}
		if _, err := os.Stat(dbPath + suffix); errors.Is(err, os.ErrNotExist) {
			continue
		}
		flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
		if suffix == "" {
			flags = os.O_WRONLY | os.O_TRUNC
		}
		if err := copyFile(dbPath+suffix, copyPath+suffix, flags); err != nil {
			return err
		}
	}
	return nil
}

// consolidateCopy opens the raw copy once so SQLite writes a WAL into it or
// rolls back an unfinished transaction from the journal, and switches it to a
// rollback journal so that it ends up as one standalone file. It is best
// effort: if the copy cannot be opened (for example because the database is
// damaged), the raw files stay as they are and belong together.
func consolidateCopy(ctx context.Context, copyPath string) {
	conn, err := openCopy(copyPath)
	if err != nil {
		log.Printf("restore: could not open the copy %s to make it standalone: %v", filepath.Base(copyPath), unwrapPathError(err))
		return
	}
	conn.SetMaxOpenConns(1)
	for _, stmt := range []string{`PRAGMA wal_checkpoint(TRUNCATE)`, `PRAGMA journal_mode=DELETE`} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			log.Printf("restore: could not make the copy %s standalone (%s): %v", filepath.Base(copyPath), stmt, unwrapPathError(err))
			break
		}
	}
	if err := conn.Close(); err != nil {
		log.Printf("restore: closing the copy %s: %v", filepath.Base(copyPath), unwrapPathError(err))
	}
	_ = os.Remove(copyPath + "-shm")
	for _, suffix := range []string{"-wal", "-journal"} {
		if _, err := os.Stat(copyPath + suffix); err == nil {
			log.Printf("restore: the copy %s still needs %s next to it", filepath.Base(copyPath), filepath.Base(copyPath+suffix))
		}
	}
}

// openCopy opens a raw copy of a database that failed to open, so its schema
// is not trusted: trusted_schema(0) keeps triggers and views in it from
// calling functions with side effects, as in db.Open.
func openCopy(copyPath string) (*sql.DB, error) {
	q := url.Values{}
	q.Add("_pragma", "trusted_schema(0)")
	return dbpkg.OpenExisting(copyPath, q)
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// logSyncDir syncs a directory so that renames and new files in it survive a
// power loss. Windows cannot sync directories; NTFS journals the metadata.
func logSyncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	d, err := os.Open(dir)
	if err != nil {
		log.Printf("restore: sync of the database directory failed: %v", unwrapPathError(err))
		return
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		log.Printf("restore: sync of the database directory failed: %v", unwrapPathError(err))
	}
}

func copyFile(src, dst string, flags int) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, flags, 0o600)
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

// carryOverSyncState brings the restored database's sync state up to the
// replaced one's; a variable so tests can make it fail.
var carryOverSyncState = club.CarryOverSyncState

// readPreviousSyncState reads the sync state of the database a restore
// replaces; a variable so tests can make it fail.
var readPreviousSyncState = club.ReadPreviousSyncState

// restorePauseTimeout is how long RestoreDatabase waits for running sync runs
// and admin actions to end; a variable so tests can shorten it.
var restorePauseTimeout = 30 * time.Second

// switchPauseTimeout is how long a database switch waits for running sync
// runs and admin actions to end; a variable so tests can shorten it.
var switchPauseTimeout = 30 * time.Second

// beforeRestorePause is called by RestoreDatabase after the upload was
// checked, right before it pauses the collaboration service; tests use it to
// switch the database in that window, and as the sign that the upload was
// received and not refused before. nil outside tests.
var beforeRestorePause func()

// beforeSwap is called by RestoreDatabase right before the switch, after the
// copy of the current database was made; tests use it to write to the current
// database in that window. nil outside tests.
var beforeSwap func()

// previousSyncState reads the sync state of the database at dbPath that a
// restore is about to replace (docs/sync-protocol.md §8.4). It is called after
// the last connection to it was closed, so nothing committed before is
// missed. If the state cannot be read it is unknown (nil): a restored club
// then stays blocked, but the data itself can still be restored.
func previousSyncState(ctx context.Context, dbPath string) *club.PreviousSyncState {
	conn, err := dbpkg.Open(ctx, dbPath)
	if err != nil {
		log.Printf("restore: opening the current database to read its sync state failed, a restored club stays blocked: %v", LogErr(err, dbPath))
		return nil
	}
	defer conn.Close()
	prev, err := readPreviousSyncState(ctx, conn)
	if err != nil {
		log.Printf("restore: reading the sync state of the current database failed, a restored club stays blocked: %v", LogErr(err, dbPath))
		return nil
	}
	return prev
}

// swapInRestored replaces the database at dbPath with the staged file. The
// caller holds a.dbMu and the pause of the collaboration service. The order of
// the steps makes sure that a restored database without the sync state of the
// one it replaces is never used, also after a crash or power loss
// (docs/sync-protocol.md §8.4):
//
//  1. close the current database and read its sync state;
//  2. migrate the staged file and carry the sync state over into it
//     (prepareRestored), write all of it into its main file, close it and
//     flush it to disk;
//  3. move the current database aside and the staged file to dbPath;
//  4. open it, give the copy made before its migration its automatic name;
//  5. give the files aside a time stamp and only then delete them.
//
// Until step 3 the current database stays untouched at dbPath, and the staged
// file is a leftover the next start deletes (RemoveRestoreStaging). A crash
// within step 3 leaves no database at dbPath, and the next start moves the
// current one back (RecoverInterruptedRestore). From then on the database at
// dbPath is complete by itself. If a step up to 4 fails, the previous database
// is put back where it was moved, and reopened.
//
// From step 4 on the restore has succeeded, whatever happens to the files
// aside. If the app crashes before they have a time stamp, or if they cannot
// be renamed, the next start gives them one (RecoverInterruptedRestore). If
// they cannot be deleted, they expire after 30 days (RemoveExpiredCopies).
//
// Before this, journal files aside that may hold changes of the current database
// must have been kept with a copy of it (keepUnstampedJournals).
func (a *API) swapInRestored(ctx context.Context, dbPath, staged string) error {
	aside := dbPath + asideSuffix
	if _, err := keepLeftovers(dbPath, time.Now()); err != nil {
		return fmt.Errorf("keep files of an interrupted restore: %w", err)
	}

	// Without an open database the sync state of the replaced one is
	// unknown, and a restored club stays blocked.
	var prev *club.PreviousSyncState
	hadConn := a.conn != nil
	if hadConn {
		old := a.conn
		a.conn, a.st = nil, nil
		if err := old.Close(); err != nil {
			return a.reopen(ctx, dbPath, hadConn, fmt.Errorf("close current database: %w", err))
		}
		prev = previousSyncState(ctx, dbPath)
	}
	for _, release := range a.openCopies {
		release()
	}
	a.openCopies = nil
	restoreStep("previous closed")

	backup, reason, err := prepareRestored(ctx, dbPath, staged, prev)
	if err != nil {
		return a.reopen(ctx, dbPath, hadConn, err)
	}
	restoreStep("prepared")

	moved, err := moveDBFiles(dbPath, aside)
	if err != nil {
		return a.rollback(ctx, dbPath, aside, moved, hadConn, fmt.Errorf("move current database aside: %w", err))
	}
	restoreStep("previous aside")
	if err := renameFile(staged, dbPath); err != nil {
		return a.rollback(ctx, dbPath, aside, moved, hadConn, fmt.Errorf("move restored database into place: %w", err))
	}
	restoreStep("swapped")
	conn, err := openSwapped(ctx, dbPath)
	if err != nil {
		cause := fmt.Errorf("open restored database: %w", err)
		// Every file of the previous database was moved aside, so all files
		// at dbPath now belong to the restored one. If one stays, the
		// previous database is not moved next to it: SQLite could take a
		// foreign journal for its own.
		if err := removeSwapped(dbPath); err != nil {
			return fmt.Errorf("%w; removing it failed, the previous database is at %s: %v", cause, aside, err)
		}
		return a.rollback(ctx, dbPath, aside, moved, hadConn, cause)
	}
	if reason != "" {
		log.Printf("restore: sync of the restored club is blocked (%s)", reason)
	}
	a.conn, a.st, a.openErr = conn, store.New(conn), nil
	// The switch is final. Only now the copy from before the migration of
	// this database takes its place among the backups of the database at
	// dbPath, and old ones are rotated.
	backup.Adopt(dbPath)
	restoreStep("backup adopted")
	// The files aside are deleted only once the renames are on disk.
	syncErr := syncDir(filepath.Dir(dbPath))
	if syncErr != nil {
		log.Printf("restore: sync of the database directory failed, the previous database is kept aside: %v", unwrapPathError(syncErr))
	}
	kept, err := keepLeftovers(dbPath, time.Now())
	if err != nil {
		log.Printf("restore: the previous database stays aside until the next start: %v", LogErr(err, dbPath))
		return nil
	}
	restoreStep("aside stamped")
	if syncErr == nil && len(kept.files) > 0 {
		// A failure is logged there.
		_ = removeCopy(filepath.Dir(dbPath), kept, "the restore is finished")
	}
	return nil
}

// prepareRestored makes the staged file ready to take the place of the
// database at dbPath: it migrates it, carries the sync state prev over into it
// and closes it with everything in its main file and on disk. It returns the
// copy made before the migration, and why sync of the restored club is
// blocked, if it is. It never touches the database at dbPath. On an error the
// staged file must not be used; the caller deletes it.
func prepareRestored(ctx context.Context, dbPath, staged string, prev *club.PreviousSyncState) (dbpkg.RestoredBackup, string, error) {
	backupPath, err := restoredBackupPath(dbPath, time.Now())
	if err != nil {
		return dbpkg.RestoredBackup{}, "", err
	}
	conn, backup, err := openRestored(ctx, staged, backupPath)
	if err != nil {
		return backup, "", fmt.Errorf("open restored database: %w", err)
	}
	restoreStep("migrated")
	reason, err := carryOverSyncState(ctx, conn, prev)
	if err != nil {
		_ = conn.Close()
		return backup, "", fmt.Errorf("carry over sync state: %w", err)
	}
	restoreStep("carried over")
	if err := closeFlushed(ctx, conn, staged); err != nil {
		return backup, "", fmt.Errorf("write restored database to disk: %w", err)
	}
	return backup, reason, nil
}

// Tests replace these to reach the error paths of a restore.
var (
	// openRestored opens and migrates the staged file.
	openRestored = dbpkg.OpenRestored
	// closeFlushed closes the staged file with everything on disk.
	closeFlushed = dbpkg.CloseFlushed
	// openSwapped opens the restored database at its final place.
	openSwapped = dbpkg.Open
	// syncDir flushes the directory of the database.
	syncDir = dbpkg.SyncDir
	// restoreStep is called after each step of a restore with its name; tests
	// use it to look at the files a crash at that point would leave.
	restoreStep = func(string) {}
)

// removeSwapped deletes the restored database at dbPath after it could not be
// opened there, the main file last. If this is cut off, the next start either
// uses the main file, which holds the whole database (prepareRestored), or
// moves the previous one back without a foreign journal file next to it.
func removeSwapped(dbPath string) error {
	for _, suffix := range dbFileSuffixesMainLast {
		if err := os.Remove(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// maxCopyNameTries bounds the time stamps freeCopyPath tries when a name is
// taken.
const maxCopyNameTries = 100

// restoredBackupPath names the copy of a restored database that is written
// before it is migrated: "<database file name>.discarded-restore-<stamp>".
// The copy holds the restored database, not the current one. Under a name of
// the current database's pre-migration backups, the next update after a failed
// or interrupted restore would keep it as the newest backup of its schema
// version and delete the current database's own backup from before its update.
// Under this name RemoveExpiredCopies deletes it after 30 days, like the other
// copies a restore leaves. After a successful switch it gets its automatic
// name (db.RestoredBackup.Adopt).
func restoredBackupPath(dbPath string, now time.Time) (string, error) {
	return freeCopyPath(dbPath, &restoreDiscardedKind, now)
}

// freeCopyPath returns a path for a copy of the given kind made now that neither
// a file nor a temporary copy uses yet. If a name is taken, it tries the next
// time stamp.
func freeCopyPath(dbPath string, kind *copyKind, now time.Time) (string, error) {
	for i := range maxCopyNameTries {
		path := filepath.Join(filepath.Dir(dbPath), kind.fileName(dbPath, now.Add(time.Duration(i)*kind.step())))
		if !anyDBFileExists(path) && !anyDBFileExists(path+dbpkg.TempBackupSuffix) {
			return path, nil
		}
	}
	return "", fmt.Errorf("no free name for the %s", kind.what)
}

// anyDBFileExists reports whether path or one of its journal files exists,
// or whether that cannot be told.
func anyDBFileExists(path string) bool {
	for _, suffix := range dbFileSuffixes {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

// keepLeftovers renames the files of a previous database that a restore left
// aside to a name with the time stamp now, so that they are neither lost nor in
// the way, and returns them as a copy; without files it is empty. The
// pre-restore copy of that run is usually the same data, but these files may
// be the only copy if the run stopped half-way. RemoveExpiredCopies deletes
// them after 30 days, so it must only be called for a database that was
// replaced or while another one is in use.
//
// The files stay together. If one cannot be renamed, the others go back. If
// that is cut off, the main file, renamed last, is still aside, and the next
// call goes on with the time stamp the journal files already have. Journal
// files aside without a main file are kept as ".restore-failed-": under
// ".restore-old-" they could be taken for such a cut-off copy.
//
// It makes no copy of the database for journal files without a main file. Those
// that may hold changes of the database in use are kept by keepJournalsAside
// instead, on a start (recoverJournalAfterRollback) and before a restore
// (keepUnstampedJournals). What comes here is a -shm alone, or files of a
// database that had no main file when the restore began.
func keepLeftovers(dbPath string, now time.Time) (dbCopy, error) {
	aside := dbPath + asideSuffix
	var present []string
	for _, suffix := range dbFileSuffixesMainLast {
		there, err := fileExists(aside + suffix)
		if err != nil {
			return dbCopy{}, fmt.Errorf("look for %s: %w", filepath.Base(aside+suffix), unwrapPathError(err))
		}
		if there {
			present = append(present, suffix)
		}
	}
	if len(present) == 0 {
		return dbCopy{}, nil
	}
	kind, kept := &restoreOldKind, ""
	if present[len(present)-1] != "" {
		kind = &restoreFailedKind
	} else {
		var err error
		if kept, err = cutOffCopy(dbPath, present); err != nil {
			return dbCopy{}, err
		}
	}
	if kept == "" {
		var err error
		if kept, err = freeCopyPath(dbPath, kind, now); err != nil {
			return dbCopy{}, err
		}
	}
	if err := moveTogether(aside, kept, present); err != nil {
		return dbCopy{}, err
	}
	c := dbCopy{kind: kind, name: filepath.Base(kept)}
	for _, suffix := range dbFileSuffixesMainLast {
		if there, err := fileExists(kept + suffix); err != nil || there {
			c.files = append(c.files, c.name+suffix)
		}
	}
	log.Printf("restore: files of the previous database left aside kept as %s", strings.Join(c.files, ", "))
	return c, nil
}

// cutOffCopy finds the copy that a keepLeftovers cut off half-way began for the
// database aside, whose files have the suffixes present: journal files with a
// time stamp whose main file is missing. It returns its path, or "" if there
// is none. Journal files are never matched with another database: a file of
// the copy must not still be aside, and the database aside must not have been
// written to after the time stamp. Nor may they belong to a copy whose time
// stamp was being changed (restampCopies).
func cutOffCopy(dbPath string, present []string) (string, error) {
	info, err := os.Stat(dbPath + asideSuffix)
	if err != nil {
		return "", fmt.Errorf("look for the previous database: %w", unwrapPathError(err))
	}
	copies, err := listCopies(dbPath, &restoreOldKind)
	if err != nil {
		return "", fmt.Errorf("look for a copy cut off half-way: %w", unwrapPathError(err))
	}
	begun, err := listRestamps(dbPath, &restoreOldKind)
	if err != nil {
		return "", fmt.Errorf("look for a copy renamed half-way: %w", unwrapPathError(err))
	}
	// The newest one.
	for i := len(copies) - 1; i >= 0; i-- {
		c := copies[i]
		same := !info.ModTime().After(c.created) && !inRestamp(begun, c.name)
		for _, suffix := range present {
			same = same && !slices.Contains(c.files, c.name+suffix)
		}
		if same && !slices.Contains(c.files, c.name) {
			return filepath.Join(filepath.Dir(dbPath), c.name), nil
		}
	}
	return "", nil
}

// rollback moves the previous database files back and reopens them. The main
// file goes last, as in movePreviousBack, so that the next start or switch goes
// on if this is cut off.
func (a *API) rollback(ctx context.Context, dbPath, aside string, moved []string, hadConn bool, cause error) error {
	var back []string
	for _, suffix := range dbFileSuffixesMainLast {
		if slices.Contains(moved, suffix) {
			back = append(back, suffix)
		}
	}
	if err := moveTogether(aside, dbPath, back); err != nil {
		return fmt.Errorf("%w; moving the previous database back failed, it should be at %s: %v", cause, aside, err)
	}
	logSyncDir(filepath.Dir(dbPath))
	return a.reopen(ctx, dbPath, hadConn, cause)
}

// reopen opens the previous database again if one was open before. It never
// creates an empty one in its place.
func (a *API) reopen(ctx context.Context, dbPath string, hadConn bool, cause error) error {
	if !hadConn {
		return cause
	}
	if there, err := fileExists(dbPath); err != nil {
		return fmt.Errorf("%w; reopening the previous database failed: %v", cause, unwrapPathError(err))
	} else if !there {
		return fmt.Errorf("%w; reopening the previous database failed: %s is missing", cause, filepath.Base(dbPath))
	}
	conn, err := dbpkg.Open(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("%w; reopening the previous database failed: %v", cause, err)
	}
	a.conn, a.st, a.openErr = conn, store.New(conn), nil
	return cause
}

// moveDBFiles renames the database files at from to to and returns the
// suffixes it moved.
func moveDBFiles(from, to string) ([]string, error) {
	return moveFiles(from, to, dbFileSuffixes, false)
}

// moveTogether renames the database files at from to to in the given order of
// suffixes. If one fails, it renames the others back, so that the files of a
// database are not separated. If the main file is among the suffixes, it must
// exist. Its error names files without their directory.
func moveTogether(from, to string, suffixes []string) error {
	moved, err := moveFiles(from, to, suffixes, true)
	if err == nil {
		return nil
	}
	for i := len(moved) - 1; i >= 0; i-- {
		if err := renameFile(to+moved[i], from+moved[i]); err != nil {
			log.Printf("restore: could not rename %s back to %s: %v", filepath.Base(to+moved[i]), filepath.Base(from+moved[i]), unwrapPathError(err))
		}
	}
	return fmt.Errorf("rename %s to %s: %w", filepath.Base(from), filepath.Base(to), unwrapPathError(err))
}

// moveFiles renames the database files at from to to in the given order of
// suffixes and returns the suffixes it moved. Files that do not exist are
// skipped; with needMain a missing main file is an error.
func moveFiles(from, to string, suffixes []string, needMain bool) ([]string, error) {
	var moved []string
	for _, suffix := range suffixes {
		if _, err := os.Stat(from + suffix); errors.Is(err, os.ErrNotExist) && !(needMain && suffix == "") {
			continue
		}
		if err := renameFile(from+suffix, to+suffix); err != nil {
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
