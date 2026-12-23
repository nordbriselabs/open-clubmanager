package db_test

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/handlers"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

const testSecret = "test-secret"

// mountedApp is an app whose database is on a drive mounted in a folder. The
// configured path is a link to it there.
type mountedApp struct {
	api    *handlers.API
	link   string // links/club.db
	volume string // the folder that is mounted
	mount  string // where it is mounted
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return data
}

// writeClub writes a database with one group of that name. The group is only in
// the journal, which goes to journal+"-wal"; without journal it is in the
// database file.
func writeClub(t *testing.T, path, journal, name string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src.db")
	conn, err := db.Open(context.Background(), src)
	must(t, err)
	defer conn.Close()
	_, err = conn.Exec(`INSERT INTO groups (id, name, created_at, updated_at) VALUES ('g1', ?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, name)
	must(t, err)
	if journal == "" {
		must(t, db.CheckpointWAL(context.Background(), conn))
	} else {
		must(t, os.WriteFile(journal+"-wal", readFile(t, src+"-wal"), 0o600))
	}
	must(t, os.WriteFile(path, readFile(t, src), 0o600))
	hourAgo := time.Now().Add(-time.Hour)
	must(t, os.Chtimes(path, hourAgo, hourAgo))
}

// clubName reads the name of the group in the database at path.
func clubName(t *testing.T, path string) string {
	t.Helper()
	conn, err := sql.Open("sqlite", path)
	must(t, err)
	defer conn.Close()
	var name string
	must(t, conn.QueryRow(`SELECT name FROM groups WHERE id = 'g1'`).Scan(&name))
	return name
}

// startMountedApp starts the app after an update. As on Windows, the version
// before left its journal next to the link.
func startMountedApp(t *testing.T) *mountedApp {
	t.Helper()
	// Not t.TempDir: the API keeps the database open, and then Windows cannot
	// delete the folder.
	root, err := os.MkdirTemp("", "mounted")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	a := &mountedApp{
		link:   filepath.Join(root, "links", "club.db"),
		volume: filepath.Join(root, "volume"),
		mount:  filepath.Join(root, "mounted"),
	}
	must(t, os.Mkdir(filepath.Dir(a.link), 0o700))
	must(t, os.Mkdir(a.volume, 0o700))
	must(t, os.Symlink(a.volume, a.mount))
	db.MountedFolders(t, "mounted")
	must(t, os.Symlink(filepath.Join(a.mount, "club.db"), a.link))
	writeClub(t, filepath.Join(a.volume, "club.db"), a.link, "Jugend")

	must(t, handlers.RecoverInterruptedRestore(a.link, time.Now()))
	handlers.RemoveRestoreStaging(a.link)
	conn, err := db.Open(context.Background(), a.link)
	must(t, err)
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(root, "config.json"))
	a.api = handlers.New(&config.Config{JWTSecret: testSecret, DatabasePath: a.link}, conn)
	return a
}

func (a *mountedApp) call(t *testing.T, handler http.HandlerFunc, contentType string, body *bytes.Buffer) *httptest.ResponseRecorder {
	t.Helper()
	token, err := auth.NewToken("user@example.org", openapi.ADMIN, testSecret)
	must(t, err)
	req := httptest.NewRequest(http.MethodPost, "/", body)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	auth.Middleware(testSecret)(handler).ServeHTTP(rec, req)
	return rec
}

// restore restores a backup of a club with a group of that name.
func (a *mountedApp) restore(t *testing.T, name string) *httptest.ResponseRecorder {
	t.Helper()
	backup := filepath.Join(t.TempDir(), "backup.db")
	writeClub(t, backup, "", name)
	var archive, body bytes.Buffer
	zw := zip.NewWriter(&archive)
	w, err := zw.Create("clubmanager.db")
	must(t, err)
	_, err = w.Write(readFile(t, backup))
	must(t, err)
	must(t, zw.Close())
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("backup", "backup.zip")
	must(t, err)
	_, err = fw.Write(archive.Bytes())
	must(t, err)
	must(t, mw.Close())
	return a.call(t, a.api.RestoreDatabase, mw.FormDataContentType(), &body)
}

func (a *mountedApp) switchTo(t *testing.T, path string) {
	t.Helper()
	body, err := json.Marshal(openapi.SetDbPathRequest{DbPath: path})
	must(t, err)
	if rec := a.call(t, a.api.SetDbPath, "application/json", bytes.NewBuffer(body)); rec.Code != http.StatusOK {
		t.Fatalf("switch to %s: %d %s", filepath.Base(path), rec.Code, rec.Body)
	}
}

func (a *mountedApp) assertLink(t *testing.T) {
	t.Helper()
	if to, err := os.Readlink(a.link); err != nil || filepath.Dir(to) != a.mount {
		t.Errorf("the link leads to %q, %v", to, err)
	}
}

// Start with the journal next to the link, restore, switch and restart work if
// EvalSymlinks cannot follow the path of the database (#605).
func TestAppWithDatabaseOnMountedDrive(t *testing.T) {
	a := startMountedApp(t)
	target := filepath.Join(a.volume, "club.db")
	if got := clubName(t, target); got != "Jugend" {
		t.Fatalf("after the start: %q; the change in the journal next to the link is lost", got)
	}

	if rec := a.restore(t, "Senioren"); rec.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}
	a.assertLink(t)
	if got := clubName(t, target); got != "Senioren" {
		t.Errorf("after the restore: %q", got)
	}
	copies, err := filepath.Glob(filepath.Join(a.volume, "club.pre-restore-*.db"))
	if err != nil || len(copies) != 1 {
		t.Fatalf("copies next to the database: %v, %v; want one", copies, err)
	}
	if got := clubName(t, copies[0]); got != "Jugend" {
		t.Errorf("the copy holds %q", got)
	}

	other := filepath.Join(filepath.Dir(a.link), "other.db")
	writeClub(t, other, "", "Kinder")
	a.switchTo(t, other)
	a.switchTo(t, a.link)
	a.assertLink(t)
	if rec := a.restore(t, "Turnen"); rec.Code != http.StatusOK {
		t.Fatalf("restore after the switch: %d %s", rec.Code, rec.Body)
	}
	if got, otherGot := clubName(t, target), clubName(t, other); got != "Turnen" || otherGot != "Kinder" {
		t.Errorf("after the switch and restore: %q and %q in the other database", got, otherGot)
	}

	must(t, handlers.RecoverInterruptedRestore(a.link, time.Now()))
	conn, err := db.Open(context.Background(), a.link)
	must(t, err)
	defer conn.Close()
	file, err := db.MainFile(context.Background(), conn)
	must(t, err)
	if !db.SameFile(file, target) {
		t.Error("the restart opened another file")
	}
}

// The link was turned to another file on the mounted drive while the database
// is open: a restore would replace that file without a copy.
func TestRestoreRefusesTurnedLinkOnMountedDrive(t *testing.T) {
	a := startMountedApp(t)
	other := filepath.Join(a.volume, "other.db")
	writeClub(t, other, "", "Kinder")
	must(t, os.Remove(a.link))
	must(t, os.Symlink(filepath.Join(a.mount, "other.db"), a.link))
	rec := a.restore(t, "Senioren")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "RESTORE_FAILED") {
		t.Errorf("restore: %d %s, want RESTORE_FAILED", rec.Code, rec.Body)
	}
	if got := clubName(t, other); got != "Kinder" {
		t.Errorf("the other database holds %q", got)
	}
	if got := clubName(t, filepath.Join(a.volume, "club.db")); got != "Jugend" {
		t.Errorf("the open database holds %q", got)
	}
}
