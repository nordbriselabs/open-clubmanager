#!/usr/bin/env node
// @ts-check
// Vendors the harness into a project's `.claude/` folder (Claude Code plugins do not load in cloud
// runs). Updates reach projects through bin/sync.mjs, which calls install() and opens a PR.
import { execFileSync } from 'node:child_process';
import { chmodSync, existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, realpathSync, rmdirSync, statSync, unlinkSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HARNESS_DIR = '.claude/harness';
/** A settings.json hook belongs to the harness if its command names the guard: the loader or, in older installs, guard.mjs. */
const GUARD_MARKER = /\.claude\/harness\/hooks\/guard(-entry)?\.mjs/;
/** guard-entry.mjs loads guard.mjs and blocks with exit 2 if the guard cannot run (fail closed). */
const GUARD_COMMAND = 'node "$CLAUDE_PROJECT_DIR/.claude/harness/hooks/guard-entry.mjs"';
const MATCHERS = [
  '^(Bash|Monitor)$',
  '^(Edit|Write|NotebookEdit|MultiEdit)$',
  '^(WebFetch|WebSearch)$',
  '^[Mm][Cc][Pp]__',
  // Read tools: /proc, /dev and the AI layer's credential store (guard checkRead).
  '^(Read|Grep|Glob|LS|NotebookRead)$',
];

/**
 * Opt-outs for build tools that phone home (hard limit 2: no telemetry). Set in the project's
 * `.claude/settings.json` env, so every agent command runs with them; they override project values.
 */
export const TELEMETRY_ENV = Object.freeze({
  DO_NOT_TRACK: '1',
  TURBO_TELEMETRY_DISABLED: '1',
  NEXT_TELEMETRY_DISABLED: '1',
  EXPO_NO_TELEMETRY: '1',
  STORYBOOK_DISABLE_TELEMETRY: '1',
});

/** The hook block that goes into the project's `.claude/settings.json`. */
export function hookConfig() {
  return {
    hooks: {
      PreToolUse: MATCHERS.map((matcher) => ({
        matcher,
        hooks: [{ type: 'command', command: GUARD_COMMAND }],
      })),
    },
  };
}

/** @param {any} v */
const isObject = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);
/** @param {string} p @returns {import('node:fs').Stats | null} */
function lstatOrNull(p) {
  try { return lstatSync(p); } catch (err) {
    if (/** @type {any} */ (err)?.code === 'ENOENT' || /** @type {any} */ (err)?.code === 'ENOTDIR') return null;
    throw err;
  }
}

/** Entries of a source directory; throws on a symlink. @param {string} root @param {string} rel */
function listSource(root, rel) {
  const dir = path.join(root, rel);
  if (lstatOrNull(dir) === null) return [];
  if (!lstatSync(dir).isDirectory()) throw new Error(`${rel} is not a directory (symlink?)`);
  return readdirSync(dir).sort().map((name) => {
    const st = lstatSync(path.join(dir, name));
    if (st.isSymbolicLink()) throw new Error(`symlink in the harness source: ${rel}/${name}`);
    return { name, rel: `${rel}/${name}`, isFile: st.isFile(), isDir: st.isDirectory() };
  });
}

/** @param {string} root @param {string} rel @param {string} destRoot @param {Map<string, string>} out */
function addTree(root, rel, destRoot, out) {
  for (const e of listSource(root, rel)) {
    if (e.isDir) addTree(root, e.rel, `${destRoot}/${e.name}`, out);
    else if (e.isFile) out.set(`${destRoot}/${e.name}`, path.join(root, e.rel));
  }
}

/** Harness parts that are never vendored into a project (founder tools and test helpers). */
const NOT_VENDORED = new Set(['lib/testing', 'lib/manager']);
/** Founder-only tools that stay in the harness checkout. */
const BIN_NOT_VENDORED = new Set(['manager.mjs']);

/**
 * The AI layer (lib/): every .mjs except tests, the test helpers in lib/testing/ and the Central
 * Manager (lib/manager/): the manager is the founder's tool, runs from the harness checkout and
 * never belongs into a project. @param {string} root @param {string} rel @param {string} destRoot @param {Map<string, string>} out */
function addLib(root, rel, destRoot, out) {
  for (const e of listSource(root, rel)) {
    if (e.isDir && !NOT_VENDORED.has(e.rel)) addLib(root, e.rel, `${destRoot}/${e.name}`, out);
    else if (e.isFile && e.name.endsWith('.mjs') && !e.name.endsWith('.test.mjs')) out.set(`${destRoot}/${e.name}`, path.join(root, e.rel));
  }
}

/** Destination (project-relative) → source file. @param {string} harnessDir @returns {Map<string, string>} */
function collectSource(harnessDir) {
  /** @type {Map<string, string>} */
  const out = new Map();
  for (const [dir, dest] of [['hooks', `${HARNESS_DIR}/hooks`], ['bin', `${HARNESS_DIR}/bin`], ['scripts', `${HARNESS_DIR}/scripts`]]) {
    for (const e of listSource(harnessDir, dir)) {
      if (e.isFile && e.name.endsWith('.mjs') && !e.name.endsWith('.test.mjs') && !(dir === 'bin' && BIN_NOT_VENDORED.has(e.name))) out.set(`${dest}/${e.name}`, path.join(harnessDir, e.rel));
    }
  }
  addLib(harnessDir, 'lib', `${HARNESS_DIR}/lib`, out);
  for (const e of listSource(harnessDir, 'agents')) {
    if (e.isFile && e.name.endsWith('.md')) out.set(`.claude/agents/${e.name}`, path.join(harnessDir, e.rel));
  }
  for (const e of listSource(harnessDir, 'skills')) {
    if (e.isDir) addTree(harnessDir, e.rel, `.claude/skills/${e.name}`, out);
  }
  const regeln = lstatOrNull(path.join(harnessDir, 'regeln.md'));
  if (regeln?.isSymbolicLink()) throw new Error('symlink in the harness source: regeln.md');
  if (regeln?.isFile()) out.set(`${HARNESS_DIR}/regeln.md`, path.join(harnessDir, 'regeln.md'));
  return out;
}

/** @param {string} projectDir @returns {string[]} */
function readManifest(projectDir) {
  const file = path.join(projectDir, HARNESS_DIR, 'MANIFEST');
  if (lstatOrNull(file) === null) return [];
  const lines = readFileSync(file, 'utf8').split('\n').filter((l) => l !== '');
  for (const l of lines) {
    const norm = path.posix.normalize(l);
    if (norm !== l || !l.startsWith('.claude/') || l.split('/').includes('..')) throw new Error(`MANIFEST has an invalid path: ${l}`);
  }
  return lines;
}

/** Throws if any existing part of the path is a symlink, or the target is no regular file. @param {string} projectDir @param {string} rel @param {boolean} [leafIsFile] */
function assertPlainPath(projectDir, rel, leafIsFile = true) {
  const parts = rel.split('/');
  let cur = projectDir;
  for (let i = 0; i < parts.length; i++) {
    cur = path.join(cur, parts[i]);
    const st = lstatOrNull(cur);
    if (st === null) return;
    if (st.isSymbolicLink()) throw new Error(`refusing to write through a symlink: ${parts.slice(0, i + 1).join('/')}`);
    if (i === parts.length - 1 && leafIsFile && !st.isFile()) throw new Error(`not a regular file: ${rel}`);
  }
}

/** @param {string} projectDir @returns {{text: string, next: string}} */
function mergedSettings(projectDir) {
  const file = path.join(projectDir, '.claude/settings.json');
  /** @type {any} */
  let settings = {};
  const text = lstatOrNull(file) === null ? '' : readFileSync(file, 'utf8');
  if (text !== '') {
    try { settings = JSON.parse(text); } catch { throw new Error('.claude/settings.json is not valid JSON'); }
    if (!isObject(settings)) throw new Error('.claude/settings.json is not a JSON object');
  }
  if (settings.hooks !== undefined && !isObject(settings.hooks)) throw new Error('.claude/settings.json: "hooks" is not an object');
  const hooks = settings.hooks ?? {};
  if (hooks.PreToolUse !== undefined && !Array.isArray(hooks.PreToolUse)) throw new Error('.claude/settings.json: "hooks.PreToolUse" is not an array');
  /** @param {any} h */
  const isHarness = (h) => isObject(h) && typeof h.command === 'string' && GUARD_MARKER.test(h.command);
  /** @type {any[]} */
  const kept = [];
  for (const entry of hooks.PreToolUse ?? []) {
    if (!isObject(entry) || !Array.isArray(entry.hooks) || !entry.hooks.some(isHarness)) { kept.push(entry); continue; }
    const rest = entry.hooks.filter((/** @type {any} */ h) => !isHarness(h));
    if (rest.length) kept.push({ ...entry, hooks: rest });
  }
  settings.hooks = { ...hooks, PreToolUse: [...kept, ...hookConfig().hooks.PreToolUse] };
  if (settings.env !== undefined && !isObject(settings.env)) throw new Error('.claude/settings.json: "env" is not an object');
  settings.env = { ...settings.env, ...TELEMETRY_ENV };
  return { text, next: `${JSON.stringify(settings, null, 2)}\n` };
}

/** @param {string} abs @param {string | Buffer} content @param {number} [mode] */
function writeIfChanged(abs, content, mode) {
  const st = lstatOrNull(abs);
  if (st && Buffer.compare(readFileSync(abs), Buffer.from(content)) === 0) return false;
  mkdirSync(path.dirname(abs), { recursive: true });
  writeFileSync(abs, content);
  if (mode !== undefined) chmodSync(abs, mode & 0o777);
  return true;
}

/**
 * @param {{harnessDir: string, projectDir: string, version: string}} opts
 * @returns {{written: string[], removed: string[]}}
 */
export function install({ harnessDir, projectDir, version }) {
  if (!/^[0-9a-f]{40}$/.test(version)) throw new Error('version must be a 40-char lowercase hex commit SHA');
  const source = collectSource(harnessDir);
  const oldManifest = new Set(readManifest(projectDir));
  assertPlainPath(projectDir, '.claude', false);
  for (const rel of source.keys()) {
    assertPlainPath(projectDir, rel);
    if (existsSync(path.join(projectDir, rel)) && !oldManifest.has(rel)) {
      throw new Error(`${rel} already exists in the project and is not part of the harness MANIFEST; not overwriting`);
    }
  }
  const stale = [...oldManifest].filter((rel) => !source.has(rel));
  for (const rel of stale) assertPlainPath(projectDir, rel, false);
  for (const rel of [`${HARNESS_DIR}/VERSION`, `${HARNESS_DIR}/MANIFEST`, '.claude/settings.json']) assertPlainPath(projectDir, rel);
  const settings = mergedSettings(projectDir);

  /** @type {string[]} */
  const written = [];
  for (const [rel, src] of source) {
    if (writeIfChanged(path.join(projectDir, rel), readFileSync(src), statSync(src).mode)) written.push(rel);
  }
  /** @type {string[]} */
  const removed = [];
  for (const rel of stale) {
    const abs = path.join(projectDir, rel);
    if (lstatOrNull(abs) === null) continue;
    unlinkSync(abs);
    removed.push(rel);
    for (let dir = path.dirname(abs); dir !== path.join(projectDir, '.claude') && dir.startsWith(path.join(projectDir, '.claude')); dir = path.dirname(dir)) {
      if (readdirSync(dir).length) break;
      rmdirSync(dir);
    }
  }
  const manifest = `${[...source.keys()].sort().join('\n')}${source.size ? '\n' : ''}`;
  for (const [rel, text] of [[`${HARNESS_DIR}/VERSION`, `${version}\n`], [`${HARNESS_DIR}/MANIFEST`, manifest], ['.claude/settings.json', settings.next]]) {
    if (writeIfChanged(path.join(projectDir, rel), text)) written.push(rel);
  }
  return { written, removed };
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const [projectDir, ...extra] = process.argv.slice(2);
  if (!projectDir || extra.length) {
    process.stderr.write('usage: install.mjs <projectDir>\n');
    process.exitCode = 2;
  } else {
    try {
      const harnessDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
      const version = execFileSync('git', ['rev-parse', 'HEAD'], { cwd: harnessDir, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }).trim();
      const r = install({ harnessDir, projectDir: path.resolve(projectDir), version });
      process.stdout.write(`installed ${version.slice(0, 7)}: ${r.written.length} written, ${r.removed.length} removed\n`);
    } catch (err) {
      process.stderr.write(`install: ${err instanceof Error ? err.message : String(err)}\n`);
      process.exitCode = 1;
    }
  }
}
