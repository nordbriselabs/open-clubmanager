#!/usr/bin/env node
// @ts-check
/**
 * CI job `guardrails`: checks the diff of a branch against its base so an autonomous team cannot
 * quietly lower the bar (CLAUDE.md → "Guardrails").
 *
 *   node scripts/guard/check-diff.mjs <base ref>      e.g. origin/main
 *
 * Fails when the diff
 * - changes, renames or deletes a goose migration that exists on the base,
 * - adds a skipped or focused test, `eslint-disable`, `@ts-ignore`, `@ts-nocheck` or
 *   `@ts-expect-error`,
 * - deletes a test file while the code it tests still exists,
 * - adds a secret or key file.
 */
import { execFileSync } from 'node:child_process';
import { existsSync } from 'node:fs';

const MIGRATIONS = 'server/internal/db/migrations/';
const TEST_FILE = /(_test\.go|\.test\.[cm]?[jt]sx?|\.spec\.[cm]?[jt]sx?)$/;
const SECRET_FILE = /(^|\/)(\.env(\.[^/]*)?|id_rsa[^/]*|id_ed25519[^/]*|[^/]*\.(pem|key|p8|p12|pfx|keystore|jks))$/;
const ALLOWED_SECRET_LOOKALIKES = /(^|\/)\.env\.example$/;
const ADDED_LINE_RULES = [
  { pattern: /\bt\.Skip(Now|f)?\(/, files: /_test\.go$/, what: 'a skipped Go test (t.Skip)' },
  { pattern: /\b(it|test|describe)\.(skip|only)\(|\b(xit|xdescribe|fit|fdescribe)\(/, files: /\.[cm]?[jt]sx?$/, what: 'a skipped or focused test' },
  { pattern: /eslint-disable/, files: /\.[cm]?[jt]sx?$/, what: 'eslint-disable' },
  { pattern: /@ts-(ignore|nocheck|expect-error)/, files: /\.[cm]?[jt]sx?$/, what: '@ts-ignore / @ts-nocheck / @ts-expect-error' },
];

/** @param {string[]} args */
const git = (args) => execFileSync('git', args, { encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });

/**
 * @param {{ status: string, path: string, oldPath?: string }[]} changes
 * @param {{ file: string, line: string }[]} addedLines
 * @param {(file: string) => boolean} exists
 * @returns {string[]} problems
 */
export function findProblems(changes, addedLines, exists) {
  /** @type {string[]} */
  const problems = [];
  for (const c of changes) {
    const kind = c.status[0];
    const touchedOld = kind === 'R' || kind === 'D' || kind === 'M' ? (c.oldPath ?? c.path) : null;
    if (touchedOld?.startsWith(MIGRATIONS)) {
      problems.push(`${touchedOld}: a migration on the base branch is never changed, renamed or deleted – add a new one.`);
    }
    if ((kind === 'A' || kind === 'R' || kind === 'C') && SECRET_FILE.test(c.path) && !ALLOWED_SECRET_LOOKALIKES.test(c.path)) {
      problems.push(`${c.path}: secret or key files are never committed.`);
    }
    if ((kind === 'D' || kind === 'R') && TEST_FILE.test(c.oldPath ?? c.path)) {
      const testFile = c.oldPath ?? c.path;
      const source = testFile.replace(/_test\.go$/, '.go').replace(/\.(test|spec)(\.[cm]?[jt]sx?)$/, '$2');
      if (source !== testFile && exists(source)) {
        problems.push(`${testFile}: deleted while ${source} still exists – tests are not deleted to get green.`);
      }
    }
  }
  for (const { file, line } of addedLines) {
    // The guard scripts name these patterns themselves; they are founder paths anyway.
    if (file.startsWith('scripts/guard/') || file.startsWith('.claude/hooks/')) continue;
    for (const rule of ADDED_LINE_RULES) {
      if (rule.files.test(file) && rule.pattern.test(line)) {
        problems.push(`${file}: adds ${rule.what}: ${line.trim().slice(0, 120)}`);
      }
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
  const problems = findProblems(changes, addedLines, existsSync);
  if (problems.length > 0) {
    console.error(`guardrails: ${problems.length} problem(s) against ${base}:\n- ${problems.join('\n- ')}`);
    process.exit(1);
  }
  console.log(`guardrails: ok (${changes.length} changed files against ${base})`);
}
