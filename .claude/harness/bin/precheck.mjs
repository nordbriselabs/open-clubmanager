#!/usr/bin/env node
// @ts-check
// Runs the CI guardrails diff check locally before a push, so a skipped test, a changed migration
// or a secret is caught in the implementer's run instead of costing a CI round and a fix round.
// Run from the project root after `git fetch origin`:
//
//   node .claude/harness/bin/precheck.mjs
//
// Compares HEAD with origin/main (merge base), reads migrations-path and migrations-mutable from
// .github/workflows/ci.yml like the guardrails workflow does. Prints `ok` or one violation per
// line (file and rule, never matched text). Exit 0 ok, 1 violations, 2 error.
import { existsSync, readFileSync, realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { checkDiff, gitDeps } from '../scripts/check-diff.mjs';

const CI_FILE = '.github/workflows/ci.yml';

/**
 * The guardrails inputs of the project's CI file. Only plain scalar values are read.
 * @param {string} text
 * @returns {{migrationsPath?: string, migrationsMutable?: string}}
 */
export function guardrailsInputs(text) {
  /** @param {string} key */
  const value = (key) => {
    const m = new RegExp(`^\\s*${key}:\\s*['"]?([^'"#\\s]+)['"]?\\s*(#.*)?$`, 'm').exec(text);
    return m ? m[1] : undefined;
  };
  const out = {};
  const p = value('migrations-path');
  const m = value('migrations-mutable');
  if (p !== undefined) out.migrationsPath = p;
  if (m !== undefined) out.migrationsMutable = m;
  return out;
}

/**
 * @param {{readCi?: () => string | null, check?: typeof checkDiff, deps?: typeof gitDeps}} [io]
 * @returns {{code: number, stdout: string, stderr: string}}
 */
export function main(io = {}) {
  try {
    const ci = (io.readCi ?? (() => (existsSync(CI_FILE) ? readFileSync(CI_FILE, 'utf8') : null)))();
    const inputs = ci === null ? {} : guardrailsInputs(ci);
    const violations = (io.check ?? checkDiff)({ base: 'origin/main', ...inputs }, io.deps ?? gitDeps);
    if (violations.length === 0) return { code: 0, stdout: 'ok\n', stderr: '' };
    return { code: 1, stdout: `${violations.join('\n')}\n`, stderr: '' };
  } catch (err) {
    return { code: 2, stdout: '', stderr: `precheck: ${err instanceof Error ? err.message.split('\n')[0] : String(err)}\n` };
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  if (process.argv.length > 2) {
    process.stderr.write('usage: precheck.mjs (no arguments; run from the project root after git fetch origin)\n');
    process.exitCode = 2;
  } else {
    const r = main();
    process.stdout.write(r.stdout);
    process.stderr.write(r.stderr);
    process.exitCode = r.code;
  }
}
