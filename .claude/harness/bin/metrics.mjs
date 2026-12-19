#!/usr/bin/env node
// @ts-check
// Speed figures of the autonomous runs, from GitHub alone (no telemetry, nothing leaves GitHub).
// Run from the project root:
//
//   node .claude/harness/bin/metrics.mjs [--since <YYYY-MM-DD or ISO time>]   (default: 7 days back)
//
// Prints JSON with numbers only, never text from GitHub: run count and length (lock comment to
// report on the Autopilot issue), bot PRs opened, merged or closed, hours from PR open to merge,
// how many later runs a PR needed before it merged, and fix rounds. Only comments by the bot are
// read, and of those only the timestamps and the harness markers.
import { realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { fetchAll, ghJson, originRepo } from './gh-read.mjs';

const BOT = 'nordbrise-agent';
const HOUR = 3600e3;
const LOCK = '<!-- autopilot-lock';
const ALERT = '<!-- autopilot-alert';
const FIX_ROUND = /^<!-- fix-round: (\d+) -->/;
const USAGE = 'usage: metrics.mjs [--since <YYYY-MM-DD or ISO time>]';

/** @param {any} v */
const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);
/** @param {unknown} login */
const isBot = (login) => typeof login === 'string' && login.toLowerCase() === BOT;

/** @param {number[]} xs @param {number} q @returns {number | null} */
export function quantile(xs, q) {
  if (xs.length === 0) return null;
  const s = [...xs].sort((a, b) => a - b);
  return s[Math.min(s.length - 1, Math.floor(q * s.length))];
}
/** @param {number | null} x */
const round1 = (x) => (x === null ? null : Math.round(x * 10) / 10);

/**
 * @typedef {{at: number, kind: 'lock' | 'alert' | 'report'}} RunEvent
 * @typedef {{number: number, created: number, merged: number | null, closed: number | null, fixRounds: number}} Pr
 */

/**
 * @param {{since: number, events: RunEvent[], prs: Pr[]}} data
 */
export function summarize({ since, events, prs }) {
  const ev = events.filter((e) => e.at >= since).sort((a, b) => a.at - b.at);
  const locks = ev.filter((e) => e.kind === 'lock').map((e) => e.at);
  /** @type {number[]} */
  const minutes = [];
  for (const r of ev.filter((e) => e.kind === 'report')) {
    const start = locks.filter((l) => l <= r.at).at(-1);
    if (start !== undefined) minutes.push((r.at - start) / 60e3);
  }
  const mine = prs.filter((p) => p.created >= since);
  const merged = mine.filter((p) => p.merged !== null);
  const hours = merged.map((p) => (/** @type {number} */ (p.merged) - p.created) / HOUR);
  // Later runs a PR waited for: lock comments between opening and merge. 0 = merged in its own run.
  const laterRuns = merged.map((p) => locks.filter((l) => l > p.created && l < /** @type {number} */ (p.merged)).length);
  const sameRun = laterRuns.filter((n) => n === 0).length;
  const fixTotal = mine.reduce((a, p) => a + p.fixRounds, 0);
  return {
    runs: {
      started: locks.length,
      reported: minutes.length,
      guardAlerts: ev.filter((e) => e.kind === 'alert').length,
      minutesMedian: round1(quantile(minutes, 0.5)),
      minutesMax: round1(minutes.length ? Math.max(...minutes) : null),
    },
    prs: {
      opened: mine.length,
      merged: merged.length,
      closedUnmerged: mine.filter((p) => p.merged === null && p.closed !== null).length,
      open: mine.filter((p) => p.closed === null).length,
      hoursToMergeMedian: round1(quantile(hours, 0.5)),
      hoursToMergeP75: round1(quantile(hours, 0.75)),
      mergedInOwnRun: sameRun,
      mergedInOwnRunShare: merged.length ? Math.round((sameRun / merged.length) * 100) / 100 : null,
      laterRunsMedian: quantile(laterRuns, 0.5),
    },
    fixRounds: {
      total: fixTotal,
      perPr: mine.length ? Math.round((fixTotal / mine.length) * 100) / 100 : null,
      prsWithout: mine.filter((p) => p.fixRounds === 0).length,
    },
  };
}

/** @param {string} field @param {unknown} v */
function time(field, v) {
  const t = typeof v === 'string' ? Date.parse(v) : NaN;
  if (Number.isNaN(t)) throw new Error(`invalid ${field}`);
  return t;
}

/** Bot comments of one issue or PR, reduced to time and marker kind. @param {any[]} list */
export function botComments(list) {
  return list.filter((c) => isObject(c) && isObject(c.user) && isBot(c.user.login)).map((c) => {
    const body = typeof c.body === 'string' ? c.body : '';
    return { at: time('comment created_at', c.created_at), body };
  });
}

/** @param {string} value @returns {number | null} */
export function parseSince(value) {
  if (!/^\d{4}-\d{2}-\d{2}(T[\d:.]+Z?)?$/.test(value)) return null;
  const t = Date.parse(value.length === 10 ? `${value}T00:00:00Z` : value);
  return Number.isNaN(t) ? null : t;
}

/**
 * @param {string[]} argv
 * @param {{ghJson?: (e: string) => any, remote?: () => string | null, now?: () => number}} [deps]
 */
export async function main(argv, deps = {}) {
  const read = deps.ghJson ?? ghJson;
  let since = (deps.now ?? Date.now)() - 7 * 24 * HOUR;
  if (argv.length === 2 && argv[0] === '--since') {
    const s = parseSince(argv[1]);
    if (s === null) return { code: 2, stdout: '', stderr: `${USAGE}\n` };
    since = s;
  } else if (argv.length !== 0) {
    return { code: 2, stdout: '', stderr: `${USAGE}\n` };
  }
  const repo = (deps.remote ?? originRepo)();
  if (!repo) return { code: 1, stdout: '', stderr: 'metrics: cannot determine repo from git remote origin\n' };
  const base = `repos/${repo}`;
  try {
    const issues = await fetchAll(`${base}/issues?state=open&creator=${BOT}`, { ghJson: read });
    const status = issues.filter((i) => isObject(i) && i.title === 'Autopilot' && i.pull_request === undefined && isObject(i.user) && isBot(i.user.login))
      .sort((a, b) => a.number - b.number)[0];
    /** @type {RunEvent[]} */
    const events = [];
    if (status) {
      const sinceIso = new Date(since).toISOString();
      for (const c of botComments(await fetchAll(`${base}/issues/${status.number}/comments?since=${sinceIso}`, { ghJson: read }))) {
        if (c.body.startsWith(LOCK)) events.push({ at: c.at, kind: 'lock' });
        else if (c.body.startsWith(ALERT)) events.push({ at: c.at, kind: 'alert' });
        else if (c.body.startsWith('## ')) events.push({ at: c.at, kind: 'report' });
      }
    }
    /** @type {Pr[]} */
    const prs = [];
    for (const p of await fetchAll(`${base}/pulls?state=all&sort=created&direction=desc`, { ghJson: read })) {
      if (!isObject(p) || !isObject(p.user) || !isBot(p.user.login) || !isObject(p.head) || typeof p.head.ref !== 'string') continue;
      const ref = p.head.ref;
      if (!ref.startsWith('claude/') || ref.startsWith('claude/harness-sync')) continue;
      const created = time('pull created_at', p.created_at);
      if (created < since) continue;
      if (!Number.isInteger(p.number)) throw new Error('unexpected pull number');
      let fixRounds = 0;
      for (const c of botComments(await fetchAll(`${base}/issues/${p.number}/comments`, { ghJson: read }))) {
        const m = FIX_ROUND.exec(c.body);
        if (m) fixRounds = Math.max(fixRounds, Number(m[1]));
      }
      prs.push({
        number: p.number,
        created,
        merged: p.merged_at ? time('merged_at', p.merged_at) : null,
        closed: p.closed_at ? time('closed_at', p.closed_at) : null,
        fixRounds,
      });
    }
    const out = { repo, since: new Date(since).toISOString(), ...summarize({ since, events, prs }) };
    return { code: 0, stdout: `${JSON.stringify(out, null, 2)}\n`, stderr: '' };
  } catch (err) {
    return { code: 1, stdout: '', stderr: `metrics: ${err instanceof Error ? err.message : String(err)}\n` };
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const r = await main(process.argv.slice(2));
  process.stdout.write(r.stdout);
  process.stderr.write(r.stderr);
  process.exitCode = r.code;
}
