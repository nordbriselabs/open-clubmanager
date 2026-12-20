#!/usr/bin/env node
/**
 * Diff checks behind the reusable `guardrails` workflow. Run from the project checkout:
 *
 *   BASE_SHA=<sha> [MIGRATIONS_PATH=<dir>] [MIGRATIONS_MUTABLE=<file>,…] node <harness>/scripts/check-diff.mjs
 *
 * Violations name the file and the rule only. Matched text is never printed, so a leaked
 * secret does not end up in the CI log.
 */
import { execFileSync } from 'node:child_process';
import { appendFileSync, existsSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { isRulePath } from '../hooks/rule-paths.mjs';
import { checkProjectClaudeMd } from './check-size.mjs';

const JS_FILE = /\.[cm]?[jt]sx?$/;
const GO_TEST_FILE = /_test\.go$/;
const TEST_FILE = /(\.test\.[^/]+|_test\.go)$/;
const JS_TEST_FILE = /\.(test|spec)\.[cm]?[jt]sx?$/;

// Secret patterns apply to every file. `sk-` needs 20+ key characters and must not be glued
// to a word or hyphen before it, so "task-management-..." or "disk-usage-..." do not match.
const SECRET_PATTERNS = [
  /-----BEGIN [A-Z ]*PRIVATE KEY-----/,
  /ghp_[A-Za-z0-9]{20,}/,
  /github_pat_[A-Za-z0-9_]{20,}/,
  /(?<![\w-])sk-[A-Za-z0-9_-]{20,}/,
];

const ADDED_LINE_RULES = [
  { files: GO_TEST_FILE, pattern: /\bt\.Skip(Now|f)?\(/, rule: 'skipped Go test (t.Skip)' },
  { files: JS_FILE, pattern: /\.skip\(|\bx(it|describe|test)\(/, rule: 'skipped test (.skip / xit)' },
  { files: JS_FILE, pattern: /eslint-disable/, rule: 'eslint-disable' },
  { files: JS_FILE, pattern: /@ts-(ignore|nocheck|expect-error)/, rule: '@ts-ignore / @ts-nocheck / @ts-expect-error' },
  { files: JS_TEST_FILE, pattern: /\.only\(|(?<![\w.$])f(it|describe|test)\(/, rule: 'focused test (.only / fit / fdescribe)' },
];

/**
 * Parses `git diff --name-status -z` output: NUL-separated, never quoted. Rename and copy
 * rows carry two paths.
 * @param {string} text @returns {{status: string, path: string, oldPath?: string}[]}
 */
export function parseNameStatus(text) {
  const parts = text.split('\0');
  if (parts.at(-1) === '') parts.pop();
  const changes = [];
  for (let i = 0; i < parts.length; ) {
    const status = parts[i++];
    if (!/^[A-Z]/.test(status)) throw new Error('guardrails: unparsable name-status output');
    if (status[0] === 'R' || status[0] === 'C') {
      const oldPath = parts[i++];
      const path = parts[i++];
      if (oldPath === undefined || path === undefined) throw new Error('guardrails: truncated name-status output');
      changes.push({ status, oldPath, path });
    } else {
      const path = parts[i++];
      if (path === undefined) throw new Error('guardrails: truncated name-status output');
      changes.push({ status, path });
    }
  }
  return changes;
}

/** Decodes a C-style quoted git path (`"b/a\\tb"`, octal escapes are UTF-8 bytes). */
function unquoteGitPath(quoted) {
  const bytes = [];
  const body = quoted.slice(1, -1);
  const simple = { n: 10, t: 9, r: 13, a: 7, b: 8, f: 12, v: 11, '"': 34, '\\': 92 };
  for (let i = 0; i < body.length; i++) {
    const ch = body[i];
    if (ch !== '\\') {
      bytes.push(...Buffer.from(ch));
      continue;
    }
    const next = body[++i];
    if (/[0-7]/.test(next)) {
      bytes.push(parseInt(body.slice(i, i + 3), 8));
      i += 2;
    } else if (next in simple) {
      bytes.push(simple[next]);
    } else {
      throw new Error('guardrails: unparsable quoted path in diff header');
    }
  }
  return Buffer.from(bytes).toString('utf8');
}

/** File name of a `+++ ` header: strips the trailing tab git adds after names with spaces. */
function headerFile(rest) {
  const name = rest.replace(/\t$/, ''); // a literal tab inside a name would be quoted
  if (name === '/dev/null') return '';
  const path = name.startsWith('"') ? unquoteGitPath(name) : name;
  if (!path.startsWith('b/')) throw new Error('guardrails: unparsable +++ header in diff');
  return path.slice(2);
}

/** Added lines of a unified diff, only from hunks (never from `+++` headers). Fails closed. */
export function parseAddedLines(diff) {
  const lines = [];
  let file = '';
  let inHunk = false;
  for (const row of diff.split('\n')) {
    if (row.startsWith('diff --git ')) {
      file = '';
      inHunk = false;
    } else if (!inHunk && row.startsWith('Binary files ')) {
      throw new Error('guardrails: diff contains a binary file marker, added lines are hidden');
    } else if (!inHunk && row.startsWith('+++ ')) {
      file = headerFile(row.slice(4));
    } else if (row.startsWith('@@')) {
      inHunk = true;
    } else if (inHunk && row.startsWith('+')) {
      lines.push({ file, line: row.slice(1) });
    }
  }
  return lines;
}

/** @param {{path: string, oldPath?: string}[]} changes */
export function touchesRulePaths(changes) {
  return changes.some((c) => isRulePath(c.path) || (c.oldPath !== undefined && isRulePath(c.oldPath)));
}

/**
 * @param {{base: string, migrationsPath?: string, migrationsMutable?: string}} opts
 *   migrationsMutable: comma-separated paths relative to migrationsPath that may be modified
 *   (e.g. Drizzle's meta/_journal.json); they still must not be deleted or renamed.
 * @param {{nameStatus: (base: string) => string, diff: (base: string) => string,
 *          exists?: (f: string) => boolean, claudeMdOk: (f: string) => boolean}} deps
 * @returns {string[]} violations
 */
export function checkDiff({ base, migrationsPath, migrationsMutable }, deps) {
  const violations = [];
  const changes = parseNameStatus(deps.nameStatus(base));
  const migDir = migrationsPath ? migrationsPath.replace(/\/*$/, '/') : null;
  const mutable = new Set((migrationsMutable ?? '').split(',').map((f) => f.trim()).filter(Boolean).map((f) => `${migDir}${f}`));

  for (const c of changes) {
    const kind = c.status[0];
    const before = c.oldPath ?? c.path; // path on the base, for M, D and R
    const mayModify = kind === 'M' && mutable.has(c.path);
    if (migDir && !mayModify && (kind === 'M' || kind === 'D' || kind === 'R' || kind === 'T') && before.startsWith(migDir)) {
      violations.push(`${before}: migration that exists on the base was changed, renamed or deleted (add a new one)`);
    }
    const testGone = (kind === 'D' && TEST_FILE.test(c.path)) || (kind === 'R' && TEST_FILE.test(before) && !TEST_FILE.test(c.path));
    if (testGone) violations.push(`${before}: test file deleted`);
    if (kind !== 'D' && c.path === 'CLAUDE.md' && !deps.claudeMdOk(c.path)) {
      violations.push(`${c.path}: project CLAUDE.md is longer than 80 lines`);
    }
  }

  for (const { file, line } of parseAddedLines(deps.diff(base))) {
    for (const r of ADDED_LINE_RULES) {
      if (r.files.test(file) && r.pattern.test(line)) violations.push(`${file}: adds ${r.rule}`);
    }
    if (SECRET_PATTERNS.some((p) => p.test(line))) violations.push(`${file}: adds a secret or private key`);
  }
  return [...new Set(violations)];
}

const git = (args) =>
  execFileSync('git', ['-c', 'core.quotepath=false', ...args], { encoding: 'utf8', maxBuffer: 256 * 1024 * 1024 });

export const gitDeps = {
  nameStatus: (base) => git(['diff', '--name-status', '-z', '--no-textconv', '--no-ext-diff', '-M', `${base}...HEAD`]),
  diff: (base) => git(['diff', '--text', '--no-textconv', '--no-ext-diff', '-U0', '--no-color', '-M', `${base}...HEAD`]),
  exists: existsSync,
  claudeMdOk: checkProjectClaudeMd,
};

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const base = process.env.BASE_SHA;
  if (!base) {
    console.error('guardrails: BASE_SHA is not set');
    process.exit(2);
  }
  const migrationsPath = process.env.MIGRATIONS_PATH || undefined;
  const migrationsMutable = process.env.MIGRATIONS_MUTABLE || undefined;
  const changes = parseNameStatus(gitDeps.nameStatus(base));
  const touches = touchesRulePaths(changes);
  if (process.env.GITHUB_OUTPUT) appendFileSync(process.env.GITHUB_OUTPUT, `touches-rule-paths=${touches}\n`);

  const violations = checkDiff({ base, migrationsPath, migrationsMutable }, gitDeps);
  if (violations.length > 0) {
    console.error(`guardrails: ${violations.length} violation(s):\n- ${violations.join('\n- ')}`);
    process.exit(1);
  }
  console.log(`guardrails: ok (${changes.length} changed files, touches-rule-paths=${touches})`);
}
