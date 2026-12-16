#!/usr/bin/env node
// @ts-check
// Brings the vendored harness in a project up to date: fetches the harness repo, and if it moved,
// installs it on a branch and opens a PR that the founder reviews and merges. Run from the project
// root: `node .claude/harness/bin/sync.mjs` (no arguments).
import { execFileSync } from 'node:child_process';
import { mkdtempSync, realpathSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { ghJson, originRepo } from './gh-read.mjs';
import { install } from './install.mjs';

/** The only source. Tests override it through `deps`; there is no env or CLI override. */
export const SOURCE_URL = 'https://github.com/nordbriselabs/harness';
const WEB_URL = 'https://github.com/nordbriselabs/harness';
const SHA = /^[0-9a-f]{40}$/;
const BRANCH_NAME = /^[A-Za-z0-9][A-Za-z0-9._/-]*$/;

/**
 * Runs a program; on failure throws a generic error (command and exit status, never its output).
 * @param {string} cmd @param {string[]} args @param {string} [cwd]
 */
function run(cmd, args, cwd) {
  try {
    return execFileSync(cmd, args, { cwd, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024, stdio: ['ignore', 'pipe', 'ignore'], env: { ...process.env, GIT_TERMINAL_PROMPT: '0' } }).trim();
  } catch (err) {
    const status = /** @type {any} */ (err)?.status;
    throw new Error(`${cmd} ${args[0]} failed (exit ${typeof status === 'number' ? status : 'unknown'})`);
  }
}

/** @param {string} repo @param {string} branch @param {string} oldSha @param {string} newSha */
function prBody(repo, branch, oldSha, newSha) {
  const link = oldSha ? `${WEB_URL}/compare/${oldSha}...${newSha}` : `${WEB_URL}/commit/${newSha}`;
  return [
    `Dieser PR aktualisiert das Harness in diesem Projekt auf \`${newSha.slice(0, 7)}\`${oldSha ? ` (vorher \`${oldSha.slice(0, 7)}\`)` : ''}.`,
    '',
    `Änderungen im Harness: ${link}`,
    '',
    'Der PR ändert nur Dateien unter `.claude/` (Agents, Skills, Hooks, Werkzeuge, `regeln.md`, `VERSION`, `MANIFEST`).',
    'Das sind Regel-Dateien, deshalb prüfst und mergst du ihn selbst. Der Autopilot merged ihn nicht.',
    '',
    `Erstellt von \`sync.mjs\` aus \`${repo}\` auf dem Branch \`${branch}\`.`,
  ].join('\n');
}

/**
 * @param {string[]} argv
 * @param {{sourceUrl?: string, remote?: () => string|null, cwd?: string, tmpRoot?: string}} [deps]
 * @returns {Promise<{code: number, stdout: string, stderr: string}>}
 */
export async function main(argv, deps = {}) {
  if (argv.length) return { code: 2, stdout: '', stderr: 'usage: sync.mjs (no arguments)\n' };
  const scratch = mkdtempSync(path.join(deps.tmpRoot ?? tmpdir(), 'harness-sync-'));
  /** @type {string | null} */ let original = null;
  /** @type {string | null} */ let created = null;
  let projectDir = deps.cwd ?? process.cwd();
  try {
    const repo = (deps.remote ?? originRepo)();
    if (!repo) throw new Error('cannot determine repo from git remote origin');
    projectDir = run('git', ['rev-parse', '--show-toplevel'], projectDir);
    if (run('git', ['status', '--porcelain'], projectDir) !== '') throw new Error('working tree not clean');

    const source = path.join(scratch, 'source');
    run('git', ['clone', '--depth', '1', deps.sourceUrl ?? SOURCE_URL, source]);
    const newSha = run('git', ['rev-parse', 'HEAD'], source);
    if (!SHA.test(newSha)) throw new Error('unexpected commit id from the harness repo');
    const repoInfo = ghJson(`repos/${repo}`);
    const base = repoInfo?.default_branch;
    if (typeof base !== 'string' || !BRANCH_NAME.test(base)) throw new Error('unexpected default branch');
    run('git', ['fetch', 'origin', base], projectDir);
    // The installed version is what the default branch has, not what the checked-out branch happens to hold.
    let oldSha = '';
    try { oldSha = run('git', ['show', `origin/${base}:.claude/harness/VERSION`], projectDir); } catch { /* no VERSION yet */ }
    if (oldSha === newSha) return { code: 0, stdout: 'up to date\n', stderr: '' };

    const branch = `claude/harness-sync-${newSha.slice(0, 7)}`;
    // Any PR for this update, open, merged or closed, means it was already offered. A PR the founder
    // closed stays closed even after he deleted its branch, until the harness moves again.
    const prs = ghJson(`repos/${repo}/pulls?head=${repo.split('/')[0]}:${branch}&state=all`);
    if (!Array.isArray(prs)) throw new Error('unexpected response for the sync PR lookup');
    if (prs.length > 0) return { code: 0, stdout: 'pending\n', stderr: '' };
    const refs = ghJson(`repos/${repo}/git/matching-refs/heads/${branch}`);
    if (!Array.isArray(refs)) throw new Error('unexpected response for the sync branch lookup');
    if (refs.some((r) => r?.ref === `refs/heads/${branch}`)) throw new Error('sync branch exists without a PR');

    const head = run('git', ['rev-parse', '--abbrev-ref', 'HEAD'], projectDir);
    original = head === 'HEAD' ? run('git', ['rev-parse', 'HEAD'], projectDir) : head;
    created = branch;
    run('git', ['checkout', '--no-track', '-b', branch, `origin/${base}`], projectDir);
    install({ harnessDir: source, projectDir, version: newSha });
    run('git', ['add', '-A', '--', '.claude'], projectDir);
    run('git', ['commit', '-q', '-m', `chore: update harness to ${newSha.slice(0, 7)}`], projectDir);
    run('git', ['push', '-u', 'origin', branch], projectDir);
    let number;
    try {
      const out = run('gh', ['api', `repos/${repo}/pulls`,
        '-f', `title=Harness-Update ${newSha.slice(0, 7)}`, '-f', `head=${branch}`, '-f', `base=${base}`,
        '-f', `body=${prBody(repo, branch, oldSha, newSha)}`]);
      try { number = JSON.parse(out)?.number; } catch { throw new Error('invalid JSON when opening the PR'); }
      if (!Number.isInteger(number)) throw new Error('unexpected response when opening the PR');
    } catch (err) {
      // Do not leave a branch behind without a PR: every rerun would stop on "sync branch exists without a PR".
      try { run('git', ['push', 'origin', '--delete', branch], projectDir); } catch { /* keep the original error */ }
      throw err;
    }
    created = null;
    return { code: 0, stdout: `opened #${number}\n`, stderr: '' };
  } catch (err) {
    return { code: 1, stdout: '', stderr: `sync: ${err instanceof Error ? err.message : String(err)}\n` };
  } finally {
    if (original !== null) {
      try {
        if (created !== null) {
          // Failure after the branch was created: drop what this run changed (the tree was clean before).
          run('git', ['reset', '--hard', '-q'], projectDir);
          run('git', ['clean', '-fdq', '--', '.claude'], projectDir);
        }
        run('git', ['checkout', '-q', original], projectDir);
        if (created !== null) run('git', ['branch', '-D', created], projectDir);
      } catch { /* the error that got us here is already reported */ }
    }
    rmSync(scratch, { recursive: true, force: true });
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const r = await main(process.argv.slice(2));
  process.stdout.write(r.stdout);
  process.stderr.write(r.stderr);
  process.exitCode = r.code;
}
