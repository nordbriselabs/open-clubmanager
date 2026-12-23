// Captures the screenshots of the user documentation in one language. run.sh calls
// it once per language. German (the default language of the guide) is written to
// docs/user/assets/screenshots/<name>.png, other languages to <name>.<lang>.png;
// the MkDocs i18n plugin picks the localized file for translated pages.
//
// Needs a running frontend + backend with an EMPTY database (it walks through the
// first-run setup and imports the demo data) or a database that was set up by an
// earlier run of this script. Start them isolated, never against your real config:
//
//   SERVER_CONFIG_FILE=/tmp/ocm-docs/config.json DATABASE_PATH=/tmp/ocm-docs/club.db \
//     PORT=3101 go run ./cmd/server                       (in server/)
//   VITE_BACKEND_ORIGIN=http://localhost:3101 npx vite --port 5273   (in frontend/)
//   DOCS_LANG=en DOCS_BASE_URL=http://localhost:5273 DOCS_DB_PATH=/tmp/ocm-docs/club.db npm run capture
//
// Every shot is listed in SHOTS below; add one there when a feature gets a page.

import { chromium } from 'playwright';
import { mkdir, readFile, writeFile } from 'node:fs/promises';
import pixelmatch from 'pixelmatch';
import { PNG } from 'pngjs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const LANG = process.env.DOCS_LANG ?? 'de';
const BASE_URL = process.env.DOCS_BASE_URL ?? 'http://localhost:5273';
const API_URL = process.env.DOCS_API_URL ?? 'http://localhost:3101/api/v2';
const DB_PATH = process.env.DOCS_DB_PATH ?? path.join(here, '.data', 'clubmanager.db');
const OUT_DIR = process.env.DOCS_OUT_DIR ?? path.resolve(here, '../../docs/user/assets/screenshots');
const FILE_SUFFIX = LANG === 'de' ? '' : `.${LANG}`;
// Shown instead of the real (throwaway) database path in the screenshots.
const SHOWN_DB_PATH = LANG === 'de'
    ? 'C:\\Users\\Vorstand\\Documents\\clubmanager.db'
    : 'C:\\Users\\Board\\Documents\\clubmanager.db';
// An installed Chromium to use instead of Playwright's own download:
// `--chromium <path>` (run.sh passes its arguments on) or DOCS_CHROMIUM_PATH.
const chromiumArg = process.argv.indexOf('--chromium');
const CHROMIUM_PATH = (chromiumArg >= 0 ? process.argv[chromiumArg + 1] : process.env.DOCS_CHROMIUM_PATH) || undefined;
const BROWSER_LOCALE = { de: 'de-DE', en: 'en-GB', fr: 'fr-FR' }[LANG];

// Buttons and fields are found by their label in the app's own translations,
// so the script works for every language of the app.
const messages = JSON.parse(await readFile(path.resolve(here, `../../frontend/src/i18n/${LANG}.json`), 'utf-8'));
const t = (key) => key.split('.').reduce((node, part) => node[part], messages);
const escapeRegExp = (text) => text.replace(/[.*+?^$()|[\]\\{}]/g, '\\$&');
/** Matches the whole label of one or more translation keys (MUI may append " *" to required fields). */
const exact = (...keys) => new RegExp(`^(${keys.map((key) => escapeRegExp(t(key))).join('|')})\\s*\\*?$`);
// The browser clock is frozen so that dates in the screenshots (and the demo
// data, which is created relative to "today") stay the same between runs.
const FIXED_TIME = process.env.DOCS_FIXED_TIME ?? '2026-11-02T08:30:00+01:00';
// Test-only login for the throwaway docs database.
const EMAIL = process.env.DOCS_EMAIL ?? (LANG === 'de' ? 'vorstand@example.org' : 'board@example.org');
const PASSWORD = process.env.DOCS_PASSWORD ?? 'docs-screenshots';
// An existing screenshot is only replaced if more than this share of its pixels
// changed beyond pixelmatch's colour tolerance (which absorbs anti-aliasing).
// Keep it at 0: even a changed amount in a summary card is a real change.
const MIN_CHANGE = Number(process.env.DOCS_MIN_CHANGE ?? 0);

// Animations make screenshots differ from run to run.
const FREEZE_CSS = `*, *::before, *::after {
    animation: none !important; transition: none !important; caret-color: transparent !important;
}`;

/**
 * Pages captured after login: [file name, route, optional action before the shot,
 * optional { fullPage: true } to capture the whole page including the scrolled-out part].
 */
const SHOTS = [
    ['dashboard', '/dashboard'],
    ['search-palette', '/dashboard', async (page) => {
        await page.keyboard.press('Control+k');
        await page.getByPlaceholder(t('search.placeholder')).fill('an');
    }],
    ['members', '/members'],
    ['member-dialog', '/members', async (page) => {
        await page.getByRole('button', { name: t('members.create') }).first().click();
    }],
    ['events', '/events'],
    ['events-list', '/events', async (page) => {
        await page.getByRole('button', { name: exact('events.views.list') }).click();
    }],
    // The general meeting of the demo data with its agenda.
    ['assemblies', '/assemblies', async (page) => {
        await page.getByRole('heading', { name: t('assemblies.agenda') }).waitFor();
    }],
    ['attendance', '/attendance'],
    ['attendance-stats', '/attendance', async (page) => {
        await page.getByRole('tab', { name: t('attendance.tabs.stats') }).click();
    }],
    ['households', '/households'],
    ['finance', '/finance'],
    ['finance-fees', '/finance', async (page) => {
        await page.getByRole('tab', { name: t('finance.tabs.memberfees') }).click();
    }],
    ['finance-open-items', '/finance', async (page) => {
        await page.getByRole('tab', { name: t('finance.tabs.openItems') }).click();
    }],
    ['finance-fee-models', '/finance', async (page) => {
        await page.getByRole('tab', { name: t('finance.tabs.feeModels') }).click();
        await page.waitForLoadState('networkidle');
    }],
    // The demo data already charged the current year, so the preview shows next year.
    ['finance-fee-run', '/finance', async (page) => {
        await page.getByRole('tab', { name: t('finance.tabs.feeRuns') }).click();
        await page.getByLabel(t('feeRuns.from')).fill('2027-01');
        await page.getByLabel(t('feeRuns.to')).fill('2027-12');
        await page.getByLabel(t('feeRuns.dueDate')).fill('2027-03-01');
        await page.getByRole('button', { name: t('feeRuns.preview') }).click();
        await page.waitForLoadState('networkidle');
        await page.getByRole('button', { name: t('feeRuns.create') }).waitFor();
    }],
    ['finance-direct-debit', '/finance', async (page) => {
        await page.getByRole('tab', { name: t('finance.tabs.directDebit') }).click();
    }],
    // Imports the example statement once (it matches the demo data), then shows the review.
    ['finance-reconciliation', '/finance', async (page) => {
        await page.getByRole('tab', { name: t('finance.tabs.reconciliation') }).click();
        const empty = page.getByText(t('reconciliation.empty'));
        const table = page.getByRole('columnheader', { name: t('reconciliation.columns.assignment') });
        await empty.or(table).first().waitFor();
        if (await empty.isVisible()) {
            await page.getByRole('tab', { name: t('finance.tabs.transactions') }).click();
            await page.locator('input[type="file"]').setInputFiles(path.resolve(here, '../../testdata/camt053-reconciliation.xml'));
            await page.getByRole('button', { name: t('reconciliation.openReview') }).click();
        }
        await table.waitFor();
    }],
    // Donations of the demo data, grouped by donor, ready for receipts.
    ['finance-donations', '/finance', async (page) => {
        await page.getByRole('tab', { name: t('finance.tabs.donations') }).click();
        await page.getByRole('button', { name: t('donations.views.issue') }).click();
        await page.getByText('Surfshop Nordwind GmbH').first().waitFor();
    }],
    ['inventory', '/inventory'],
    // Inspection & maintenance of the rescue boat with its linked tasks; adds one
    // task through the item's own button on the first run (the demo data has none).
    // The task then also shows on the tasks page, in the column "Item".
    ['inventory-tasks', '/inventory', async (page) => {
        await page.getByRole('row').filter({ hasText: 'Rettungsboot' })
            .getByRole('button', { name: t('inventory.maintenance.open') }).click();
        const dialog = page.getByRole('dialog');
        await dialog.getByText(t('inventory.tasks.title')).waitFor();
        await page.waitForLoadState('networkidle');
        if (await dialog.getByText(t('inventory.tasks.empty')).isVisible()) {
            await dialog.getByRole('button', { name: exact('tasks.add') }).click();
            const taskDialog = page.getByRole('dialog').last();
            await taskDialog.getByLabel(exact('tasks.columns.title')).fill(
                LANG === 'de' ? 'Außenborder zur Inspektion bringen' : 'Take the outboard motor for service');
            // Far enough ahead that the server (which uses the real date, not the
            // frozen browser clock) does not mark it overdue.
            await taskDialog.getByLabel(exact('tasks.columns.due')).fill('2030-03-31');
            await taskDialog.getByRole('button', { name: exact('buttons.save') }).click();
        }
        // The saved task shows in the item's list once the task dialog has closed.
        await page.getByRole('dialog').getByText(LANG === 'de' ? 'Außenborder' : 'outboard motor').waitFor();
    }],
    ['honors', '/honors'],
    ['qualifications', '/qualifications'],
    ['tasks', '/tasks'],
    // The whole reports page with every card, from the member list to the inventory list.
    ['reports', '/reports', async (page) => {
        await page.getByRole('heading', { name: t('reports.outstanding.title') }).waitFor();
        await page.getByRole('heading', { name: t('reports.inventory.title') }).waitFor();
    }, { fullPage: true }],
    // The census card sits below the period-based reports.
    ['reports-census', '/reports', async (page) => {
        await page.getByRole('heading', { name: t('reports.census.title') })
            .evaluate((heading) => heading.scrollIntoView({ block: 'center' }));
    }],
    ['entities', '/entities'],
    ['history', '/history'],
    ['users', '/users'],
    ['collaboration', '/collaboration'],
    ['collaboration-create', '/collaboration/create'],
    ['collaboration-join', '/collaboration/join'],
    // The purge list of the sync status; the docs database has no club, so it is empty.
    ['collaboration-purges', '/collaboration/purges', async (page) => {
        await page.getByText(t('collaboration.purges.none')).waitFor();
    }],
    ['settings', '/settings'],
    // The print template, filled in as an example but not saved, so that no
    // other shot changes; the docs database has no logo.
    ['settings-print-template', '/settings/print-template', async (page) => {
        await page.getByRole('heading', { name: t('printTemplate.logo.title') }).waitFor();
        await page.getByLabel(t('printTemplate.fields.clubName')).fill(LANG === 'de' ? 'TV Musterstadt 1880 e.V.' : 'Sample Town Sports Club');
        await page.getByLabel(t('printTemplate.fields.footer')).fill(LANG === 'de'
            ? 'Hauptstraße 1 · 12345 Musterstadt · IBAN DE02 1203 0000 0000 2020 51'
            : '1 High Street · Sample Town · IBAN DE02 1203 0000 0000 2020 51');
        await page.getByLabel(t('printTemplate.accentEnabled')).check();
        await page.getByLabel(t('printTemplate.fields.pageNumbers')).check();
    }, { fullPage: true }],
    // Own profile with the form to change the password (Erste Schritte → Anmelden).
    ['profile', '/profile', async (page) => {
        await page.getByRole('heading', { name: t('profile.changePassword.title') }).waitFor();
    }],
    // The choice between two device lists. The docs database has no club, so the
    // status is made up here. Keep this and the next two last: the app then
    // believes it is in a club.
    ['collaboration-fork', '/collaboration', async (page) => {
        await page.route('**/api/v2/collaboration/status', (route) => route.fulfill({ json: forkStatus() }));
        await navigate(page, '/collaboration/recover');
        await page.getByRole('heading', { name: t('collaboration.fork.choose') }).waitFor();
    }, { fullPage: true }],
    // Removing a device whose role was reduced earlier, with the warning about lost changes.
    ['collaboration-remove-loss', '/collaboration', async (page) => {
        const { aclFork, ...status } = forkStatus();
        const [me, treasurer] = aclFork.branches[0].devices;
        const coach = { ...treasurer, role: 'coach', formerWriteScopes: ['members.bank', 'finance'] };
        await page.route('**/api/v2/collaboration/status', (route) => route.fulfill({ json: status }));
        await page.route('**/api/v2/collaboration/devices', (route) => route.fulfill({ json: [me, coach] }));
        await page.route('**/api/v2/collaboration/requests', (route) => route.fulfill({ json: [] }));
        // The status is polled every 30 seconds.
        await page.getByText(t('collaboration.fork.title')).first().waitFor({ state: 'hidden', timeout: 45_000 });
        await page.getByRole('tab', { name: t('collaboration.settings.tabs.people') }).click();
        await page.getByRole('button', { name: `${coach.person} – ${coach.deviceName}` }).click();
        await page.getByRole('menuitem', { name: t('collaboration.people.removeDevice') }).click();
        await page.getByText(t('collaboration.loss.safeTitle')).waitFor();
    }, { fullPage: true }],
    // Removing a device whose changes this computer does not know yet, as after the recovery kit.
    ['collaboration-remove-unknown', '/collaboration', async (page) => {
        const [me, treasurer] = forkStatus().aclFork.branches[0].devices;
        const lost = { ...treasurer, unknownScopes: ['members.bank', 'finance'], unreadableScopes: [] };
        await page.route('**/api/v2/collaboration/devices', (route) => route.fulfill({ json: [me, lost] }));
        await page.getByRole('tab', { name: t('collaboration.settings.tabs.people') }).click();
        await page.getByRole('button', { name: `${lost.person} – ${lost.deviceName}` }).click();
        await page.getByRole('menuitem', { name: t('collaboration.people.removeDevice') }).click();
        await page.getByText(t('collaboration.unknown.emergency')).waitFor();
    }, { fullPage: true }],
];

/** Status of a made-up club in which a removed board device wrote a second device list. */
function forkStatus() {
    const [chair, deputy, treasurer] = LANG === 'de'
        ? [['Petra Beispiel', 'Laptop Petra'], ['Max Muster', 'Laptop Max'], ['Kim Kassier', 'PC Kasse']]
        : [['Pat Example', 'Laptop Pat'], ['Max Sample', 'Laptop Max'], ['Kim Cash', 'Treasurer PC']];
    // Made-up ids in the format of real ones.
    const [chairId, deputyId, treasurerId] = ['k3vq7mzt2hbx5nwrd6yfacgj4e', 'w5rj2cxp7tkd4gqnz3mhvybf6a', 'b7hy4fnqs2wm6xtdk5zcrgjv3i'];
    const device = ([person, deviceName], deviceId, role, active, me = false) => ({ deviceId, person, deviceName, role, active, me });
    const list = (deputyActive) => [
        device(chair, chairId, 'board', true, true),
        device(treasurer, treasurerId, 'treasurer', true),
        device(deputy, deputyId, 'board', deputyActive),
    ];
    const branch = (id, own, [author], authorDeviceId, createdAt, devices) =>
        ({ id, version: 4, own, author, authorDeviceId, createdAt, devices });
    return {
        mode: 'member', locked: false, isAdmin: true, role: 'board', person: chair[0], deviceName: chair[1],
        permissions: Object.fromEntries(['membersCore', 'membersContact', 'membersBank', 'finance', 'inventory', 'admin'].map((area) => [area, 'write'])),
        syncing: false, pendingChanges: 3, pendingRequests: 0, conflicts: 0, lostChanges: 0, badKeys: 0, waitingStreams: 0,
        quarantinedStreams: 0, waitingChanges: 0, incompleteAreas: 0, clockWarnings: 0, purges: [], voidRuns: [],
        aclFork: {
            version: 4, rootConflict: false, truncated: false,
            branches: [
                branch('a', true, chair, chairId, '2026-10-30T17:12:00Z', list(false)),
                branch('b', false, deputy, deputyId, '2026-10-30T18:40:00Z', list(true)),
            ],
        },
    };
}

/** Replaces the displayed database path; only the DOM changes, not the app state. */
async function maskDbPath(page) {
    await page.evaluate(({ real, shown }) => {
        for (const input of document.querySelectorAll('input')) {
            if (input.value.includes(real)) input.value = shown;
        }
    }, { real: path.basename(path.dirname(DB_PATH)), shown: SHOWN_DB_PATH });
}

/**
 * Replaces values the server makes up on every run (UUIDs, timestamps of the
 * history) with stable ones, so that unchanged pages give identical screenshots.
 */
async function stabilizeTables(page) {
    await page.evaluate(() => {
        const cells = (field) => document.querySelectorAll(`.MuiDataGrid-cell[data-field="${field}"]`);
        ['id', 'entityId'].forEach((field) => cells(field).forEach((cell, row) => {
            cell.textContent = `01a1d0c5-0000-7000-8000-${String(row + 1).padStart(12, '0')}`;
        }));
        cells('createdAt').forEach((cell) => { cell.textContent = new Date().toLocaleString(document.documentElement.lang || undefined); });
    });
}

/** Writes the screenshot unless it differs from the existing file only by noise. */
async function save(buffer, file) {
    let existing;
    try {
        existing = PNG.sync.read(await readFile(file));
    } catch {
        existing = null;
    }
    const fresh = PNG.sync.read(buffer);
    if (existing && existing.width === fresh.width && existing.height === fresh.height) {
        const changed = pixelmatch(existing.data, fresh.data, null, fresh.width, fresh.height, { threshold: 0.1 });
        if (changed / (fresh.width * fresh.height) <= MIN_CHANGE) return 'unchanged';
    }
    await writeFile(file, buffer);
    return existing ? 'updated' : 'new';
}

/**
 * Height the viewport needs so that nothing is hidden in a scroll container. The
 * main layout scrolls its content area, not the document, so Playwright's own
 * fullPage option would only capture the visible part.
 */
async function fullHeight(page) {
    return page.evaluate(() => {
        let hidden = 0;
        for (const el of document.querySelectorAll('*')) {
            const { overflowY } = getComputedStyle(el);
            if (overflowY === 'auto' || overflowY === 'scroll') {
                hidden = Math.max(hidden, el.scrollHeight - el.clientHeight);
            }
        }
        return window.innerHeight + hidden;
    });
}

async function shot(page, name, { fullPage = false } = {}) {
    await page.waitForLoadState('networkidle');
    await page.addStyleTag({ content: FREEZE_CSS });
    await page.waitForTimeout(1500); // let charts settle
    await maskDbPath(page);
    await stabilizeTables(page);
    const viewport = page.viewportSize();
    if (fullPage) {
        // Park the mouse in a corner so that no hover effect ends up in the shot.
        await page.mouse.move(viewport.width - 1, 0);
        await page.setViewportSize({ width: viewport.width, height: await fullHeight(page) });
        await page.waitForTimeout(300);
    }
    const file = `${name}${FILE_SUFFIX}.png`;
    try {
        const result = await save(await page.screenshot(), path.join(OUT_DIR, file));
        console.log(`  ✓ ${file} (${result})`);
    } finally {
        if (fullPage) await page.setViewportSize(viewport);
    }
}

// The login token lives only in memory, so a full page load would log out again:
// navigate inside the single-page app instead.
async function navigate(page, route) {
    await page.evaluate((to) => {
        window.history.pushState({}, '', to);
        window.dispatchEvent(new PopStateEvent('popstate'));
    }, route);
}

async function runSetup(page) {
    await page.goto(`${BASE_URL}/setup`);
    await page.getByText(t('collaboration.setup.local')).first().waitFor();
    await shot(page, 'setup-usage');
    await page.getByRole('button', { name: exact('buttons.next') }).click();

    const dbField = page.getByLabel(t('setup.database.localPathLabel'));
    await dbField.fill(DB_PATH);
    await dbField.blur();
    await shot(page, 'setup-database');
    await page.getByRole('button', { name: exact('setup.database.saveButton', 'setup.database.continueButton') }).last().click();

    await page.getByLabel(exact('setup.email')).fill(EMAIL);
    await page.getByLabel(exact('setup.password')).fill(PASSWORD);
    await page.getByLabel(exact('setup.confirmPassword')).fill(PASSWORD);
    await page.getByLabel(t('setup.demoData.label')).check();
    await shot(page, 'setup-admin');
    await page.getByRole('button', { name: t('setup.createButton') }).click();
    await page.waitForURL(/\/login/, { timeout: 120_000 });
}

async function login(page) {
    await page.goto(`${BASE_URL}/login`);
    await page.getByLabel(exact('login.email')).waitFor();
    await page.waitForTimeout(4000); // login page animation
    await shot(page, 'login');
    await page.getByLabel(exact('login.email')).fill(EMAIL);
    await page.getByLabel(exact('login.password')).fill(PASSWORD);
    await page.getByRole('button', { name: exact('login.loginButton') }).click();
    await page.waitForURL(/\/dashboard/);
}

async function main() {
    await mkdir(OUT_DIR, { recursive: true });
    const browser = await chromium.launch({ executablePath: CHROMIUM_PATH });
    const context = await browser.newContext({
        viewport: { width: 1440, height: 900 },
        locale: BROWSER_LOCALE,
        timezoneId: 'Europe/Berlin',
        colorScheme: 'light',
        reducedMotion: 'reduce',
    });
    await context.clock.setFixedTime(new Date(FIXED_TIME));
    // A fresh browser profile has no saved language, so the app would start in
    // German; provide a preference store that answers the language with DOCS_LANG.
    await context.addInitScript((lang) => {
        const key = (userId, name) => `userpreference:${userId}:${name}`;
        window.userpreference = {
            get(userId, name) {
                if (name === 'language') return lang;
                const value = localStorage.getItem(key(userId, name));
                try { return JSON.parse(value ?? 'null'); } catch { return value; }
            },
            set(userId, name, value) {
                if (name !== 'language') localStorage.setItem(key(userId, name), JSON.stringify(value));
            },
        };
    }, LANG);
    const page = await context.newPage();

    const status = await (await fetch(`${API_URL}/setup/status`)).json();
    if (status.setupRequired) {
        console.log(`Setup (${LANG}) …`);
        await runSetup(page);
    }
    console.log('Login …');
    await login(page);

    console.log('Pages …');
    let failed = 0;
    for (const [name, route, action, options] of SHOTS) {
        try {
            await navigate(page, route);
            await page.waitForLoadState('networkidle');
            if (action) await action(page);
            await shot(page, name, options);
        } catch (err) {
            failed++;
            console.error(`  ✗ ${name}: ${err.message.split('\n')[0]}`);
        }
        await page.keyboard.press('Escape').catch(() => {});
        await page.waitForTimeout(300);
    }
    await browser.close();
    if (failed) process.exitCode = 1;
}

main().catch((err) => {
    console.error(err);
    process.exit(1);
});
