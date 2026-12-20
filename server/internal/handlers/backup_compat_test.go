package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Compatibility of older backups (#385). Every backup the app has written so
// far is a ZIP archive with the single entry clubmanager.db; no format has
// contained documents. They differ in the database inside:
//
//   - Before the goose migrations (#117, #121): the raw database file of the
//     Prisma-style schema with integer ids, first without and from #121 on
//     with the inventory tables. The server opened it with WAL requested.
//   - Since the goose migrations (#127): a VACUUM INTO copy at the schema
//     version of the app that wrote it, one per migration.
//
// Each test writes such a backup from synthetic data and restores it through
// the API: the restore must succeed, migrate the database to the current
// schema and keep the data.

// migrationsDir holds the goose migrations. A migration on main is never
// changed, so the files up to version n build the schema an app of version n
// had.
const migrationsDir = "../db/migrations"

// goosedBackupDB returns a backup database as an app at schema version
// version wrote it, with a marker user and a member.
func goosedBackupDB(t *testing.T, version int64, marker string) []byte {
	t.Helper()
	dir := t.TempDir()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "src.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, os.DirFS(migrationsDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(context.Background(), version); err != nil {
		t.Fatalf("migrate to %d: %v", version, err)
	}
	if got, err := provider.GetDBVersion(context.Background()); err != nil || got != version {
		t.Fatalf("schema version %d, %v; want %d", got, err, version)
	}
	insertMarker(t, conn, marker)
	if _, err := conn.Exec(`INSERT INTO members (id, number, first_name, last_name) VALUES
		('0193f6a0-0000-7000-8000-000000000010', 1, 'Erika', 'Musterfrau')`); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "snapshot.db")
	if _, err := conn.Exec(`VACUUM INTO ?`, out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// activeSchemaVersion returns the goose version of the active database.
func (e *restoreEnv) activeSchemaVersion(t *testing.T) int64 {
	t.Helper()
	var v int64
	if err := e.activeConn(t).QueryRow(`SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (e *restoreEnv) activeConn(t *testing.T) *sql.DB {
	t.Helper()
	e.api.dbMu.RLock()
	defer e.api.dbMu.RUnlock()
	if e.api.conn == nil {
		t.Fatal("no active database")
	}
	return e.api.conn
}

func (e *restoreEnv) activeCount(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.activeConn(t).QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// A backup of every schema version since the goose migrations is restored
// and migrated to the current schema, with its data.
func TestRestoreBackupOfEverySchemaVersion(t *testing.T) {
	latest, err := dbpkg.LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(migrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(entries)) != latest {
		t.Fatalf("%d files in %s, latest version %d", len(entries), migrationsDir, latest)
	}
	for v := int64(1); v <= latest; v++ {
		t.Run(fmt.Sprintf("version %d", v), func(t *testing.T) {
			e := newRestoreEnv(t)
			marker := fmt.Sprintf("v%d@example.org", v)
			status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, goosedBackupDB(t, v, marker)}))
			if status != 200 {
				t.Fatalf("status %d: %s", status, resp.Error)
			}
			if got := e.markers(t); len(got) != 1 || got[0] != marker {
				t.Errorf("users after restore: %v, want [%s]", got, marker)
			}
			if n := e.activeCount(t, `SELECT COUNT(*) FROM members WHERE number = 1 AND first_name = 'Erika' AND deleted_at IS NULL`); n != 1 {
				t.Errorf("members after restore: %d, want 1", n)
			}
			if got := e.activeSchemaVersion(t); got != latest {
				t.Errorf("schema version after restore %d, want %d", got, latest)
			}
			var check string
			if err := e.activeConn(t).QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
				t.Errorf("integrity_check: %q, %v", check, err)
			}
		})
	}
}

// prismaSchema is the schema the server created before the goose migrations,
// as Migrate in server/internal/db/db.go wrote it from #117 on (git show
// fbd8341:server/internal/db/db.go). The relation tables of Prisma use A and
// B for the two sides, in the alphabetical order of the models.
var prismaSchema = []string{
	`CREATE TABLE IF NOT EXISTS "User" (
		"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
		"email" TEXT NOT NULL UNIQUE,
		"password" TEXT NOT NULL,
		"appRole" TEXT NOT NULL DEFAULT 'READONLY',
		"createdAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		"updatedAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`,
	`CREATE TABLE IF NOT EXISTS "RefreshToken" (
		"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
		"token" TEXT NOT NULL UNIQUE,
		"userId" INTEGER NOT NULL,
		"createdAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		"expiresAt" DATETIME NOT NULL,
		FOREIGN KEY ("userId") REFERENCES "User" ("id")
	)`,
	`CREATE TABLE IF NOT EXISTS "PasswordResetToken" (
		"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
		"token" TEXT NOT NULL UNIQUE,
		"userId" INTEGER NOT NULL,
		"expiresAt" DATETIME NOT NULL,
		"createdAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY ("userId") REFERENCES "User" ("id") ON DELETE CASCADE
	)`,
	`CREATE TABLE IF NOT EXISTS "Member" (
		"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
		"number" INTEGER NOT NULL UNIQUE,
		"firstName" TEXT NOT NULL,
		"lastName" TEXT NOT NULL,
		"email" TEXT NOT NULL UNIQUE,
		"birthday" DATETIME,
		"phone" TEXT,
		"phoneMobile" TEXT,
		"comment" TEXT,
		"entryDate" DATETIME,
		"exitDate" DATETIME,
		"street" TEXT,
		"postalCode" TEXT,
		"city" TEXT,
		"state" TEXT,
		"accountHolder" TEXT,
		"iban" TEXT,
		"bic" TEXT,
		"bankName" TEXT,
		"sepaMandateDate" DATETIME
	)`,
	`CREATE TABLE IF NOT EXISTS "Role" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "name" TEXT NOT NULL UNIQUE)`,
	`CREATE TABLE IF NOT EXISTS "Group" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "name" TEXT NOT NULL UNIQUE)`,
	`CREATE TABLE IF NOT EXISTS "ClubSection" ("id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "name" TEXT NOT NULL UNIQUE)`,
	`CREATE TABLE IF NOT EXISTS "UserPreference" (
		"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
		"userId" INTEGER NOT NULL,
		"key" TEXT NOT NULL,
		"value" TEXT NOT NULL,
		"updatedAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE("userId", "key")
	)`,
	`CREATE TABLE IF NOT EXISTS "_MemberRoles" (
		"A" INTEGER NOT NULL, "B" INTEGER NOT NULL,
		FOREIGN KEY ("A") REFERENCES "Member" ("id") ON DELETE CASCADE,
		FOREIGN KEY ("B") REFERENCES "Role" ("id") ON DELETE CASCADE,
		UNIQUE("A","B")
	)`,
	`CREATE TABLE IF NOT EXISTS "_MemberGroups" (
		"A" INTEGER NOT NULL, "B" INTEGER NOT NULL,
		FOREIGN KEY ("A") REFERENCES "Member" ("id") ON DELETE CASCADE,
		FOREIGN KEY ("B") REFERENCES "Group" ("id") ON DELETE CASCADE,
		UNIQUE("A","B")
	)`,
	`CREATE TABLE IF NOT EXISTS "_MemberSections" (
		"A" INTEGER NOT NULL, "B" INTEGER NOT NULL,
		FOREIGN KEY ("A") REFERENCES "Member" ("id") ON DELETE CASCADE,
		FOREIGN KEY ("B") REFERENCES "ClubSection" ("id") ON DELETE CASCADE,
		UNIQUE("A","B")
	)`,
	`CREATE TABLE IF NOT EXISTS "FinanceTransaction" (
		"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
		"date" DATETIME NOT NULL,
		"description" TEXT NOT NULL,
		"amount" REAL NOT NULL,
		"type" TEXT NOT NULL,
		"category" TEXT,
		"notes" TEXT,
		"createdAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		"updatedAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`,
	`CREATE TABLE IF NOT EXISTS "MemberFee" (
		"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
		"memberId" INTEGER NOT NULL,
		"amount" REAL NOT NULL,
		"dueDate" DATETIME NOT NULL,
		"paidDate" DATETIME,
		"description" TEXT,
		"year" INTEGER NOT NULL,
		"createdAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		"updatedAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY ("memberId") REFERENCES "Member" ("id") ON DELETE CASCADE
	)`,
	`CREATE TABLE IF NOT EXISTS "AuditLog" (
		"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
		"action" TEXT NOT NULL,
		"entity" TEXT NOT NULL,
		"entityId" INTEGER NOT NULL,
		"userId" TEXT NOT NULL,
		"data" TEXT,
		"createdAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`,
}

// prismaInventorySchema are the tables #121 added (git show
// b10fd4a:server/internal/db/db.go).
var prismaInventorySchema = []string{
	`CREATE TABLE IF NOT EXISTS "InventoryItem" (
		"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
		"name" TEXT NOT NULL,
		"description" TEXT,
		"serialNumber" TEXT,
		"category" TEXT NOT NULL,
		"quantity" INTEGER NOT NULL,
		"location" TEXT NOT NULL,
		"purchaseDate" DATETIME,
		"purchasePrice" REAL,
		"createdAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		"updatedAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`,
	`CREATE TABLE IF NOT EXISTS "InventoryLoan" (
		"id" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
		"itemId" INTEGER NOT NULL,
		"memberId" INTEGER NOT NULL,
		"loanedAt" DATETIME NOT NULL,
		"dueDate" DATETIME,
		"returnedAt" DATETIME,
		"notes" TEXT NOT NULL,
		"createdAt" DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY ("itemId") REFERENCES "InventoryItem" ("id") ON DELETE CASCADE,
		FOREIGN KEY ("memberId") REFERENCES "Member" ("id") ON DELETE CASCADE
	)`,
}

// prismaBackupDB returns the database file a backup of the Prisma-style
// schema held: BackupDatabase then read the database file as it was, with
// whatever journal mode it had. The data is synthetic.
func prismaBackupDB(t *testing.T, inventory bool, journalMode string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "clubmanager.db")
	conn, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode("+journalMode+")")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	stmts := append([]string{}, prismaSchema...)
	if inventory {
		stmts = append(stmts, prismaInventorySchema...)
	}
	stmts = append(stmts,
		`INSERT INTO "User" ("id","email","password","appRole") VALUES (7,'kasse@example.org','$2a$10$synthetic','TREASURER')`,
		`INSERT INTO "Member" ("id","number","firstName","lastName","email","city","iban")
			VALUES (3,101,'Erika','Musterfrau','erika@example.org','Musterstadt','DE02120300000000202051')`,
		`INSERT INTO "Role" ("id","name") VALUES (1,'Vorstand')`,
		`INSERT INTO "_MemberRoles" ("A","B") VALUES (3,1)`,
		`INSERT INTO "FinanceTransaction" ("id","date","description","amount","type") VALUES (1,'2025-03-01T00:00:00Z','Beitrag',120.5,'income')`,
		// Prisma stored DateTime as Unix epoch milliseconds.
		`INSERT INTO "MemberFee" ("id","memberId","amount","dueDate","year") VALUES (1,3,60,1735689600000,2025)`,
	)
	if inventory {
		stmts = append(stmts,
			`INSERT INTO "InventoryItem" ("id","name","category","quantity","location","purchasePrice") VALUES (4,'Ball','Sport',12,'Geräteraum',29.99)`,
			`INSERT INTO "InventoryLoan" ("id","itemId","memberId","loanedAt","notes") VALUES (1,4,3,'2025-04-01T00:00:00Z','Training')`,
		)
	}
	for _, s := range stmts {
		if _, err := conn.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	var mode string
	if err := conn.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != journalMode {
		t.Fatalf("journal mode %q, %v; want %s", mode, err, journalMode)
	}
	// Closing checkpoints the WAL into the file, which is then read as is.
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A backup of the Prisma-style schema, with and without the inventory tables
// and in either journal mode, is restored: its data is imported into the
// current schema and the old tables are gone.
func TestRestorePrismaBackup(t *testing.T) {
	latest, err := dbpkg.LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		inventory   bool
		journalMode string
	}{
		{name: "before inventory", journalMode: "delete"},
		{name: "before inventory, WAL", journalMode: "wal"},
		{name: "with inventory", inventory: true, journalMode: "delete"},
		{name: "with inventory, WAL", inventory: true, journalMode: "wal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newRestoreEnv(t)
			status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, prismaBackupDB(t, tc.inventory, tc.journalMode)}))
			if status != 200 {
				t.Fatalf("status %d: %s", status, resp.Error)
			}
			if got := e.activeSchemaVersion(t); got != latest {
				t.Errorf("schema version after restore %d, want %d", got, latest)
			}
			conn := e.activeConn(t)
			if legacy, err := dbpkg.HasLegacySchema(context.Background(), conn); err != nil || legacy {
				t.Errorf("legacy schema still present: %v, %v", legacy, err)
			}
			checks := []struct {
				name  string
				query string
				want  int
			}{
				{"user", `SELECT COUNT(*) FROM users WHERE email = 'kasse@example.org' AND app_role = 'TREASURER'`, 1},
				{"member", `SELECT COUNT(*) FROM members WHERE number = 101 AND first_name = 'Erika' AND last_name = 'Musterfrau'`, 1},
				{"contact", `SELECT COUNT(*) FROM member_contacts c JOIN members m ON m.id = c.member_id
					WHERE m.number = 101 AND c.email = 'erika@example.org' AND c.city = 'Musterstadt'`, 1},
				{"bank details", `SELECT COUNT(*) FROM member_bank_details b JOIN members m ON m.id = b.member_id
					WHERE m.number = 101 AND b.iban = 'DE02120300000000202051'`, 1},
				{"role link", `SELECT COUNT(*) FROM member_roles l JOIN roles r ON r.id = l.role_id
					JOIN members m ON m.id = l.member_id WHERE m.number = 101 AND r.name = 'Vorstand'`, 1},
				{"transaction", `SELECT COUNT(*) FROM finance_transactions WHERE description = 'Beitrag' AND amount_cents = 12050`, 1},
				{"fee", `SELECT COUNT(*) FROM member_fees f JOIN members m ON m.id = f.member_id
					WHERE m.number = 101 AND f.amount_cents = 6000 AND f.due_date = '2025-01-01T00:00:00.000Z'`, 1},
				{"inventory item", `SELECT COUNT(*) FROM inventory_items WHERE name = 'Ball' AND quantity = 12 AND purchase_price_cents = 2999`,
					boolCount(tc.inventory)},
				{"inventory loan", `SELECT COUNT(*) FROM inventory_loans l JOIN inventory_items i ON i.id = l.item_id
					JOIN members m ON m.id = l.member_id WHERE i.name = 'Ball' AND m.number = 101 AND l.notes = 'Training'`,
					boolCount(tc.inventory)},
			}
			for _, c := range checks {
				if got := e.activeCount(t, c.query); got != c.want {
					t.Errorf("%s: %d rows, want %d", c.name, got, c.want)
				}
			}
			var check string
			if err := conn.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
				t.Errorf("integrity_check: %q, %v", check, err)
			}
		})
	}
}

func boolCount(b bool) int {
	if b {
		return 1
	}
	return 0
}
