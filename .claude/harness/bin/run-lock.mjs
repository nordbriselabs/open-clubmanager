#!/usr/bin/env node
// @ts-check
// Run lock for /orchestrate on the status issue "Autopilot". Run from the project root:
//   acquire          exit 0 "acquired #N <nonce>", 3 "stopped", 4 "held", 1 error
//   release <nonce>  exit 0 "released" or "not owner" (label already gone is fine), 1 error
//   alert guard|error  exit 0 "alerted #N": fixed German comment on the status issue (guard also sets
//                    autopilot-stop); takes no free text and reads no comments
// acquire also creates the status issue and the harness labels when they are missing.
// The lock is the newest bot comment starting with LOCK_MARKER (`<ISO> <nonce> -->`); its created_at
// is the lock time. The issue events API is deliberately not used. Errors never echo response content.
import { execFileSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { fetchAll, ghJson, originRepo } from './gh-read.mjs';

const BOT = 'nordbrise-agent';
const STATUS_TITLE = 'Autopilot';
const RUNNING = 'autopilot-running';
const STOP = 'autopilot-stop';
const LOCK_MARKER = '<!-- autopilot-lock: ';
const STALE_MS = 3 * 60 * 60 * 1000;
const NONCE = /^[0-9a-f]{32}$/;
const USAGE = 'usage: run-lock.mjs acquire | release <nonce> | alert guard|error';
/** Fixed alert texts; the CLI accepts only these keys, never free text. @type {Record<string, string>} */
const ALERTS = {
  guard: 'Guard nicht aktiv – Lauf abgebrochen, keine Änderungen. Bitte die Autopilot-Umgebung prüfen (HARNESS_AUTONOMOUS=1). Der Autopilot bleibt gestoppt, bis du das Label autopilot-stop entfernst.',
  error: 'Lauf mit Fehler abgebrochen, keine weiteren Änderungen.',
};

/** Labels every project needs (the `from:<repo>` pattern lives in the harness repo only). */
export const REQUIRED_LABELS = Object.freeze([
  'idea', 'milestone-proposal', 'on-hold', STOP, RUNNING, 'prio', 'feature', 'bug', 'chore',
]);
/** @type {Record<string, string>} */
const LABEL_COLORS = {
  idea: 'c5def5', 'milestone-proposal': '5319e7', 'on-hold': 'fbca04', [STOP]: 'b60205', [RUNNING]: '0e8a16',
  prio: 'd93f0b', feature: 'a2eeef', bug: 'd73a4a', chore: 'ededed',
};
const ISSUE_BODY = [
  'Statusseite des Autopiloten. Jeder Lauf schreibt hier einen kurzen Bericht als Kommentar.',
  '',
  `Setze das Label \`${STOP}\`, um alle Läufe anzuhalten. Entferne es, damit sie wieder laufen.`,
  `Das Label \`${RUNNING}\` zeigt einen laufenden Lauf an; es verfällt nach 3 Stunden von selbst.`,
].join('\n');

/** @param {any} v */
const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);
/** @param {string} a @param {string} b */
const same = (a, b) => a.toLowerCase() === b.toLowerCase();

/**
 * @param {{labels: string[], lockSetAt: string | null, now: string}} input
 * @returns {'free' | 'held' | 'stale'} stale: the lock is older than 3 hours, or its time is unknown
 */
export function lockState({ labels, lockSetAt, now }) {
  const nowMs = Date.parse(now);
  if (Number.isNaN(nowMs)) throw new Error('invalid now');
  if (!labels.some((l) => same(l, RUNNING))) return 'free';
  const setMs = lockSetAt === null ? NaN : Date.parse(lockSetAt);
  if (Number.isNaN(setMs)) return 'stale';
  return nowMs - setMs > STALE_MS ? 'stale' : 'held';
}

/** @param {any} labels @returns {string[]} */
function labelNames(labels) {
  if (!Array.isArray(labels)) throw new Error('unexpected type for labels');
  return labels.map((l) => {
    if (isObject(l) && typeof l.name === 'string') return l.name;
    throw new Error('unexpected type for label name');
  });
}

/**
 * Runs `gh api -X <method> <endpoint> -f k=v …`. Throws a generic error (never the output).
 * @param {string} method @param {string} endpoint @param {[string, string][]} [fields]
 */
function ghWrite(method, endpoint, fields = []) {
  let raw;
  try {
    raw = execFileSync('gh', ['api', '-X', method, endpoint, ...fields.flatMap(([k, v]) => ['-f', `${k}=${v}`])],
      { encoding: 'utf8', maxBuffer: 16 * 1024 * 1024, stdio: ['ignore', 'pipe', 'ignore'] });
  } catch (err) {
    const status = /** @type {any} */ (err)?.status;
    throw new Error(`gh api ${method} ${endpoint} failed (exit ${typeof status === 'number' ? status : 'unknown'})`);
  }
  if (raw.trim() === '') return null;
  try {
    return JSON.parse(raw);
  } catch {
    throw new Error(`invalid JSON from ${method} ${endpoint}`);
  }
}

/**
 * @typedef {{ghJson: (e: string) => any, ghWrite: (m: string, e: string, f?: [string, string][]) => any}} Gh
 */

/** The oldest open issue titled exactly "Autopilot" created by the bot, or null. @param {string} base @param {Gh} gh */
async function findStatusIssue(base, gh) {
  const items = await fetchAll(`${base}/issues?state=open&creator=${BOT}`, { ghJson: gh.ghJson });
  /** @type {{number: number, labels: string[]} | null} */
  let found = null;
  for (const item of items) {
    if (!isObject(item)) throw new Error('unexpected issue entry');
    if (item.pull_request !== undefined || item.title !== STATUS_TITLE) continue;
    if (!isObject(item.user) || typeof item.user.login !== 'string' || !same(item.user.login, BOT)) continue;
    if (!Number.isInteger(item.number)) throw new Error('unexpected issue number');
    if (found === null || item.number < found.number) found = { number: item.number, labels: labelNames(item.labels) };
  }
  return found;
}

/** @param {string} base @param {Gh} gh */
async function createStatusIssue(base, gh) {
  const created = await gh.ghWrite('POST', `${base}/issues`, [['title', STATUS_TITLE], ['body', ISSUE_BODY]]);
  if (!isObject(created) || !Number.isInteger(created.number)) throw new Error('unexpected response when creating the status issue');
  if (!isObject(created.user) || typeof created.user.login !== 'string' || !same(created.user.login, BOT)) {
    throw new Error(`status issue was not created by ${BOT}; check the gh login`);
  }
  return { number: /** @type {number} */ (created.number), labels: [] };
}

/** @param {string} base @param {Gh} gh */
async function ensureLabels(base, gh) {
  const existing = labelNames(await fetchAll(`${base}/labels`, { ghJson: gh.ghJson }));
  for (const name of REQUIRED_LABELS) {
    if (existing.some((l) => same(l, name))) continue;
    await gh.ghWrite('POST', `${base}/labels`, [['name', name], ['color', LABEL_COLORS[name]]]);
  }
}

/**
 * The newest bot comment that starts with the lock marker (by created_at, then id), or null.
 * @param {string} base @param {number} n @param {Gh} gh
 * @returns {Promise<{at: string, nonce: string | null} | null>}
 */
async function newestLock(base, n, gh) {
  const comments = await fetchAll(`${base}/issues/${n}/comments`, { ghJson: gh.ghJson });
  /** @type {{at: string, ms: number, id: number, nonce: string | null} | null} */
  let newest = null;
  for (const c of comments) {
    if (!isObject(c) || !isObject(c.user) || typeof c.user.login !== 'string') throw new Error('unexpected comment entry');
    if (!same(c.user.login, BOT)) continue;
    if ((c.body !== null && typeof c.body !== 'string') || typeof c.created_at !== 'string') throw new Error('unexpected comment entry');
    if (!c.body?.startsWith(LOCK_MARKER)) continue;
    if (!Number.isInteger(c.id)) throw new Error('unexpected comment entry');
    const nonce = /^<!-- autopilot-lock: \S+ ([0-9a-f]{32}) -->/.exec(c.body)?.[1] ?? null;
    const ms = Date.parse(c.created_at);
    if (newest === null || ms > newest.ms || (ms === newest.ms && c.id > newest.id)) newest = { at: c.created_at, ms, id: c.id, nonce };
  }
  return newest && { at: newest.at, nonce: newest.nonce };
}

/** @param {string} base @param {Gh} gh @param {() => string} now @param {() => string} makeNonce */
async function acquire(base, gh, now, makeNonce) {
  const issue = (await findStatusIssue(base, gh)) ?? (await createStatusIssue(base, gh));
  // Only the bot's own status issue counts here; enqueue.mjs honours autopilot-stop on any open
  // "Autopilot" issue. Both directions fail safe (the stricter check stops merges).
  if (issue.labels.some((l) => same(l, STOP))) return { code: 3, stdout: 'stopped\n', stderr: '' };
  await ensureLabels(base, gh);
  const nowIso = now();
  const before = await newestLock(base, issue.number, gh);
  if (lockState({ labels: issue.labels, lockSetAt: before?.at ?? null, now: nowIso }) === 'held') return { code: 4, stdout: 'held\n', stderr: '' };
  const nonce = makeNonce();
  await gh.ghWrite('POST', `${base}/issues/${issue.number}/comments`,
    [['body', `${LOCK_MARKER}${new Date(nowIso).toISOString()} ${nonce} -->\nAutopilot-Lauf gestartet.`]]);
  await gh.ghWrite('POST', `${base}/issues/${issue.number}/labels`, [['labels[]', RUNNING]]);
  // A run that locked at the same time may have commented after us: only the newest lock wins.
  const after = await newestLock(base, issue.number, gh);
  if (after?.nonce !== nonce) return { code: 4, stdout: 'held\n', stderr: '' };
  return { code: 0, stdout: `acquired #${issue.number} ${nonce}\n`, stderr: '' };
}

/** @param {string} base @param {Gh} gh @param {string} nonce */
async function release(base, gh, nonce) {
  const issue = await findStatusIssue(base, gh);
  if (!issue) return { code: 0, stdout: 'not owner\n', stderr: '' };
  const lock = await newestLock(base, issue.number, gh);
  if (lock?.nonce !== nonce) return { code: 0, stdout: 'not owner\n', stderr: '' };
  const label = issue.labels.find((l) => same(l, RUNNING));
  if (label) await gh.ghWrite('DELETE', `${base}/issues/${issue.number}/labels/${encodeURIComponent(label)}`);
  return { code: 0, stdout: 'released\n', stderr: '' };
}

/** @param {string} base @param {Gh} gh @param {'guard' | 'error'} kind */
async function alert(base, gh, kind) {
  const issue = (await findStatusIssue(base, gh)) ?? (await createStatusIssue(base, gh));
  if (kind === 'guard') await gh.ghWrite('POST', `${base}/issues/${issue.number}/labels`, [['labels[]', STOP]]);
  await gh.ghWrite('POST', `${base}/issues/${issue.number}/comments`, [['body', `<!-- autopilot-alert: ${kind} -->\n${ALERTS[kind]}`]]);
  return { code: 0, stdout: `alerted #${issue.number}\n`, stderr: '' };
}

/**
 * @param {string[]} argv
 * @param {{ghJson?: Gh['ghJson'], ghWrite?: Gh['ghWrite'], remote?: () => string|null, now?: () => string,
 *   nonce?: () => string}} [deps]
 * @returns {Promise<{code: number, stdout: string, stderr: string}>}
 */
export async function main(argv, deps = {}) {
  const [cmd, arg, ...extra] = argv;
  const ok = !extra.length && (
    (cmd === 'acquire' && arg === undefined)
    || (cmd === 'release' && NONCE.test(arg ?? ''))
    || (cmd === 'alert' && (arg === 'guard' || arg === 'error')));
  if (!ok) return { code: 2, stdout: '', stderr: `${USAGE}\n` };
  const repo = (deps.remote ?? originRepo)();
  if (!repo) return { code: 1, stdout: '', stderr: 'run-lock: cannot determine repo from git remote origin\n' };
  const base = `repos/${repo}`;
  /** @type {Gh} */
  const gh = { ghJson: deps.ghJson ?? ghJson, ghWrite: deps.ghWrite ?? ghWrite };
  try {
    if (cmd === 'release') return await release(base, gh, /** @type {string} */ (arg));
    if (cmd === 'alert') return await alert(base, gh, /** @type {'guard' | 'error'} */ (arg));
    return await acquire(base, gh, deps.now ?? (() => new Date().toISOString()), deps.nonce ?? (() => randomBytes(16).toString('hex')));
  } catch (err) {
    return { code: 1, stdout: '', stderr: `run-lock: ${err instanceof Error ? err.message : String(err)}\n` };
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const r = await main(process.argv.slice(2));
  process.stdout.write(r.stdout);
  process.stderr.write(r.stderr);
  process.exitCode = r.code;
}
