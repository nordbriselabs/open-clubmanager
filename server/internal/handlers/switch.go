package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"path/filepath"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

var (
	// errSwitchBusy: a request still used the database after
	// switchPauseTimeout.
	errSwitchBusy = errors.New("the database is still in use")
	// errSwitchNotSaved: the new path could not be saved.
	errSwitchNotSaved = errors.New("save the database path")
)

// Tests replace these to reach the error paths of a switch.
var (
	// readSwitchedSyncState reads the sync state of the database in use so far.
	readSwitchedSyncState = club.ReadPreviousSyncState
	// carryOverSwitched prepares the sync state of the chosen database.
	carryOverSwitched = club.CarryOverSwitched
	// switchStep is called after each step of a switch with its name.
	switchStep = func(string) {}
)

// openDatabase makes the SQLite database at path the active one and saves the
// path. The caller holds passwordMu and the pause of the collaboration service.
// The order of the steps makes sure that a chosen database of the same club is
// never used, also after a crash or power loss, without the sync state of the
// one in use so far (docs/sync-protocol.md §8.4):
//
//  1. take the only connection of the current database, so that running
//     requests end and no other one can write to it, and block new requests;
//  2. read the sync state of the current database;
//  3. open the chosen one, migrate it and carry the state over into it, in one
//     transaction that is on disk before the next step;
//  4. save the new path, which a start uses from then on;
//  5. use the chosen database and close the previous one.
//
// Until step 5 the current database stays open. If a step fails, its
// connection is given back and everything goes on as before; nothing was
// written to it. Without an open database there is no state to carry over.
//
// Choosing the file already in use again, also through a link, does not change
// its sync state. Journal files that a cut-off restore left aside stay there
// until the next start, since the database is open. A link with a journal next
// to it that may hold changes is refused for the same reason
// (dbpkg.CheckLinkJournal), and so is a name with a -journal next to it that would
// empty the database (dbpkg.CheckForeignJournal).
//
// If there is no database at path, but a cut-off restore left the previous one
// aside there, that one is moved back and opened. If that fails, nothing is
// opened: an empty database at path would make the next start take the previous
// one for a leftover that expires (RecoverInterruptedRestore).
//
// If path is a link, this happens at its target, and path itself is saved. A
// link that cannot be followed is refused.
//
// If the setup is done, no database is open and none is at the saved path, also
// none aside, a database is created there only with confirmMissing; without it
// the error is errDatabaseFileMissing and nothing was created (missing.go).
// Another path and the first setup need no confirmation.
//
// If there is no database at path, but a journal file that may be the last
// trace of one, nothing is created there, confirmed or not, also not at another
// path or during the first setup (journalWithoutDatabase).
func (a *API) openDatabase(ctx context.Context, path string, confirmMissing bool) error {
	// Only a holder of the pause replaces a.conn, so it stays the same here.
	a.dbMu.RLock()
	old := a.conn
	a.dbMu.RUnlock()

	// Before a.dbMu: a running request may need that lock to finish.
	var held *sql.Conn
	if old != nil {
		var err error
		waitCtx, cancel := context.WithTimeout(ctx, switchPauseTimeout)
		held, err = old.Conn(waitCtx)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			return errSwitchBusy
		}
		if err != nil {
			return fmt.Errorf("use the current database: %w", err)
		}
		defer held.Close()
	}
	// From here on the switch is not cut off when the client goes away.
	ctx = context.WithoutCancel(ctx)
	a.dbMu.Lock()
	defer a.dbMu.Unlock()

	var prev *club.PreviousSyncState
	same := false
	if held != nil {
		// The file SQLite has open, not the configured path: a link there may
		// lead somewhere else by now.
		file, err := dbpkg.MainFile(ctx, held)
		if err != nil {
			return err
		}
		same = dbpkg.SameFile(file, dbpkg.CleanPath(path))
		if same && samePath(path, a.databasePath()) {
			return a.saveDatabasePath(path)
		}
		// SQLite names the journal after the path. If the chosen path is
		// another name of this file, changes still in the journal would be
		// missing there.
		if err := dbpkg.CheckpointWAL(ctx, held); err != nil {
			if same {
				return fmt.Errorf("write the journal into the database: %w", err)
			}
			log.Printf("switch database: journal of the previous database not written into it: %v", err)
		}
		if !same {
			if prev, err = readSwitchedSyncState(ctx, held); err != nil {
				return fmt.Errorf("read the sync state of the current database: %w", err)
			}
		}
	}
	switchStep("previous read")

	// Open would create an empty database where one is missing. If a cut-off
	// restore left the previous database aside there, that one comes back. Not
	// if path is another name of the open database: it is not missing, and a
	// journal moved next to it would replace its -wal while it is in use. The
	// journal stays aside until the next start.
	//
	// The same goes for a journal next to a link at path: Open would take it
	// over in place of the -wal in use, which is empty now. The switch is
	// refused then: at that link, a later start would take the journal over
	// although the database went on without it, or refuse to open.
	//
	// It is also refused if a -journal at path would empty the database: to move
	// it, Open looks into the file, which drops the locks of the open connection.
	if same {
		if err := dbpkg.CheckLinkJournal(path); err != nil {
			return err
		}
		if err := dbpkg.CheckForeignJournal(path); err != nil {
			return err
		}
	} else if err := recoverMissing(path); err != nil {
		return err
	}
	// After recoverMissing: a previous database that was aside is back now.
	// For every path, and before the question about a missing file: no
	// confirmation makes up for a journal that Open would delete.
	if !same {
		if err := journalWithoutDatabase(path); err != nil {
			return err
		}
	}
	if held == nil && a.leadsToSavedDatabase(path) {
		// recoverMissing looked next to the links on the way of path. If path is
		// the target of the saved link, or another name of it, what an earlier
		// version left next to that link was not seen: a database created at the
		// target would hide that the previous one may be there, confirmed or not.
		if loc, err := dbpkg.Locate(a.databasePath()); err == nil {
			if err := previousBesideLink(loc); err != nil {
				return err
			}
		}
		// The same for a journal next to the saved link.
		if err := journalWithoutDatabase(a.databasePath()); err != nil {
			return err
		}
		if !confirmMissing && a.savedDatabaseMissing() {
			return errDatabaseFileMissing
		}
	}
	conn, err := dbpkg.Open(ctx, path)
	if err != nil {
		return err
	}
	switchStep("opened")
	if !same {
		reason, err := carryOverSwitched(ctx, conn, prev)
		if err != nil {
			_ = conn.Close()
			return fmt.Errorf("prepare the sync state of the chosen database: %w", err)
		}
		if reason != "" {
			log.Printf("switch database: sync of the club in the chosen database is blocked (%s)", reason)
		}
	}
	switchStep("carried over")
	if err := a.saveDatabasePath(path); err != nil {
		_ = conn.Close()
		return err
	}
	switchStep("path saved")
	a.conn, a.st, a.openErr = conn, store.New(conn), nil
	if old != nil {
		// Closed while its connection is held: requests waiting for it fail
		// instead of writing to the database left behind.
		_ = old.Close()
	}
	return nil
}

// saveDatabasePath sets the path of the database and saves it. If it cannot be
// saved, the previous path stays. The caller holds passwordMu.
func (a *API) saveDatabasePath(path string) error {
	set := func(p string) {
		a.adminMu.Lock()
		defer a.adminMu.Unlock()
		a.cfg.DatabasePath = p
	}
	before := a.databasePath()
	set(path)
	if err := saveConfig(a); err != nil {
		set(before)
		return fmt.Errorf("%w: %w", errSwitchNotSaved, err)
	}
	return nil
}

// samePath reports whether two configured database paths are the same name.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	absA, errA := filepath.Abs(dbpkg.CleanPath(a))
	absB, errB := filepath.Abs(dbpkg.CleanPath(b))
	return errA == nil && errB == nil && absA == absB
}
