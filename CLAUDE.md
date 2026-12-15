# open-clubmanager

@.claude/harness/regeln.md

The shared rules above bind every agent. This file only adds project facts. It wins on
stack, commands and conventions, never on the hard limits or the safety rules.
What the app is and never becomes: `LEITLINIE.md`.

## Stack

- Local-first desktop app for small clubs (Vereine): members, fees, events, attendance,
  inventory, and an encrypted sync between board members. Windows, macOS, Linux.
- Server: Go, Chi, SQLite (pure Go driver), goose migrations, OpenAPI (`openapi.yaml`,
  oapi-codegen). Runs as a sidecar bound to `127.0.0.1`.
- Frontend: React 19, TypeScript, MUI, Vite. Desktop shell: Tauri 2 (Rust).
- User guide: MkDocs Material with mkdocs-static-i18n (`docs/user/`, `mkdocs.yml`).

## Commands

Run from the project root. CI runs the same checks (`.github/workflows/ci.yml`).
Run the checks of every part you touched.

- Server: `cd server && go vet ./... && go test ./... && go build ./cmd/server`
- Frontend: `cd frontend && npm ci && npm run lint && npx tsc --noEmit && npm run build`
- User guide: `python3 -m pip install -r docs/requirements.txt`, then
  `python3 scripts/check_docs_coverage.py && mkdocs build --strict`
- Project rules: `node --test scripts/guard/check-diff.test.mjs && node scripts/guard/check-diff.mjs origin/main`
- `src-tauri/` is not built in CI; keep changes there minimal.

## Layout

- `server/`: Go backend; migrations in `server/internal/db/migrations/`.
- `frontend/`: React UI; routes in `frontend/src/routes/routes.tsx`.
- `src-tauri/`: desktop shell. `docs/user/`: bilingual user guide.
- `docs/data-model.md`, `docs/sync-protocol.md`; ADRs: `docs/adr/` (format of ADR-0001).

## Conventions

- **Schema changes** are new numbered goose migrations. A migration on `main` is never changed,
  renamed or deleted. A migration never drops data users may still need: rename/drop goes
  through copy-then-switch, with a test on existing rows. Conventions: `docs/data-model.md`
  (UUIDv7 keys, tombstones, data scopes).
- **Sync and cryptography** (`server/internal/collab`, `server/internal/sync`,
  `server/internal/auth`, `docs/sync-protocol.md`): changes keep old devices working or are
  versioned in the protocol; they always get the `security-reviewer`.
- **User guide:** every user-visible feature updates `docs/user/` in the same PR: German in
  `page.md`, English in `page.en.md`. New routes go into the `routes:` front matter of both
  pages (`scripts/check_docs_coverage.py`), new pages into the nav in `mkdocs.yml` with the
  English title under `nav_translations`, and a screenshot entry into
  `scripts/docs-screenshots/capture.mjs` using translation keys via `t()`.
- **Update notes:** if an update needs manual steps from users, add a guide to
  `docs/user/migration/versionshinweise.md` and `.en.md` (`docs/templates/migration-guide.md`).
- **UI texts** go through i18n; German first, English and French kept in step.
- **Tests:** new or changed Go logic gets tests, including the error paths of code that writes
  data. The frontend has no test setup yet; adding one is welcome as its own PR.
- Release notes: `.github/release-drafter.yml` reads the labels `feature`, `bug`, `chore`.
- When running the backend for tests, set `SERVER_CONFIG_FILE` and `DATABASE_PATH` to
  throwaway paths. Synthetic data only, never real member data.

## Project limits

- Desktop only (Tauri). No hosted version, no browser login, no public URLs, no member portal.
  The table "What it is not" in `README.md` is the scope boundary.
- The backend API listens on `127.0.0.1` for the desktop UI only; it is never exposed to the
  network.
- Collaboration exchanges only encrypted, signed change files through a folder the club already
  has (Nextcloud, OneDrive, Dropbox, network drive). The folder never sees member or bank data
  in clear text; a device gets only the keys of the data scopes its role allows.
- No telemetry, analytics, crash reporting, remote logging or SDK that phones home.
