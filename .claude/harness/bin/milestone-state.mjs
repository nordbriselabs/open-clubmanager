#!/usr/bin/env node
// @ts-check
// Deadline logic for a milestone proposal. Run from the project root:
//   milestone-state.mjs <issue-number>  prints one of none|remind|start|revise|hold|close (exit 0)
//   close: the started marker exists but the proposal is still open (a start that did not finish)
//   exit 1: read failed or the issue is not an open-or-closed bot milestone proposal (empty stdout)
//   exit 2: usage error, invalid HARNESS_PROPOSAL_DAYS (remind,start in days), or that variable set
//           in any repo but the sandbox
// Reads only through the gh-read helpers and their author filter. Writes nothing.
// Founder input counts only from the founder and only after revisedAt ?? proposedAt: comments, +1
// on the issue, and +1 on the newest revision comment. Bot text is only used for its markers:
//   `<!-- revised-at: … -->` (revisedAt = created_at of the newest one, never the text inside),
//   `<!-- milestone: reminded -->` (counts only after revisedAt ?? proposedAt),
//   `<!-- milestone: started -->`.
import { realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { fetchAll, filterItems, ghJson, originRepo } from './gh-read.mjs';

const BOT = 'nordbrise-agent';
const FOUNDER = 'Waschndolos';
const DAY_MS = 24 * 60 * 60 * 1000;
const DEFAULT_DAYS = Object.freeze({ remind: 5, start: 7 });
const REVISED = '<!-- revised-at: ';
const REMINDED = '<!-- milestone: reminded -->';
const STARTED = '<!-- milestone: started -->';
const APPROVALS = new Set(['ok', 'passt', 'ja', '👍']);
const SANDBOX = 'nordbriselabs/harness-sandbox';
const USAGE = 'usage: milestone-state.mjs <issue-number>   (HARNESS_PROPOSAL_DAYS=remind,start optional)';

/** @param {string} a @param {string} b */
const same = (a, b) => a.toLowerCase() === b.toLowerCase();
/** @param {any} v */
const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);

/** @param {string} field @param {unknown} iso @returns {number} */
function ms(field, iso) {
  const t = typeof iso === 'string' && iso !== '' ? Date.parse(iso) : NaN;
  if (Number.isNaN(t)) throw new Error(`invalid ${field}`);
  return t;
}

/**
 * A comment that consists only of ok, passt, ja or 👍 (case, punctuation, whitespace and emoji
 * modifiers ignored).
 * @param {string} body
 */
export function isApproval(body) {
  const word = body.toLowerCase().replace(/[\p{P}\p{S}\s\u{FE0F}\u{1F3FB}-\u{1F3FF}]/gu, (c) => (c === '👍' ? c : ''));
  return APPROVALS.has(word);
}

/**
 * @param {{proposedAt: string, revisedAt: string | null, now: string, labels: string[],
 *   founderComments: {createdAt: string, body: string}[], founderReactions: {content: string, createdAt: string}[],
 *   reminded: boolean, started: boolean, days?: {remind: number, start: number}}} p
 * @returns {'none' | 'remind' | 'start' | 'revise' | 'hold'}
 */
export function nextAction(p) {
  const days = p.days ?? DEFAULT_DAYS;
  const nowMs = ms('now', p.now);
  const baseMs = p.revisedAt === null ? ms('proposedAt', p.proposedAt) : ms('revisedAt', p.revisedAt);
  ms('proposedAt', p.proposedAt); // validation only: a broken proposedAt throws even when revisedAt is set
  const comments = p.founderComments
    .map((c) => ({ at: ms('comment createdAt', c.createdAt), body: c.body }))
    .filter((c) => c.at > baseMs)
    .sort((a, b) => a.at - b.at);
  // Consent is fresh only: a +1 from before the latest proposal state does not approve the revision.
  const freshPlus = p.founderReactions
    .filter((r) => ms('reaction createdAt', r.createdAt) > baseMs)
    .some((r) => r.content === '+1');
  if (p.started) return 'none';
  if (p.labels.some((l) => same(l, 'on-hold'))) return 'hold';
  // The founder's newest word since the last proposal state decides; a correction beats an older 👍.
  const newest = comments.at(-1);
  if (newest) return isApproval(newest.body) ? 'start' : 'revise';
  if (freshPlus) return 'start';
  const elapsed = nowMs - baseMs;
  if (elapsed >= days.start * DAY_MS) return 'start';
  if (elapsed >= days.remind * DAY_MS && !p.reminded) return 'remind';
  return 'none';
}

/**
 * @param {string | undefined} value HARNESS_PROPOSAL_DAYS
 * @returns {{remind: number, start: number} | null} null if invalid
 */
export function parseDays(value) {
  if (value === undefined) return { ...DEFAULT_DAYS };
  const m = /^(\d+(?:\.\d+)?),(\d+(?:\.\d+)?)$/.exec(value);
  if (!m) return null;
  const remind = Number(m[1]);
  const start = Number(m[2]);
  if (!(remind > 0) || !(start > remind) || !Number.isFinite(start)) return null;
  return { remind, start };
}

/** @param {any} c @returns {{id: number, login: string, body: string, at: string}} */
function commentFields(c) {
  if (!isObject(c) || typeof c.user?.login !== 'string' || typeof c.created_at !== 'string') throw new Error('unexpected comment entry');
  if ((c.body !== null && typeof c.body !== 'string') || !Number.isInteger(c.id)) throw new Error('unexpected comment entry');
  return { id: c.id, login: c.user.login, body: c.body ?? '', at: c.created_at };
}

/** @param {any} r @returns {{login: string, content: string, createdAt: string}} */
function reactionFields(r) {
  if (!isObject(r) || typeof r.user?.login !== 'string' || typeof r.content !== 'string' || typeof r.created_at !== 'string') {
    throw new Error('unexpected reaction entry');
  }
  return { login: r.user.login, content: r.content, createdAt: r.created_at };
}

/**
 * @param {string} base @param {number} n @param {(e: string) => any} read @param {string} now
 * @param {{remind: number, start: number}} days
 */
async function actionFor(base, n, read, now, days) {
  const raw = await read(`${base}/issues/${n}`);
  if (!isObject(raw)) throw new Error('unexpected issue response');
  const issue = filterItems([raw], 'issue')[0];
  if (!issue || !same(issue.user.login, BOT)) throw new Error(`issue #${n} is not a proposal by ${BOT}`);
  if (!issue.labels?.some((/** @type {string} */ l) => same(l, 'milestone-proposal'))) throw new Error(`issue #${n} has no milestone-proposal label`);
  if (typeof issue.created_at !== 'string' || typeof issue.state !== 'string') throw new Error('unexpected issue response');

  const comments = filterItems(await fetchAll(`${base}/issues/${n}/comments`, { ghJson: read }), 'comments').map(commentFields);
  const reactions = filterItems(await fetchAll(`${base}/issues/${n}/reactions`, { ghJson: read }), 'reactions').map(reactionFields);

  const bot = comments.filter((c) => same(c.login, BOT));
  /** @type {{id: number, login: string, body: string, at: string} | null} */
  let revision = null;
  for (const c of bot) {
    if (!c.body.startsWith(REVISED)) continue;
    const t = ms('comment', c.at);
    if (revision === null || t > ms('comment', revision.at) || (t === ms('comment', revision.at) && c.id > revision.id)) revision = c;
  }
  if (revision) {
    // The founder may approve the revision by reacting on the revision comment itself (gh-read comment-reactions).
    const onRevision = await fetchAll(`${base}/issues/comments/${revision.id}/reactions`, { ghJson: read });
    reactions.push(...filterItems(onRevision, 'comment-reactions').map(reactionFields));
  }
  const started = bot.some((c) => c.body.startsWith(STARTED));
  if (issue.state !== 'open') return 'none';
  if (started) return 'close';

  const revisedAt = revision?.at ?? null;
  const baseMs = ms('proposal time', revisedAt ?? issue.created_at);
  return nextAction({
    proposedAt: issue.created_at,
    revisedAt,
    now,
    labels: issue.labels,
    founderComments: comments.filter((c) => same(c.login, FOUNDER)).map((c) => ({ createdAt: c.at, body: c.body })),
    founderReactions: reactions.filter((r) => same(r.login, FOUNDER)).map(({ content, createdAt }) => ({ content, createdAt })),
    reminded: bot.some((c) => c.body.startsWith(REMINDED) && ms('comment', c.at) > baseMs),
    started,
    days,
  });
}

/**
 * @param {string[]} argv
 * @param {{ghJson?: (e: string) => any, remote?: () => string|null, env?: Record<string, string|undefined>,
 *   now?: () => string}} [deps]
 * @returns {Promise<{code: number, stdout: string, stderr: string}>}
 */
export async function main(argv, deps = {}) {
  const env = deps.env ?? process.env;
  if (argv.length !== 1 || !/^[1-9]\d*$/.test(argv[0])) return { code: 2, stdout: '', stderr: `${USAGE}\n` };
  const repo = (deps.remote ?? originRepo)();
  if (!repo) return { code: 1, stdout: '', stderr: 'milestone-state: cannot determine repo from git remote origin\n' };
  if (env.HARNESS_PROPOSAL_DAYS !== undefined && !same(repo, SANDBOX)) {
    return { code: 2, stdout: '', stderr: 'milestone-state: HARNESS_PROPOSAL_DAYS is only allowed in the sandbox\n' };
  }
  const days = parseDays(env.HARNESS_PROPOSAL_DAYS);
  if (!days) return { code: 2, stdout: '', stderr: `milestone-state: invalid HARNESS_PROPOSAL_DAYS (expected remind,start with 0 < remind < start)\n` };
  try {
    const now = (deps.now ?? (() => new Date().toISOString()))();
    const action = await actionFor(`repos/${repo}`, Number(argv[0]), deps.ghJson ?? ghJson, now, days);
    return { code: 0, stdout: `${action}\n`, stderr: '' };
  } catch (err) {
    // Messages are built here or in gh-read and never contain response content.
    return { code: 1, stdout: '', stderr: `milestone-state: ${err instanceof Error ? err.message : String(err)}\n` };
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const r = await main(process.argv.slice(2));
  process.stdout.write(r.stdout);
  process.stderr.write(r.stderr);
  process.exitCode = r.code;
}
