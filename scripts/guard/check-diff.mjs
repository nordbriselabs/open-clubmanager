#!/usr/bin/env node
// @ts-check
/**
 * Project check (CI job `project-rules`): the rules of this repository that the shared harness
 * guardrails (nordbriselabs/harness → guardrails.yml) do not cover.
 *
 *   node scripts/guard/check-diff.mjs <base ref or sha>      e.g. origin/main
 *
 * Fails when the diff
 * - adds a secret or key file by name (.env, *.pem, *.key, *.p12, keystores, SSH keys); the app
 *   handles device and club keys, and a key file in the public repo cannot be taken back,
 * - adds a focused test (only, fit, fdescribe), which silently skips every other test,
 * - adds a TypeScript expect-error suppression.
 *
 * The harness already checks migrations, skipped and deleted tests, lint and type suppressions and
 * secrets inside file contents.
 */
import { execFileSync } from 'node:child_process';

const SECRET_FILE = /(^|\/)(\.env(\.[^/]*)?|id_rsa[^/]*|id_ed25519[^/]*|[^/]*\.(pem|key|p8|p12|pfx|keystore|jks))$/;
const ALLOWED_SECRET_LOOKALIKES = /(^|\/)\.env\.example$/;
const JS_FILE = /\.[cm]?[jt]sx?$/;
const ADDED_LINE_RULES = [
  { pattern: /\b(it|test|describe)\.only\(|\b(fit|fdescribe)\(/, what: 'a focused test' },
  { pattern: /@ts-expect-error/, what: 'a TypeScript expect-error suppression' },
];

/** @param {string[]} args */
const git = (args) => execFileSync('git', ['-c', 'core.quotepath=false', ...args], { encoding: 'utf8', maxBuffer: 256 * 1024 * 1024 });

/**
 * @param {{ status: string, path: string, oldPath?: string }[]} changes
 * @param {{ file: string, line: string }[]} addedLines
 * @returns {string[]} problems
 */
export function findProblems(changes, addedLines) {
  /** @type {string[]} */
  const problems = [];
  for (const c of changes) {
    const kind = c.status[0];
    if ((kind === 'A' || kind === 'R' || kind === 'C') && SECRET_FILE.test(c.path) && !ALLOWED_SECRET_LOOKALIKES.test(c.path)) {
      problems.push(`${c.path}: secret or key files are never committed.`);
    }
  }
  for (const { file, line } of addedLines) {
    // This check names the patterns itself.
    if (file.startsWith('scripts/guard/') || !JS_FILE.test(file)) continue;
    for (const rule of ADDED_LINE_RULES) {
      if (rule.pattern.test(line)) problems.push(`${file}: adds ${rule.what}.`);
    }
  }
  return problems;
}

/** @param {string} nameStatus */
export function parseNameStatus(nameStatus) {
  return nameStatus
    .split('\n')
    .filter(Boolean)
    .map((row) => {
      const [status, a, b] = row.split('\t');
      return b === undefined ? { status, path: a } : { status, oldPath: a, path: b };
    });
}

/** @param {string} diff */
export function parseAddedLines(diff) {
  /** @type {{ file: string, line: string }[]} */
  const lines = [];
  let file = '';
  for (const row of diff.split('\n')) {
    if (row.startsWith('+++ ')) file = row.slice(4).replace(/^b\//, '');
    else if (row.startsWith('+') && !row.startsWith('+++')) lines.push({ file, line: row.slice(1) });
  }
  return lines;
}

const isMain = process.argv[1] && import.meta.url === new URL(`file://${process.argv[1]}`).href;
if (isMain) {
  const base = process.argv[2] ?? 'origin/main';
  const range = `${base}...HEAD`;
  const changes = parseNameStatus(git(['diff', '--name-status', '-M', range]));
  const addedLines = parseAddedLines(git(['diff', '-U0', '--no-color', '-M', range]));
  const problems = findProblems(changes, addedLines);
  if (problems.length > 0) {
    console.error(`project-rules: ${problems.length} problem(s) against ${base}:\n- ${problems.join('\n- ')}`);
    process.exit(1);
  }
  console.log(`project-rules: ok (${changes.length} changed files against ${base})`);
}
