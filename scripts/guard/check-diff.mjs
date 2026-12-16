#!/usr/bin/env node
// @ts-check
/**
 * Project check (CI job `project-rules`): the rules of this repository that the shared harness
 * guardrails (nordbriselabs/harness → guardrails.yml) do not cover.
 *
 *   node scripts/guard/check-diff.mjs <base ref or sha>      e.g. origin/main
 *
 * Fails when the diff adds a secret or key file by name (.env, *.pem, *.key, *.p12, keystores,
 * SSH keys): the app handles device and club keys, and a key file in the public repo cannot be
 * taken back.
 *
 * The harness already checks migrations, skipped, focused and deleted tests, lint and type
 * suppressions (including expect-error) and secrets inside file contents.
 */
import { execFileSync } from 'node:child_process';

const SECRET_FILE = /(^|\/)(\.env(\.[^/]*)?|id_rsa[^/]*|id_ed25519[^/]*|[^/]*\.(pem|key|p8|p12|pfx|keystore|jks))$/;
const ALLOWED_SECRET_LOOKALIKES = /(^|\/)\.env\.example$/;

/** @param {string[]} args */
const git = (args) => execFileSync('git', ['-c', 'core.quotepath=false', ...args], { encoding: 'utf8', maxBuffer: 256 * 1024 * 1024 });

/**
 * @param {{ status: string, path: string, oldPath?: string }[]} changes
 * @returns {string[]} problems
 */
export function findProblems(changes) {
  /** @type {string[]} */
  const problems = [];
  for (const c of changes) {
    const kind = c.status[0];
    if ((kind === 'A' || kind === 'R' || kind === 'C') && SECRET_FILE.test(c.path) && !ALLOWED_SECRET_LOOKALIKES.test(c.path)) {
      problems.push(`${c.path}: secret or key files are never committed.`);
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

const isMain = process.argv[1] && import.meta.url === new URL(`file://${process.argv[1]}`).href;
if (isMain) {
  const base = process.argv[2] ?? 'origin/main';
  const range = `${base}...HEAD`;
  const changes = parseNameStatus(git(['diff', '--name-status', '-M', range]));
  const problems = findProblems(changes);
  if (problems.length > 0) {
    console.error(`project-rules: ${problems.length} problem(s) against ${base}:\n- ${problems.join('\n- ')}`);
    process.exit(1);
  }
  console.log(`project-rules: ok (${changes.length} changed files against ${base})`);
}
