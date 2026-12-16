#!/usr/bin/env node
// @ts-check
// The only way agents get a reviewed PR merged: check the merge gate on live GitHub data,
// then put the PR into the merge queue (ccr/auto_merge, so that CI runs for merge_group).
import { execFileSync } from 'node:child_process';
import { realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { isRulePath } from '../hooks/rule-paths.mjs';
import { fetchAll, ghJson, originRepo } from './gh-read.mjs';

const BOT = 'nordbrise-agent';
const DEPENDABOT = 'dependabot[bot]';
const STATUS_ISSUE_TITLE = 'Autopilot';
/** GitHub lists at most this many files for a PR; a list this long may be truncated. */
const FILES_CAP = 3000;

const USAGE = 'usage: enqueue.mjs <pr-number> <reviewed-head-sha>';

/**
 * @typedef {{author: string, headRef: string, headSha: string, reviewedSha: string,
 *   labels: string[], files: string[], stopIssueLabels: string[],
 *   repo: string, headRepo: string | null, baseRef: string, defaultBranch: string}} GateInput
 */

/** @param {string[]} labels @param {string} name */
const hasLabel = (labels, name) => labels.some((l) => l.toLowerCase() === name);

/**
 * Returns the first failing reason, in this order: author/branch, head repository, base branch,
 * reviewed SHA, on-hold, rule files, autopilot-stop. Label names match case-insensitively.
 * @param {GateInput} pr
 * @returns {{merge: true} | {merge: false, reason: string}}
 */
export function mergeGate(pr) {
  const botPr = pr.author === BOT && pr.headRef.startsWith('claude/');
  const dependabotPr = pr.author === DEPENDABOT && pr.headRef.startsWith('dependabot/');
  if (!botPr && !dependabotPr) return { merge: false, reason: 'author or branch is not allowed to merge' };
  if (pr.headRepo === null || pr.headRepo.toLowerCase() !== pr.repo.toLowerCase()) return { merge: false, reason: 'head is not in this repository' };
  if (pr.baseRef !== pr.defaultBranch) return { merge: false, reason: 'base is not the default branch' };
  if (!pr.reviewedSha || pr.headSha !== pr.reviewedSha) return { merge: false, reason: 'head SHA differs from the reviewed SHA' };
  if (hasLabel(pr.labels, 'on-hold')) return { merge: false, reason: 'PR is on-hold' };
  if (pr.files.some(isRulePath)) return { merge: false, reason: 'founder merges rule files' };
  if (hasLabel(pr.stopIssueLabels, 'autopilot-stop')) return { merge: false, reason: 'autopilot-stop is set' };
  return { merge: true };
}

/** @param {any} v */
const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);

/**
 * Validates the parts of a pull request response that the gate and the final head check use.
 * @param {any} pr
 */
function checkedPull(pr) {
  if (!isObject(pr) || !isObject(pr.user) || typeof pr.user.login !== 'string' || !isObject(pr.head)
    || typeof pr.head.ref !== 'string' || typeof pr.head.sha !== 'string' || typeof pr.state !== 'string'
    || !isObject(pr.base) || typeof pr.base.ref !== 'string') {
    throw new Error('unexpected pull request shape');
  }
  const headRepo = pr.head.repo;
  if (headRepo !== null && (!isObject(headRepo) || typeof headRepo.full_name !== 'string')) throw new Error('unexpected pull request shape');
  return { pr, headRepo: headRepo === null ? null : /** @type {string} */ (headRepo.full_name) };
}

/** @param {any} labels @returns {string[]} */
function labelNames(labels) {
  if (!Array.isArray(labels)) throw new Error('unexpected type for labels');
  return labels.map((l) => {
    if (isObject(l) && typeof l.name === 'string') return l.name;
    throw new Error('unexpected type for label name');
  });
}

/** @param {string} endpoint */
function ghPut(endpoint) {
  try {
    execFileSync('gh', ['api', '-X', 'PUT', endpoint, '-f', 'merge_method=squash'], { stdio: ['ignore', 'ignore', 'ignore'] });
  } catch (err) {
    const status = /** @type {any} */ (err)?.status;
    throw new Error(`gh api PUT ${endpoint} failed (exit ${typeof status === 'number' ? status : 'unknown'})`);
  }
}

/**
 * Loads everything the gate needs live. Any failure or unexpected shape throws.
 * @param {string} base `repos/o/r` @param {number} n @param {string} reviewedSha
 * @param {(e: string) => any} read
 * @returns {Promise<{input: GateInput, open: boolean}>}
 */
async function load(base, n, reviewedSha, read) {
  const { pr, headRepo } = checkedPull(await read(`${base}/pulls/${n}`));
  const repoInfo = await read(base);
  if (!isObject(repoInfo) || typeof repoInfo.default_branch !== 'string' || repoInfo.default_branch === '') throw new Error('unexpected repository shape');
  const labels = labelNames(pr.labels);

  const rawFiles = await fetchAll(`${base}/pulls/${n}/files`, { ghJson: read });
  if (rawFiles.length >= FILES_CAP) throw new Error(`diff may be incomplete (${rawFiles.length} files)`);
  /** @type {string[]} */
  const files = [];
  for (const f of rawFiles) {
    if (!isObject(f) || typeof f.filename !== 'string') throw new Error('unexpected file entry');
    files.push(f.filename);
    if (f.previous_filename !== undefined) {
      if (typeof f.previous_filename !== 'string') throw new Error('unexpected file entry');
      files.push(f.previous_filename);
    }
  }

  const issues = await fetchAll(`${base}/issues?state=open`, { ghJson: read });
  /** @type {string[]} */
  const stopIssueLabels = [];
  for (const issue of issues) {
    if (!isObject(issue)) throw new Error('unexpected issue entry');
    if (issue.pull_request === undefined && issue.title === STATUS_ISSUE_TITLE) stopIssueLabels.push(...labelNames(issue.labels));
  }
  return {
    open: pr.state === 'open',
    input: {
      author: pr.user.login, headRef: pr.head.ref, headSha: pr.head.sha, reviewedSha, labels, files, stopIssueLabels,
      repo: base.slice('repos/'.length), headRepo, baseRef: pr.base.ref, defaultBranch: repoInfo.default_branch,
    },
  };
}

/**
 * @param {string[]} argv
 * @param {{ghJson?: (e: string) => any, ghPut?: (e: string) => any, remote?: () => string|null}} [deps]
 * @returns {Promise<{code: number, stdout: string, stderr: string}>}
 */
export async function main(argv, deps = {}) {
  const [num, sha, ...extra] = argv;
  if (extra.length || !/^[1-9]\d*$/.test(num ?? '') || !/^[0-9a-f]{40}$/.test(sha ?? '')) {
    return { code: 2, stdout: '', stderr: `${USAGE}\n` };
  }
  const n = Number(num);
  const repo = (deps.remote ?? originRepo)();
  if (!repo) return { code: 1, stdout: '', stderr: 'enqueue: cannot determine repo from git remote origin\n' };
  const base = `repos/${repo}`;
  try {
    const { input, open } = await load(base, n, sha, deps.ghJson ?? ghJson);
    if (!open) return { code: 1, stdout: '', stderr: 'enqueue: PR is not open\n' };
    const verdict = mergeGate(input);
    if (!verdict.merge) return { code: 1, stdout: '', stderr: `enqueue: refused: ${verdict.reason}\n` };
    // The head may have moved while the gate ran: look once more right before queuing.
    const latest = checkedPull(await (deps.ghJson ?? ghJson)(`${base}/pulls/${n}`)).pr;
    if (latest.head.sha !== sha) return { code: 1, stdout: '', stderr: 'enqueue: refused: head SHA changed before queuing\n' };
    await (deps.ghPut ?? ghPut)(`${base}/pulls/${n}/ccr/auto_merge`);
    return { code: 0, stdout: `enqueue: PR #${n} is in the merge queue\n`, stderr: '' };
  } catch (err) {
    return { code: 1, stdout: '', stderr: `enqueue: ${err instanceof Error ? err.message : String(err)}\n` };
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const r = await main(process.argv.slice(2));
  process.stdout.write(r.stdout);
  process.stderr.write(r.stderr);
  process.exitCode = r.code;
}
