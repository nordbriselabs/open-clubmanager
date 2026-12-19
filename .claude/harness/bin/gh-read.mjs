#!/usr/bin/env node
// @ts-check
// Filtered GitHub reads: the only way agents may read issue/PR/comment text.
// Text from anyone except the founder and the bot is dropped (prompt-injection layer 1).
// Kinds: issues, issue, comments, pulls, pull, reviews, review-comments, reactions,
// comment-reactions, diff (raw PR diff, capped at 2 MB), checks (check runs and failure annotations
// of the PR head; `--wait <s>` polls until CI is done or s seconds passed). diff and checks follow
// the pull author rule (founder, bot, dependabot). `issues` and `pulls` take `--brief`: no bodies.
import { execFileSync } from 'node:child_process';
import { realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

export const ALLOWED_AUTHORS = ['Waschndolos', 'nordbrise-agent'];
const DEPENDABOT = 'dependabot[bot]';
const PAGE_SIZE = 100;
const MAX_PAGES = 50;
export const DIFF_CAP = 2 * 1024 * 1024;
const ANNOTATIONS_MAX = 50;
const MESSAGE_MAX = 500;
const NAME_MAX = 200;
const FAILED = new Set(['failure', 'timed_out', 'cancelled', 'action_required']);
// A Bash call is killed after 10 minutes at most, so one wait must end well before that.
export const WAIT_MAX = 480;
export const POLL_SECONDS = 20;

const USAGE = `usage: gh-read.mjs <kind> [args]
  issues [--label L] [--state S] [--milestone N] [--brief]
  issue <n> | comments <n> | pulls [--brief] | pull <n>
  reviews <n> | review-comments <n> | reactions <n> | comment-reactions <comment-id>
  diff <n> | checks <n> [--wait <seconds, 1-${WAIT_MAX}>]`;

/** @param {any} v */
const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);
/** @param {string} a @param {string} b */
const sameLogin = (a, b) => a.toLowerCase() === b.toLowerCase();

/** @param {string} field @param {any} v */
function strOrNull(field, v) {
  if (v !== undefined && v !== null && typeof v !== 'string') throw new Error(`unexpected type for ${field}`);
  return v;
}

/** @param {any} labels */
function projectLabels(labels) {
  if (labels === undefined) return undefined;
  if (!Array.isArray(labels)) throw new Error('unexpected type for labels');
  return labels.map((/** @type {any} */ l) => {
    if (typeof l === 'string') return l;
    if (isObject(l) && typeof l.name === 'string') return l.name;
    throw new Error('unexpected type for label name');
  });
}

/** @param {any} item @param {string} kind */
function project(item, kind) {
  const user = { login: item.user.login };
  if (kind === 'reactions' || kind === 'comment-reactions') {
    return { content: strOrNull('content', item.content), user, created_at: strOrNull('created_at', item.created_at) };
  }
  if (item.number !== undefined && !Number.isInteger(item.number)) throw new Error('unexpected type for number');
  const out = {
    number: item.number,
    title: strOrNull('title', item.title),
    body: strOrNull('body', item.body),
    user,
    labels: projectLabels(item.labels),
    state: strOrNull('state', item.state),
    created_at: strOrNull('created_at', item.created_at),
    updated_at: strOrNull('updated_at', item.updated_at),
    html_url: strOrNull('html_url', item.html_url),
  };
  if (kind === 'comments') {
    // Comment ids let callers read the reactions on one comment (comment-reactions).
    if (!Number.isInteger(item.id)) throw new Error('unexpected type for id');
    out.id = item.id;
  }
  if (item.head !== undefined) {
    if (!isObject(item.head) || typeof item.head.sha !== 'string' || typeof item.head.ref !== 'string') throw new Error('unexpected type for head');
    out.head = { sha: item.head.sha, ref: item.head.ref };
  }
  if (kind === 'pull' || kind === 'pulls') {
    // In the merge queue / auto-merge armed: a structural fact set by enqueue.mjs, not text anyone can write.
    if (item.auto_merge !== null && !isObject(item.auto_merge)) throw new Error('unexpected type for auto_merge');
    out.queued = item.auto_merge !== null;
  }
  if (kind === 'pull') {
    // A merge conflict with the base branch: structural, computed by GitHub (only the single PR has it).
    const state = item.mergeable_state ?? null;
    if (state !== null && typeof state !== 'string') throw new Error('unexpected type for mergeable_state');
    out.conflicts = state === 'dirty';
  }
  if (item.milestone !== undefined) {
    if (item.milestone === null) out.milestone = null;
    else if (isObject(item.milestone) && Number.isInteger(item.milestone.number)) out.milestone = { number: item.milestone.number };
    else throw new Error('unexpected type for milestone');
  }
  return out;
}

/**
 * Keep only items by allowed authors, reduced to a fixed field set.
 * @param {any[]} items @param {string} kind
 * @returns {any[]}
 */
export function filterItems(items, kind) {
  const isPull = kind === 'pulls' || kind === 'pull';
  const result = [];
  for (const item of items) {
    const login = isObject(item) && isObject(item.user) ? item.user.login : undefined;
    if (typeof login !== 'string') continue;
    if (ALLOWED_AUTHORS.some((a) => sameLogin(a, login))) {
      result.push(project(item, kind));
    } else if (isPull && sameLogin(login, DEPENDABOT)) {
      result.push({ ...project(item, kind), body: null });
    }
  }
  return result;
}

const BRIEF_FIELDS = {
  issues: ['number', 'title', 'labels', 'milestone', 'created_at'],
  pulls: ['number', 'title', 'user', 'head', 'queued', 'created_at', 'updated_at'],
};

/**
 * The listing without bodies and links: what the orchestrator needs to pick work, at a fraction
 * of the size. Applied after filterItems, so it never widens what may be read.
 * @param {any[]} items @param {'issues' | 'pulls'} kind
 */
export function brief(items, kind) {
  return items.map((i) => Object.fromEntries(BRIEF_FIELDS[kind].filter((f) => i[f] !== undefined).map((f) => [f, i[f]])));
}

/**
 * Fetch every page. Any failure rejects; a partial result is never returned.
 * @param {string} endpoint @param {{ghJson: (endpoint: string) => any}} deps
 * @returns {Promise<any[]>}
 */
export async function fetchAll(endpoint, { ghJson }) {
  const sep = endpoint.includes('?') ? '&' : '?';
  const all = [];
  for (let page = 1; page <= MAX_PAGES; page++) {
    const data = await ghJson(`${endpoint}${sep}per_page=${PAGE_SIZE}&page=${page}`);
    if (!Array.isArray(data)) throw new Error(`expected an array from ${endpoint}, page ${page}`);
    all.push(...data);
    if (data.length < PAGE_SIZE) return all;
  }
  throw new Error(`more than ${MAX_PAGES} pages for ${endpoint}`);
}

/** @param {string} url @returns {string|null} */
export function parseRemote(url) {
  const m = /[/:]([^/:]+)\/([^/:]+?)(?:\.git)?\/?$/.exec(url.trim());
  return m ? `${m[1]}/${m[2]}` : null;
}

/** @param {string} endpoint */
export function ghJson(endpoint) {
  // Never surface response content: only the endpoint and exit status leave this function.
  let raw;
  try {
    raw = execFileSync('gh', ['api', endpoint], { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024, stdio: ['ignore', 'pipe', 'ignore'] });
  } catch (err) {
    const status = /** @type {any} */ (err)?.status;
    throw new Error(`gh api ${endpoint} failed (exit ${typeof status === 'number' ? status : 'unknown'})`);
  }
  try {
    return JSON.parse(raw);
  } catch {
    throw new Error(`invalid JSON from ${endpoint}`);
  }
}

/** Raw (non-JSON) response with an Accept header. @param {string} endpoint @param {string} accept */
export function ghText(endpoint, accept) {
  try {
    return execFileSync('gh', ['api', '-H', `Accept: ${accept}`, endpoint], { encoding: 'utf8', maxBuffer: 256 * 1024 * 1024, stdio: ['ignore', 'pipe', 'ignore'] });
  } catch (err) {
    const status = /** @type {any} */ (err)?.status;
    throw new Error(`gh api ${endpoint} failed (exit ${typeof status === 'number' ? status : 'unknown'})`);
  }
}

export function originRepo() {
  try {
    return parseRemote(execFileSync('git', ['remote', 'get-url', 'origin'], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] }));
  } catch {
    return null;
  }
}

/** @type {Record<string, (n: number) => string>} */
const NUMBERED = {
  issue: (n) => `issues/${n}`,
  pull: (n) => `pulls/${n}`,
  comments: (n) => `issues/${n}/comments`,
  reviews: (n) => `pulls/${n}/reviews`,
  'review-comments': (n) => `pulls/${n}/comments`,
  reactions: (n) => `issues/${n}/reactions`,
  'comment-reactions': (n) => `issues/comments/${n}/reactions`,
};

/**
 * The PR if its author may be read as code (founder, bot, dependabot), else null.
 * @param {string} base @param {number} n @param {(e: string) => any} read
 * @returns {Promise<{sha: string} | null>}
 */
async function readablePull(base, n, read) {
  const pr = await read(`${base}/pulls/${n}`);
  if (!isObject(pr)) throw new Error(`expected an object from ${base}/pulls/${n}`);
  const login = isObject(pr.user) ? pr.user.login : undefined;
  if (typeof login !== 'string' || ![...ALLOWED_AUTHORS, DEPENDABOT].some((a) => sameLogin(a, login))) return null;
  if (!isObject(pr.head) || typeof pr.head.sha !== 'string' || !/^[0-9a-f]{40}$/.test(pr.head.sha)) throw new Error('unexpected type for head');
  return { sha: pr.head.sha };
}

/** At most DIFF_CAP bytes, cut on a UTF-8 boundary, plus a final marker line when cut. @param {string} text */
function capDiff(text) {
  const buf = Buffer.from(text, 'utf8');
  if (buf.length <= DIFF_CAP) return text;
  let end = DIFF_CAP;
  while (end > 0 && (buf[end] & 0xc0) === 0x80) end -= 1;
  return `${buf.subarray(0, end).toString('utf8')}\n[diff truncated]\n`;
}

/** @param {any} v @param {string} field */
function str(v, field) {
  if (typeof v !== 'string') throw new Error(`unexpected type for ${field}`);
  return v;
}

/**
 * Check runs of a commit and the annotations of failed runs, reduced to fixed fields.
 * @param {string} base @param {string} sha @param {(e: string) => any} read
 */
async function checksOf(base, sha, read) {
  /** @type {{id: number, name: string, status: string, conclusion: string | null}[]} */
  const runs = [];
  for (let page = 1; ; page++) {
    if (page > MAX_PAGES) throw new Error(`more than ${MAX_PAGES} pages of check runs`);
    const data = await read(`${base}/commits/${sha}/check-runs?per_page=${PAGE_SIZE}&page=${page}`);
    if (!isObject(data) || !Array.isArray(data.check_runs) || !Number.isInteger(data.total_count)) throw new Error('unexpected check-runs shape');
    for (const r of data.check_runs) {
      if (!isObject(r) || !Number.isInteger(r.id)) throw new Error('unexpected type for check run id');
      if (r.conclusion !== null && typeof r.conclusion !== 'string') throw new Error('unexpected type for conclusion');
      runs.push({ id: r.id, name: str(r.name, 'name').slice(0, NAME_MAX), status: str(r.status, 'status'), conclusion: r.conclusion });
    }
    if (data.check_runs.length < PAGE_SIZE || runs.length >= data.total_count) break;
  }
  const failures = [];
  for (const r of runs.filter((x) => x.conclusion !== null && FAILED.has(x.conclusion))) {
    const list = await read(`${base}/check-runs/${r.id}/annotations?per_page=${ANNOTATIONS_MAX}`);
    if (!Array.isArray(list)) throw new Error('unexpected annotations shape');
    const annotations = list.slice(0, ANNOTATIONS_MAX).map((a) => {
      if (!isObject(a) || !Number.isInteger(a.start_line)) throw new Error('unexpected annotation shape');
      return { path: str(a.path, 'path').slice(0, NAME_MAX), start_line: a.start_line, message: str(a.message, 'message').slice(0, MESSAGE_MAX) };
    });
    failures.push({ name: r.name, annotations });
  }
  // No runs yet (CI not started or not registered) counts as running, never as green.
  return { sha, none: runs.length === 0, pending: runs.length === 0 || runs.some((r) => r.status !== 'completed'), runs, failures };
}

/** @param {number} seconds */
const sleep = (seconds) => new Promise((resolve) => setTimeout(resolve, seconds * 1000));

/**
 * checksOf, polled until nothing is pending or the wall-clock deadline (`wait` seconds from the
 * start, API time included) has passed. The head is read again on every poll: a push during the
 * wait moves to the new head (and its author rule). Adds `waited` (seconds, rounded) when a wait
 * was asked for.
 * @param {string} base @param {number} n @param {string} sha @param {(e: string) => any} read
 * @param {number} wait @param {(s: number) => Promise<void>} pause @param {() => number} now ms
 */
async function waitForChecks(base, n, sha, read, wait, pause, now) {
  const start = now();
  let result = await checksOf(base, sha, read);
  if (wait === 0) return result;
  const deadline = start + wait * 1000;
  while (result.pending) {
    const left = (deadline - now()) / 1000;
    if (left <= 0) break;
    await pause(Math.min(POLL_SECONDS, left));
    const pr = await readablePull(base, n, read);
    if (pr === null) return null;
    result = await checksOf(base, pr.sha, read);
  }
  return { ...result, waited: Math.round((now() - start) / 1000) };
}

/** @param {string[]} args @returns {string|null} query string or null on bad usage */
function issuesQuery(args) {
  /** @type {Record<string, string>} */
  const opts = { state: 'open' };
  const flags = { '--label': 'labels', '--state': 'state', '--milestone': 'milestone' };
  for (let i = 0; i < args.length; i += 2) {
    const key = /** @type {Record<string,string>} */ (flags)[args[i]];
    const val = args[i + 1];
    if (!key || val === undefined || val === '') return null;
    if (key === 'milestone' && !/^(\d+|\*|none)$/.test(val)) return null;
    opts[key] = val;
  }
  return Object.entries(opts).map(([k, v]) => `${k}=${encodeURIComponent(v)}`).join('&');
}

/**
 * @param {string[]} argv
 * @param {{ghJson?: (e: string) => any, ghText?: (e: string, accept: string) => any, remote?: () => string|null, sleep?: (s: number) => Promise<void>, now?: () => number}} [deps]
 * @returns {Promise<{code: number, stdout: string, stderr: string}>}
 */
export async function main(argv, deps = {}) {
  const read = deps.ghJson ?? ghJson;
  const bad = () => ({ code: 2, stdout: '', stderr: `${USAGE}\n` });
  const [kind, ...args] = argv;
  const isBrief = (kind === 'issues' || kind === 'pulls') && args.includes('--brief');
  let rest = isBrief ? args.filter((a) => a !== '--brief') : args;
  if (isBrief && args.filter((a) => a === '--brief').length > 1) return bad();
  /** @type {number} */
  let wait = 0;
  if (kind === 'checks' && rest.length === 3 && rest[1] === '--wait') {
    if (!/^[1-9]\d*$/.test(rest[2]) || Number(rest[2]) > WAIT_MAX) return bad();
    wait = Number(rest[2]);
    rest = [rest[0]];
  }
  /** @type {string} */
  let path;
  if (kind === 'issues') {
    const q = issuesQuery(rest);
    if (q === null) return bad();
    path = `issues?${q}`;
  } else if (kind === 'pulls') {
    if (rest.length) return bad();
    path = 'pulls?state=open';
  } else if (kind === 'diff' || kind === 'checks') {
    if (rest.length !== 1 || !/^[1-9]\d*$/.test(rest[0])) return bad();
    path = `pulls/${rest[0]}`;
  } else if (kind in NUMBERED && Object.hasOwn(NUMBERED, kind)) {
    if (rest.length !== 1 || !/^[1-9]\d*$/.test(rest[0])) return bad();
    path = NUMBERED[kind](Number(rest[0]));
  } else {
    return bad();
  }

  const repo = (deps.remote ?? originRepo)();
  if (!repo) return { code: 1, stdout: '', stderr: 'gh-read: cannot determine repo from git remote origin\n' };
  const endpoint = `repos/${repo}/${path}`;
  try {
    if (kind === 'diff' || kind === 'checks') {
      const base = `repos/${repo}`;
      const pr = await readablePull(base, Number(rest[0]), read);
      if (pr === null) return { code: 0, stdout: 'null\n', stderr: '' };
      if (kind === 'checks') {
        const result = await waitForChecks(base, Number(rest[0]), pr.sha, read, wait, deps.sleep ?? sleep, deps.now ?? Date.now);
        if (result === null) return { code: 0, stdout: 'null\n', stderr: '' };
        return { code: 0, stdout: `${JSON.stringify(result, null, 2)}\n`, stderr: '' };
      }
      const text = await (deps.ghText ?? ghText)(endpoint, 'application/vnd.github.diff');
      if (typeof text !== 'string') throw new Error(`expected text from ${endpoint}`);
      return { code: 0, stdout: capDiff(text), stderr: '' };
    }
    if (kind === 'issue' || kind === 'pull') {
      const data = await read(endpoint);
      if (!isObject(data)) throw new Error(`expected an object from ${endpoint}`);
      return { code: 0, stdout: `${JSON.stringify(filterItems([data], kind)[0] ?? null, null, 2)}\n`, stderr: '' };
    }
    let items = await fetchAll(endpoint, { ghJson: read });
    if (kind === 'issues') items = items.filter((i) => !(isObject(i) && 'pull_request' in i));
    const out = filterItems(items, kind);
    if (isBrief) return { code: 0, stdout: `${JSON.stringify(brief(out, /** @type {'issues' | 'pulls'} */ (kind)))}\n`, stderr: '' };
    return { code: 0, stdout: `${JSON.stringify(out, null, 2)}\n`, stderr: '' };
  } catch (err) {
    return { code: 1, stdout: '', stderr: `gh-read: ${err instanceof Error ? err.message : String(err)}\n` };
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  // A reader that stops early (| head) closes the pipe: exit quietly instead of crashing.
  process.stdout.on('error', (err) => {
    if (/** @type {any} */ (err)?.code === 'EPIPE') process.exit(0);
    throw err;
  });
  const r = await main(process.argv.slice(2));
  process.stdout.write(r.stdout);
  process.stderr.write(r.stderr);
  process.exitCode = r.code;
}
