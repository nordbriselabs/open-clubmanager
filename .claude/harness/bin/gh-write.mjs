#!/usr/bin/env node
// @ts-check
// Fixed GitHub writes over REST (GraphQL, and so gh issue/pr porcelain, is blocked in cloud sessions).
// Run from the project root: node .claude/harness/bin/gh-write.mjs <kind> [args]
//   issue-create --title T --label L [--label L2 …] [--milestone <title>] --body-file F   "created #N"
//   harness-issue --title T --body-file F       issue in nordbriselabs/harness, label from:<repo>
//   comment <n> --body-file F                   comment on an issue or PR             "commented #N"
//   issue-close <n>                             issues only, state=closed             "closed #N"
//   pr-create --title T --body-file F           head = current claude/… branch        "created #N"
//   pr-close <n> | pr-update-branch <n>         open bot PRs on claude/… branches     "closed #N" / "updated #N"
//   dependabot-rebase <n>                       fixed "@dependabot rebase" on an open, unqueued
//                                               Dependabot PR, at most once a day     "rebase requested #N"
//   milestone-create --title T | milestone-close <number>
// Every write goes to origin, except harness-issue (fixed target). There is no kind that removes
// labels, edits bodies or titles, deletes, merges or posts reviews. JSON goes to gh on stdin
// (--input -), so body text never becomes an argument. Errors never echo response or body text.
// Exit 0 ok, 1 error or refusal, 2 usage.
import { execFileSync } from 'node:child_process';
import { closeSync, constants, fstatSync, lstatSync, openSync, readSync, realpathSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { fetchAll, ghJson, originRepo } from './gh-read.mjs';

export const HARNESS_REPO = 'nordbriselabs/harness';
const BOT = 'nordbrise-agent';
const RUNNING = 'autopilot-running';
const STATUS_TITLE = 'Autopilot';
/** The founder's control labels: an issue carrying one is closed only by the founder. */
const FOUNDER_LABELS = ['on-hold', 'autopilot-stop'];
const SYNC_PREFIX = 'claude/harness-sync-';
const DEPENDABOT = 'dependabot[bot]';
/** The only Dependabot command agents send; any other one (merge, ignore …) bypasses the gate. */
const REBASE_COMMAND = '@dependabot rebase';
const REBASE_INTERVAL_MS = 24 * 60 * 60 * 1000;
const CLAUDE_BRANCH = /^claude\/[\w./-]+$/;
const NUMBER = /^[1-9]\d*$/;
const LABEL = /^[A-Za-z0-9:._ -]{1,50}$/;
// C0 and C1 control characters, DEL, line and paragraph separators.
const CONTROL = /[\u0000-\u001f\u007f-\u009f\u2028\u2029]/;
const MAX_BODY = 65536;

const USAGE = `usage: gh-write.mjs <kind> [args]
  issue-create --title T --label L [--label L2 …] [--milestone <title>] --body-file F
  harness-issue --title T --body-file F | comment <n> --body-file F | issue-close <n>
  pr-create --title T --body-file F | pr-close <n> | pr-update-branch <n> | dependabot-rebase <n>
  milestone-create --title T | milestone-close <number>`;

/**
 * Per kind: number of positional numbers, and the options with `required` and `repeat`.
 * @type {Record<string, {num: boolean, opts: Record<string, {required: boolean, repeat?: boolean}>}>}
 */
const KINDS = {
  'issue-create': { num: false, opts: { '--title': { required: true }, '--label': { required: true, repeat: true }, '--milestone': { required: false }, '--body-file': { required: true } } },
  'harness-issue': { num: false, opts: { '--title': { required: true }, '--body-file': { required: true } } },
  comment: { num: true, opts: { '--body-file': { required: true } } },
  'issue-close': { num: true, opts: {} },
  'pr-create': { num: false, opts: { '--title': { required: true }, '--body-file': { required: true } } },
  'pr-close': { num: true, opts: {} },
  'pr-update-branch': { num: true, opts: {} },
  'dependabot-rebase': { num: true, opts: {} },
  'milestone-create': { num: false, opts: { '--title': { required: true } } },
  'milestone-close': { num: true, opts: {} },
};

/** @param {any} v */
const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);
/** @param {string} a @param {string} b */
const same = (a, b) => a.toLowerCase() === b.toLowerCase();

/** @param {string} t */
const validTitle = (t) => t.length >= 1 && t.length <= 256 && !CONTROL.test(t);
/** @param {string} l */
const validLabel = (l) => LABEL.test(l) && !same(l.trim(), RUNNING);

/**
 * Strict parsing; null on any deviation from the kind's form.
 * @param {string} kind @param {string[]} args
 * @returns {{n: number | null, opts: Record<string, string[]>} | null}
 */
function parseArgs(kind, args) {
  const spec = KINDS[kind];
  /** @type {Record<string, string[]>} */
  const opts = {};
  /** @type {string[]} */
  const positional = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (!a.startsWith('-')) {
      positional.push(a);
      continue;
    }
    if (!Object.hasOwn(spec.opts, a)) return null;
    const value = args[i + 1];
    if (value === undefined || value.startsWith('--')) return null;
    i += 1;
    if (opts[a] && !spec.opts[a].repeat) return null;
    (opts[a] ??= []).push(value);
  }
  for (const [name, o] of Object.entries(spec.opts)) if (o.required && !opts[name]) return null;
  if (positional.length !== (spec.num ? 1 : 0)) return null;
  if (spec.num && !NUMBER.test(positional[0])) return null;
  for (const name of ['--title', '--milestone']) if (opts[name] && !validTitle(opts[name][0])) return null;
  if (opts['--label'] && !opts['--label'].every(validLabel)) return null;
  return { n: spec.num ? Number(positional[0]) : null, opts };
}

/** @param {string} root */
function realRoot(root) {
  try {
    return realpathSync(root);
  } catch {
    return null;
  }
}

/**
 * Reads a body file: a regular file (not a symlink) inside the temp directory, at most 64 KiB,
 * non-empty, valid UTF-8. Errors name the check, never the content.
 * @param {string} file @returns {string}
 */
export function readBodyFile(file) {
  const fail = (/** @type {string} */ why) => new Error(`body file rejected: ${why}`);
  let real;
  try {
    if (lstatSync(file).isSymbolicLink()) throw fail('it is a symlink');
    real = realpathSync(file);
  } catch (err) {
    if (err instanceof Error && err.message.startsWith('body file')) throw err;
    throw fail('it cannot be read');
  }
  const roots = [tmpdir(), '/tmp'].map(realRoot).filter((r) => r !== null);
  const within = roots.some((r) => {
    const rel = path.relative(/** @type {string} */ (r), real);
    return rel !== '' && rel !== '..' && !rel.startsWith(`..${path.sep}`) && !path.isAbsolute(rel);
  });
  if (!within) throw fail('it must lie inside the temp directory');
  let fd;
  try {
    fd = openSync(real, constants.O_RDONLY | constants.O_NOFOLLOW);
  } catch {
    throw fail('it cannot be read');
  }
  try {
    const st = fstatSync(fd);
    if (!st.isFile()) throw fail('it is not a regular file');
    if (st.size > MAX_BODY) throw fail(`it is larger than ${MAX_BODY} bytes`);
    const buf = Buffer.alloc(MAX_BODY + 1);
    let len = 0;
    for (let got; len < buf.length && (got = readSync(fd, buf, len, buf.length - len, null)) > 0;) len += got;
    if (len > MAX_BODY) throw fail(`it is larger than ${MAX_BODY} bytes`);
    if (len === 0) throw fail('it is empty');
    try {
      return new TextDecoder('utf-8', { fatal: true }).decode(buf.subarray(0, len));
    } catch {
      throw fail('it is not valid UTF-8');
    }
  } finally {
    closeSync(fd);
  }
}

/**
 * `gh api -X <method> <endpoint> --input -` with the JSON payload on stdin. Throws a generic error.
 * @param {string} method @param {string} endpoint @param {object} payload
 */
export function ghSend(method, endpoint, payload) {
  let raw;
  try {
    raw = execFileSync('gh', ['api', '-X', method, endpoint, '--input', '-'],
      { input: JSON.stringify(payload), encoding: 'utf8', maxBuffer: 16 * 1024 * 1024, stdio: ['pipe', 'pipe', 'ignore'] });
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

function currentBranch() {
  return execFileSync('git', ['rev-parse', '--abbrev-ref', 'HEAD'], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }).trim();
}

/** @param {any} created @param {string} what */
function numberOf(created, what) {
  if (!isObject(created) || !Number.isInteger(created.number)) throw new Error(`unexpected response when creating the ${what}`);
  return /** @type {number} */ (created.number);
}

/**
 * @typedef {{ghJson: (e: string) => any, ghSend: (m: string, e: string, p: object) => any,
 *   remote: () => string | null, branch: () => string, readBody: (f: string) => string, now: () => number}} Deps
 */

/**
 * Reads PR n and checks that agents may close or update it. Returns its head SHA.
 * @param {string} base @param {string} repo @param {number} n @param {Deps} d
 */
async function ownPullHead(base, repo, n, d) {
  const pr = await d.ghJson(`${base}/pulls/${n}`);
  if (!isObject(pr) || !isObject(pr.user) || typeof pr.user.login !== 'string' || !isObject(pr.head)
    || typeof pr.head.ref !== 'string' || typeof pr.head.sha !== 'string') {
    throw new Error('unexpected pull request shape');
  }
  if (pr.state !== 'open') throw new Error(`refused: #${n} is not open`);
  if (!same(pr.user.login, BOT)) throw new Error(`refused: #${n} is not by ${BOT}`);
  if (!pr.head.ref.startsWith('claude/')) throw new Error(`refused: #${n} is not on a claude/ branch`);
  if (pr.head.ref.startsWith(SYNC_PREFIX)) throw new Error(`refused: #${n} is a harness sync PR (founder's)`);
  if (!isObject(pr.head.repo) || typeof pr.head.repo.full_name !== 'string' || !same(pr.head.repo.full_name, repo)) {
    throw new Error(`refused: the head of #${n} is not in ${repo}`);
  }
  if (!/^[0-9a-f]{40}$/.test(pr.head.sha)) throw new Error('unexpected head SHA');
  return /** @type {string} */ (pr.head.sha);
}

/**
 * Asks Dependabot to rebuild PR n on the latest default branch. Only for an open Dependabot PR on
 * a dependabot/ branch in this repo that is not queued: a rebase changes the head, and a queued
 * PR would then merge a head nobody reviewed. At most one request per PR within 24 hours.
 * @param {string} base @param {string} repo @param {number} n @param {Deps} d
 */
async function requestDependabotRebase(base, repo, n, d) {
  const pr = await d.ghJson(`${base}/pulls/${n}`);
  if (!isObject(pr) || !isObject(pr.user) || typeof pr.user.login !== 'string' || !isObject(pr.head)
    || typeof pr.head.ref !== 'string' || typeof pr.state !== 'string') {
    throw new Error('unexpected pull request shape');
  }
  if (pr.state !== 'open') throw new Error(`refused: #${n} is not open`);
  if (!same(pr.user.login, DEPENDABOT) || !pr.head.ref.startsWith('dependabot/')) throw new Error(`refused: #${n} is not a Dependabot PR`);
  if (!isObject(pr.head.repo) || typeof pr.head.repo.full_name !== 'string' || !same(pr.head.repo.full_name, repo)) {
    throw new Error(`refused: the head of #${n} is not in ${repo}`);
  }
  if (pr.auto_merge !== null) throw new Error(`refused: #${n} is queued; a rebase would merge an unreviewed head`);
  const comments = await fetchAll(`${base}/issues/${n}/comments`, { ghJson: d.ghJson });
  const now = d.now();
  for (const c of comments) {
    if (!isObject(c) || !isObject(c.user) || typeof c.user.login !== 'string') throw new Error('unexpected comment entry');
    if (!same(c.user.login, BOT) || typeof c.body !== 'string' || c.body.trim() !== REBASE_COMMAND) continue;
    const at = Date.parse(typeof c.created_at === 'string' ? c.created_at : '');
    if (Number.isNaN(at)) throw new Error('unexpected comment entry');
    if (now - at < REBASE_INTERVAL_MS) throw new Error(`refused: a rebase of #${n} was requested less than 24 hours ago`);
  }
  const created = await d.ghSend('POST', `${base}/issues/${n}/comments`, { body: REBASE_COMMAND });
  if (!isObject(created)) throw new Error('unexpected response when commenting');
}

/**
 * @param {string} kind @param {number | null} n @param {Record<string, string[]>} opts @param {string} repo @param {Deps} d
 * @returns {Promise<string>} the stdout line
 */
async function run(kind, n, opts, repo, d) {
  const base = `repos/${repo}`;
  const title = opts['--title']?.[0] ?? '';
  const body = opts['--body-file'] ? d.readBody(opts['--body-file'][0]) : '';
  switch (kind) {
    case 'issue-create': {
      /** @type {Record<string, any>} */
      const payload = { title, body, labels: opts['--label'] };
      if (opts['--milestone']) {
        const wanted = opts['--milestone'][0];
        const open = await fetchAll(`${base}/milestones?state=open`, { ghJson: d.ghJson });
        const hit = open.find((m) => isObject(m) && m.title === wanted && Number.isInteger(m.number));
        if (!hit) throw new Error('no open milestone has exactly that title');
        payload.milestone = hit.number;
      }
      return `created #${numberOf(await d.ghSend('POST', `${base}/issues`, payload), 'issue')}`;
    }
    case 'harness-issue': {
      const label = `from:${repo.split('/')[1]}`;
      if (!LABEL.test(label)) throw new Error('the origin repo name does not make a valid label');
      const created = await d.ghSend('POST', `repos/${HARNESS_REPO}/issues`, { title, body, labels: [label] });
      return `created ${HARNESS_REPO}#${numberOf(created, 'issue')}`;
    }
    case 'comment': {
      // Dependabot obeys commands from anyone with write access, "@dependabot merge" included.
      if (/@dependabot\b/i.test(body)) throw new Error('refused: the body addresses Dependabot; use dependabot-rebase');
      const created = await d.ghSend('POST', `${base}/issues/${n}/comments`, { body });
      if (!isObject(created)) throw new Error('unexpected response when commenting');
      return `commented #${n}`;
    }
    case 'issue-close': {
      const issue = await d.ghJson(`${base}/issues/${n}`);
      if (!isObject(issue)) throw new Error('unexpected issue shape');
      if (issue.pull_request !== undefined) throw new Error(`refused: #${n} is a pull request; use pr-close`);
      // Closing would hide autopilot-stop / on-hold from enqueue.mjs and run-lock.mjs (open issues only).
      if (issue.title === STATUS_TITLE) throw new Error(`refused: #${n} is the Autopilot status issue`);
      if (!Array.isArray(issue.labels)) throw new Error('unexpected type for labels');
      const labels = issue.labels.map((/** @type {any} */ l) => (typeof l === 'string' ? l : isObject(l) && typeof l.name === 'string' ? l.name : ''));
      if (labels.some((l) => FOUNDER_LABELS.some((f) => same(l, f)))) throw new Error(`refused: #${n} carries a founder control label (on-hold or autopilot-stop)`);
      await d.ghSend('PATCH', `${base}/issues/${n}`, { state: 'closed' });
      return `closed #${n}`;
    }
    case 'pr-create': {
      let head;
      try {
        head = d.branch();
      } catch {
        throw new Error('cannot read the current branch');
      }
      if (!CLAUDE_BRANCH.test(head)) throw new Error('refused: the current branch is no claude/… branch');
      if (head.startsWith(SYNC_PREFIX)) throw new Error('refused: claude/harness-sync-… branches belong to sync.mjs');
      const info = await d.ghJson(base);
      if (!isObject(info) || typeof info.default_branch !== 'string' || info.default_branch === '') throw new Error('unexpected repository shape');
      const created = await d.ghSend('POST', `${base}/pulls`, { title, body, head, base: info.default_branch });
      return `created #${numberOf(created, 'pull request')}`;
    }
    case 'pr-close': {
      await ownPullHead(base, repo, /** @type {number} */ (n), d);
      await d.ghSend('PATCH', `${base}/pulls/${n}`, { state: 'closed' });
      return `closed #${n}`;
    }
    case 'pr-update-branch': {
      const sha = await ownPullHead(base, repo, /** @type {number} */ (n), d);
      await d.ghSend('PUT', `${base}/pulls/${n}/update-branch`, { expected_head_sha: sha });
      return `updated #${n}`;
    }
    case 'dependabot-rebase':
      await requestDependabotRebase(base, repo, /** @type {number} */ (n), d);
      return `rebase requested #${n}`;
    case 'milestone-create': {
      const all = await fetchAll(`${base}/milestones?state=all`, { ghJson: d.ghJson });
      if (all.some((m) => !isObject(m) || m.title === title)) throw new Error('refused: a milestone with that title exists');
      return `created milestone ${numberOf(await d.ghSend('POST', `${base}/milestones`, { title }), 'milestone')}`;
    }
    case 'milestone-close':
      await d.ghSend('PATCH', `${base}/milestones/${n}`, { state: 'closed' });
      return `closed milestone ${n}`;
    default:
      throw new Error('unknown kind');
  }
}

/**
 * @param {string[]} argv
 * @param {Partial<Deps>} [deps]
 * @returns {Promise<{code: number, stdout: string, stderr: string}>}
 */
export async function main(argv, deps = {}) {
  const [kind, ...rest] = argv;
  const parsed = kind !== undefined && Object.hasOwn(KINDS, kind) ? parseArgs(kind, rest) : null;
  if (!parsed) return { code: 2, stdout: '', stderr: `${USAGE}\n` };
  /** @type {Deps} */
  const d = {
    ghJson: deps.ghJson ?? ghJson,
    ghSend: deps.ghSend ?? ghSend,
    remote: deps.remote ?? originRepo,
    branch: deps.branch ?? currentBranch,
    readBody: deps.readBody ?? readBodyFile,
    now: deps.now ?? Date.now,
  };
  const repo = d.remote();
  if (!repo) return { code: 1, stdout: '', stderr: `gh-write ${kind}: cannot determine repo from git remote origin\n` };
  try {
    return { code: 0, stdout: `${await run(kind, parsed.n, parsed.opts, repo, d)}\n`, stderr: '' };
  } catch (err) {
    return { code: 1, stdout: '', stderr: `gh-write ${kind}: ${err instanceof Error ? err.message : String(err)}\n` };
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const r = await main(process.argv.slice(2));
  process.stdout.write(r.stdout);
  process.stderr.write(r.stderr);
  process.exitCode = r.code;
}
