#!/usr/bin/env node
// @ts-check
/**
 * PreToolUse guard for autonomous runs (docs/design.md → section 7). Active only when
 * HARNESS_AUTONOMOUS=1; otherwise every call is allowed (the founder's own sessions).
 *
 * Bash and Monitor commands first pass character-level checks on the raw text (no backslash, no
 * `#` or braces outside quotes, no `$` except the allowed variables) so that the tokenizer and
 * bash cannot read the command differently. Then they are checked against an allowlist: a small shell syntax (plain words,
 * `&&`, `||`, `;`, newlines, pipes into filters, a few redirects, `$HOME`,
 * `$?`) and a list of programs with their allowed forms. Everything else is denied. git and gh
 * get their own allowlists: pushes only to `claude/…`, no merges (the orchestrator enqueues via bin/enqueue.mjs
 * instead), no releases, settings, secrets, reviews, comment or body edits, no direct reads of
 * issue and PR text (agents read it through bin/gh-read.mjs with its author filter), no gh issue/pr/run
 * porcelain (GraphQL and Actions are blocked in cloud sessions; writes go through bin/gh-write.mjs). Edit/Write
 * never touch rule files, `.git/` or user configuration. WebFetch/WebSearch and all non-GitHub MCP tools are off. GitHub MCP
 * tools allow only get_file_contents on origin; every MCP write is denied. PR code by anyone is read
 * only through gh-read.mjs diff (author rule): no pull refs, PR files or fetches by SHA.
 *
 * Accepted limit: an allowed program that runs a file (`node x.mjs`, `npm test`, `./script`,
 * project scripts) can do anything that file does. This is layer 2: it stops accidents and naive
 * injected commands. The server-side ruleset on `main`, CODEOWNERS and the bot's token rights are
 * the real boundary.
 * CLI (via hooks/guard-entry.mjs): hook JSON on stdin; exit 2 with the reason on stderr blocks the call.
 */
import { execFileSync } from 'node:child_process';
import { readFileSync, realpathSync } from 'node:fs';
import { homedir, tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { isRulePath } from './rule-paths.mjs';
import { parseCommand } from './shell.mjs';

export { splitCommand } from './shell.mjs';

/** @typedef {{ allow: true } | { allow: false, reason: string }} Verdict */
/** @typedef {import('./shell.mjs').Segment} Segment */
/**
 * @typedef {object} Deps
 * @property {Record<string, string | undefined>} env
 * @property {string} projectDir
 * @property {(cwd: string) => string} currentBranch
 * @property {() => string} repo `owner/name` of the origin remote
 */
/** @typedef {{ cwd: string, deps: Deps }} Ctx */

/** @type {Verdict} */
const ALLOW = { allow: true };
/** @param {string} reason @returns {Verdict} */
const deny = (reason) => ({ allow: false, reason });

/** @param {Record<string, string | undefined>} env */
export const isActive = (env) => env.HARNESS_AUTONOMOUS === '1';

const HAS_EXPANSION = /[$`]/;
const READ_VIA_GH_READ = 'read issue and PR text only through bin/gh-read.mjs (author filter).';
const NO_MERGE = 'agents never merge; the orchestrator enqueues reviewed PRs through bin/enqueue.mjs.';
const NOT_ALLOWED = 'is not on the harness command allowlist';
const PR_CODE = 'pull request code is read only through node .claude/harness/bin/gh-read.mjs diff <n> (author rule); no pull refs, PR files or fetches by SHA.';
/** A pull request ref in any spelling the API or git accepts (refs/pull/…, ref=pull/…). */
const PULL_REF = /refs\/pull\/|ref=pull\//i;

/**
 * A plain branch name: no globs, refspecs (`:`, leading `+`), `..`, pull refs, other ref namespaces
 * (only `refs/heads/<name>`) and no hex-only names of 4–40 chars (those may be commit SHAs, also of fork PRs).
 * @param {unknown} name
 */
function isBranchName(name) {
  if (typeof name !== 'string' || !/^[A-Za-z0-9][\w./-]*$/.test(name) || name.includes('..')) return false;
  if (/^[0-9a-f]{4,40}$/i.test(name) || /(^|\/)pull\//i.test(name)) return false;
  return !/^refs\//i.test(name) || /^refs\/heads\/[A-Za-z0-9]/.test(name);
}
const USE_REST_TOOLS = 'GraphQL/Actions are blocked in cloud sessions; use bin/gh-write.mjs (writes) or bin/gh-read.mjs (reads).';
const PORCELAIN_WRITES = new Set(['create', 'comment', 'close', 'edit', 'reopen', 'ready', 'update-branch', 'checkout']);
/** The founder's control labels: agents may add them, never remove, rename or replace them. */
const FOUNDER_LABEL = /on-hold|autopilot-stop/i;
const FOUNDER_CONTROL = 'on-hold and autopilot-stop belong to the founder; agents never remove, rename or replace them.';

// ---------------------------------------------------------------------------------------------
// Protected paths (rule files, .git, user configuration, the project root)
// ---------------------------------------------------------------------------------------------

const HOME_PROTECTED = [
  /^\.claude(\/|$)/i, /^\.gitconfig$/i, /^\.config\/git(\/|$)/i, /^\.config\/gh(\/|$)/i, /^\.bashrc$/i, /^\.profile$/i, /^\.zshrc$/i,
];

/** @param {Deps} deps */
const home = (deps) => deps.env.HOME || homedir();
/** Where the vendored harness tools live (copied there by bin/install.mjs). @param {Deps} deps */
const harnessBinDir = (deps) => path.join(deps.projectDir, '.claude', 'harness', 'bin');
/** `to` relative to `from` with `/` separators, or null when `to` is outside. @param {string} from @param {string} to */
function inside(from, to) {
  const rel = path.relative(from, to);
  return rel !== '..' && !rel.startsWith(`..${path.sep}`) && !path.isAbsolute(rel) ? rel.split(path.sep).join('/') : null;
}

/** Why an agent must not change this absolute path, or null. @param {string} abs @param {Deps} deps */
function protectedReason(abs, deps) {
  const rel = inside(deps.projectDir, abs);
  if (rel) {
    if (isRulePath(rel)) return `${rel} is a rule file; agents never change rule files.`;
    if (/(^|\/)\.git(\/|$)/i.test(rel)) return 'agents never change .git/ directly; use git commands.';
  }
  const relHome = inside(home(deps), abs);
  // B5: every dotfile and dot-directory directly in home (outside the project) is user configuration.
  if (relHome && (HOME_PROTECTED.some((r) => r.test(relHome)) || (rel === null && relHome.startsWith('.')))) {
    return `~/${relHome} is user configuration; agents never change it.`;
  }
  return null;
}

/** Replaces the allowed variables and a leading `~` / `~/`. @param {string} word @param {Deps} deps */
function expandWord(word, deps) {
  const expanded = word.replace(/\$\{HOME\}|\$HOME(?![A-Za-z0-9_])/g, home(deps));
  return expanded === '~' || expanded.startsWith('~/') ? home(deps) + expanded.slice(1) : expanded;
}

// --- System files and the AI layer's stores ----------------------------------------------------

const DEV_OK = /^\/dev\/(null|stdin|stdout|stderr)$/;

/** A glob-aware test whether a path segment can match `name`. @param {string} seg @param {string} name */
function segMatches(seg, name) {
  if (!/[*?[]/.test(seg)) return seg === name;
  const re = seg.replace(/[.+^${}()|\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.');
  try { return new RegExp(`^${re}$`).test(name); } catch { return true; }
}

/**
 * Why a word (or one of its `=`/`:`/`,` parts) names /proc or /dev, or null. /proc/<pid>/environ
 * holds the environment of every process of the user, provider keys included.
 * @param {string} word @param {string} cwd @param {Deps} deps
 */
function systemPathProblem(word, cwd, deps) {
  for (const part of word.split(/[=:,]/)) {
    if (!part.includes('/') && part !== 'proc' && part !== 'dev') continue;
    const abs = path.resolve(cwd, expandWord(part, deps));
    if (DEV_OK.test(abs)) continue;
    const first = abs.split('/')[1] ?? '';
    if (segMatches(first, 'proc') || segMatches(first, 'dev')) return `${part}: /proc and /dev are off limits (they expose the environment and devices of other processes).`;
  }
  return null;
}

/** The AI layer's credential store and state directories (lib/config.mjs, lib/store.mjs). @param {Deps} deps */
function aiStores(deps) {
  const env = deps.env;
  const dirs = [path.join(env.XDG_CONFIG_HOME || path.join(home(deps), '.config'), 'nordbrise-harness'), path.join(home(deps), '.nordbrise-harness')];
  if (env.HARNESS_STATE_DIR) dirs.push(path.resolve(env.HARNESS_STATE_DIR));
  return dirs;
}

/**
 * Why reading this absolute path could reach the credential store or the state, or null. With
 * `recursive`, an ancestor of a store counts too: a recursive search of ~/.config, ~ or / reads it.
 * @param {string} abs @param {Deps} deps @param {boolean} recursive
 */
function storeProblem(abs, deps, recursive) {
  const msg = 'the AI layer\'s credential store and state are the founder\'s; agents read the Control Center only through node .claude/harness/bin/ai.mjs status.';
  for (const dir of aiStores(deps)) {
    if (inside(dir, abs) !== null) return msg;
    if (recursive && inside(abs, dir) !== null) return msg;
  }
  return null;
}

const RECURSIVE_READERS = new Set(['grep', 'egrep', 'fgrep', 'rg', 'find', 'tree', 'cp', 'rsync', 'tar', 'zip']);

/**
 * Why a command must not write this path, or null. With `root`, the project root, the home
 * directory and their parents count as protected too (rm targets, cp/mv destinations).
 * @param {string} p @param {Ctx} ctx @param {boolean} [root]
 */
function pathProblem(p, ctx, root = false) {
  const expanded = expandWord(p, ctx.deps);
  if (HAS_EXPANSION.test(expanded)) return `spell the path "${p}" out literally so the guard can check it.`;
  if (/[*?[\]{}]/.test(expanded)) return `"${p}" contains a glob or brace; name the paths explicitly.`;
  if (expanded === '') return 'a path is missing.';
  const abs = path.resolve(ctx.cwd, expanded);
  if (root && (inside(abs, ctx.deps.projectDir) !== null || inside(abs, home(ctx.deps)) !== null)) {
    return `"${p}" is the project root, the home directory or a parent of them; name the paths explicitly.`;
  }
  return protectedReason(abs, ctx.deps);
}

/** C1: a created file whose name starts with - would become an option of a later glob or command. @param {string} p */
const dashName = (p) => (path.posix.basename(p).startsWith('-') ? `"${p}": file names must not start with -.` : null);

/** A file to run must lie inside the project and not under a rule path or .git. @param {string} p @param {Ctx} ctx */
function projectFileProblem(p, ctx) {
  const expanded = expandWord(p, ctx.deps);
  if (/[$`*?[\]{}]/.test(expanded)) return `spell "${p}" out literally.`;
  const abs = path.resolve(ctx.cwd, expanded);
  if (inside(ctx.deps.projectDir, abs) === null) return `"${p}" is not inside the project.`;
  return protectedReason(abs, ctx.deps);
}

// ---------------------------------------------------------------------------------------------
// Option parsing helpers
// ---------------------------------------------------------------------------------------------

/**
 * Splits args into flags and positionals. `short` lists the allowed single-letter flags
 * (clusters allowed), `long` the allowed long flags; any other option is an error.
 * @param {string[]} args @param {string} short @param {string[]} long
 * @returns {{ flags: string[], positional: string[] } | { error: string }}
 */
function plainOptions(args, short, long) {
  /** @type {string[]} */
  const flags = [];
  /** @type {string[]} */
  const positional = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === '--') {
      positional.push(...args.slice(i + 1));
      break;
    }
    if (a.startsWith('--')) {
      if (!long.includes(a)) return { error: `option ${a}` };
      flags.push(a);
    } else if (a.startsWith('-') && a.length > 1) {
      for (const ch of a.slice(1)) {
        if (!short.includes(ch)) return { error: `option -${ch}` };
        flags.push(`-${ch}`);
      }
    } else positional.push(a);
  }
  return { flags, positional };
}

/** @param {string} prefix @param {string} full @param {number} min */
const abbrev = (prefix, full, min) => prefix.length >= min && full.startsWith(prefix);

/**
 * True when `arg` is one of the long options `names`, in any spelling the option parsers accept:
 * `--name`, `--name=…`, a longer name that starts with it, or an abbreviation of at least `min`
 * characters (getopt_long, nopt and argparse expand abbreviations).
 * @param {string} arg @param {string[]} names @param {number} [min]
 */
function longOption(arg, names, min = 3) {
  if (!arg.startsWith('--')) return false;
  const name = arg.split('=')[0];
  return names.some((d) => name.startsWith(d) || abbrev(name, d, min));
}
/** A single-dash option (or cluster) that contains one of `letters`. @param {string} arg @param {string} letters */
const shortCluster = (arg, letters) => /^-[^-]/.test(arg) && [...arg.slice(1)].some((c) => letters.includes(c));

// ---------------------------------------------------------------------------------------------
// Programs
// ---------------------------------------------------------------------------------------------

/** Read-only programs; the function returns why a form is not allowed, or null. */
/** @type {Record<string, (args: string[]) => string | null>} */
const READ_ONLY = {
  ls: () => null, cat: () => null, head: () => null, tail: () => null, wc: () => null, grep: () => null, diff: () => null,
  jq: () => null, echo: () => null, pwd: () => null, date: () => null, true: () => null, false: () => null,
  test: (a) => checkTest('test', a), '[': (a) => checkTest('[', a), which: () => null, stat: () => null, du: () => null,
  basename: () => null, dirname: () => null, realpath: () => null,
  file: (a) => (a.some((x) => shortCluster(x, 'Cm') || longOption(x, ['--compile', '--magic-file'])) ? 'file -C/-m compiles or loads magic files' : null),
  rg: (a) => (a.some((x) => x.startsWith('--pre')) ? 'rg --pre runs a command' : null),
  sort: (a) => (a.some((x) => shortCluster(x, 'oT') || longOption(x, ['--output', '--compress-program', '--temporary-directory'])) ? 'sort -o/-T/--output/--compress-program/--temporary-directory is not allowed' : null),
  uniq: (a) => (a.filter((x) => !x.startsWith('-')).length > 1 ? 'uniq with an output file writes files' : null),
  tree: (a) => (a.some((x) => shortCluster(x, 'oRH') || longOption(x, ['--output'])) ? 'tree -o/-R/-H writes files' : null),
  printf: (a) => (a.some((x) => x.startsWith('-v')) ? 'printf -v sets variables' : null),
  find: (a) => (a.some((x) => /^-(exec|execdir|ok|okdir|delete|fprint.*|fls)$/.test(x)) ? `find ${a.find((x) => /^-(exec|execdir|ok|okdir|delete|fprint|fls)/.test(x))} is not allowed` : null),
  sed: checkSed,
};
const PIPE_TARGETS = new Set(['head', 'tail', 'grep', 'rg', 'wc', 'sort', 'uniq', 'jq', 'cat', 'sed']);

const TEST_UNARY = new Set(['-e', '-f', '-d', '-s', '-x', '-r', '-w', '-n', '-z']);
const TEST_BINARY = new Set(['=', '!=', '-eq', '-ne', '-lt', '-le', '-gt', '-ge']);

/** test and [: one word, a listed unary operator and its operand, or two operands around a listed binary operator (B2). @param {string} name @param {string[]} args */
function checkTest(name, args) {
  let a = args;
  if (name === '[') {
    if (a.at(-1) !== ']') return '[ needs a closing ]';
    a = a.slice(0, -1);
  }
  const ok = (a.length === 1 && !a[0].startsWith('-')) || (a.length === 2 && TEST_UNARY.has(a[0])) || (a.length === 3 && TEST_BINARY.has(a[1]));
  return ok ? null : `${name} allows only ${[...TEST_UNARY].join(' ')} and ${[...TEST_BINARY].join(' ')} with plain operands`;
}

/** sed may only substitute (s/…/…/flags) or print lines; never -i, e, w, r. @param {string[]} args */
function checkSed(args) {
  /** @type {string | null} */
  let script = null;
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === '-n' || a === '-E' || a === '-r') continue;
    if (a === '-e' && script === null) script = args[++i] ?? '';
    else if (a.startsWith('-')) return `sed ${a} is not allowed`;
    else if (script === null) script = a;
  }
  const allowed = /^s\/([^/\\]|\\.)*\/([^/\\]|\\.)*\/[gip0-9]*$/.test(script ?? '') || /^[0-9,$]*p$/.test(script ?? '');
  return allowed ? null : 'sed allows only s/…/…/[gip0-9] and Np scripts';
}

/** mkdir, touch, cp, mv, rm, chmod with their paths checked. @param {string} name @param {string[]} args @param {Ctx} ctx @returns {Verdict} */
function checkWrite(name, args, ctx) {
  if (name === 'cp' || name === 'mv') return checkCopy(name, args, ctx);
  const spec = {
    rm: ['rRfivd', ['--recursive', '--force', '--verbose', '--dir', '--interactive']],
    mkdir: ['pv', ['--parents', '--verbose']],
    touch: ['c', []],
    chmod: ['Rvf', ['--recursive', '--verbose']],
  }[/** @type {'rm' | 'mkdir' | 'touch' | 'chmod'} */ (name)];
  const parsed = plainOptions(args, spec[0], spec[1]);
  if ('error' in parsed) return deny(`${name} ${parsed.error} is not allowed.`);
  let paths = parsed.positional;
  if (name === 'chmod') {
    const mode = paths[0] ?? '';
    if (/s/i.test(mode) || /^[0-7]*[1-7][0-7]{3}$/.test(mode)) return deny('chmod must not set setuid, setgid or sticky bits.');
    paths = paths.slice(1);
  }
  if (paths.length === 0) return deny(`${name} needs a path.`);
  for (const p of paths) {
    const problem = ((name === 'touch' || name === 'mkdir') && dashName(p)) || pathProblem(p, ctx, name === 'rm');
    if (problem) return deny(problem);
  }
  return ALLOW;
}

const COPY_LONG = ['--recursive', '--force', '--verbose', '--interactive', '--no-clobber', '--archive', '--update'];

/** cp and mv: the destination (also via -t in any spelling) and dest/basename(source). @param {string} name @param {string[]} args @param {Ctx} ctx @returns {Verdict} */
function checkCopy(name, args, ctx) {
  /** @type {string | null} */
  let target = null;
  /** @type {string[]} */
  const positional = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === '--') {
      positional.push(...args.slice(i + 1));
      break;
    }
    if (a.startsWith('--')) {
      const eq = a.indexOf('=');
      const option = eq < 0 ? a : a.slice(0, eq);
      if (abbrev(option, '--target-directory', 3)) target = eq < 0 ? args[++i] ?? '' : a.slice(eq + 1);
      else if (abbrev(option, '--no-target-directory', 5)) continue;
      else if (eq >= 0 || !COPY_LONG.includes(option)) return deny(`${name} ${option} is not allowed.`);
    } else if (a.startsWith('-') && a.length > 1) {
      for (let j = 1; j < a.length; j += 1) {
        if (a[j] === 't') {
          target = j + 1 < a.length ? a.slice(j + 1) : args[++i] ?? '';
          break;
        }
        if (!'rRfivpnauT'.includes(a[j])) return deny(`${name} -${a[j]} is not allowed.`);
      }
    } else positional.push(a);
  }
  const dest = target ?? positional.at(-1);
  const sources = target === null ? positional.slice(0, -1) : positional;
  if (dest === undefined || sources.length === 0) return deny(`${name} needs a source and a destination.`);
  // C1: the destination, or dest/<source name> in a directory, must not start with -.
  const dashed = [dest, ...sources].map(dashName).find(Boolean);
  if (dashed) return deny(dashed);
  /** @type {[string, boolean][]} */
  const checks = [[dest, true], ...sources.map((s) => /** @type {[string, boolean]} */ ([path.posix.join(dest, path.posix.basename(s)), false]))];
  if (name === 'mv') checks.push(...sources.map((s) => /** @type {[string, boolean]} */ ([s, true])));
  for (const [p, root] of checks) {
    const problem = pathProblem(p, ctx, root);
    if (problem) return deny(problem);
  }
  return ALLOW;
}

const PACKAGE_VERBS = new Set(['ci', 'install', 'test', 'run', 'audit', 'ls', 'outdated']);
/** Options of npm, pnpm and yarn that move the install, the config or the script shell (B3). */
const PACKAGE_DENIED = [
  '--prefix', '--dir', '--cwd', '--global', '--location', '--userconfig', '--globalconfig', '--cache', '--script-shell',
  '--logs-dir', '--modules-folder', '--modules-dir', '--virtual-store-dir', '--store-dir',
];

/**
 * The tool that `npx <x>`, `<pm> run|exec <x>` or `yarn|pnpm <x>` starts: a bare package name (C3).
 * Paths are denied; `tool@version` and `typescript` (its bin is tsc) map to the tool, which then
 * gets its own option checks. With `toolsOnly` (npx and exec, which also run any program on PATH)
 * every other name is denied; for `run` other names are package.json scripts: accepted limit.
 * @param {string} label @param {string} target @param {string[]} args @param {Ctx} ctx @param {boolean} toolsOnly @returns {Verdict}
 */
function checkToolTarget(label, target, args, ctx, toolsOnly) {
  if (/^[./~]/.test(target) || target.includes('..') || (target.includes('/') && !/^@[\w.-]+\/[\w.-]+(@[^/]*)?$/.test(target))) {
    return deny(`${label} runs only package or script names, not paths ("${target}").`);
  }
  const tool = target.replace(/(?<=.)@[^@/]*$/, '');
  const checked = tool === 'typescript' ? 'tsc' : tool;
  if (Object.hasOwn(BUILD_TOOLS, checked)) return BUILD_TOOLS[checked](args.filter((a) => a !== '--'), ctx);
  return toolsOnly ? deny(`${label} runs only ${Object.keys(BUILD_TOOLS).join(', ')}; use run <script> for project scripts.`) : ALLOW;
}

const NPX_DENIED = /^(-p|--package|-c|--call)(=|$)/;

/** A pnpm workspace selector: package names, optionally scoped, with `*` globs; never a path or `{dir}`. */
const PNPM_SELECTOR = /^(@[\w.*-]+\/)?[\w.*-]+$/;

/** @param {string} name @param {string[]} args @param {Ctx} ctx @returns {Verdict} */
function checkPackageManager(name, args, ctx) {
  // `pnpm --filter <pkg> …` / `-F <pkg>` in front of the verb: selects workspace packages by name.
  while (name === 'pnpm' && (args[0] === '--filter' || args[0] === '-F' || args[0]?.startsWith('--filter='))) {
    const eq = args[0].startsWith('--filter=');
    const selector = eq ? args[0].slice(9) : args[1];
    if (selector === undefined || !PNPM_SELECTOR.test(selector) || /^\.+$/.test(selector)) {
      return deny('pnpm --filter/-F takes only package names (no paths, no {dir} selectors).');
    }
    args = args.slice(eq ? 1 : 2);
  }
  for (const a of args) {
    if (a === '--') break; // the rest goes to the script
    if (longOption(a, PACKAGE_DENIED) || shortCluster(a, 'gCL')) return deny(`${name} ${a.split('=')[0]} is not allowed (no --prefix, -C, --dir, -g, --location, config, cache, logs, modules, store or script-shell options).`);
  }
  const verb = args[0] ?? '';
  if (verb === 'dlx') return deny(`${name} dlx downloads and runs packages; it is not allowed.`);
  if (verb === 'run' || verb === 'exec') {
    if (args[1] === undefined || args[1].startsWith('-')) return deny(`${name} ${verb} needs a script or tool name first.`);
    if (verb === 'exec') {
      const end = args.indexOf('--');
      if ((end < 0 ? args : args.slice(0, end)).some((a) => NPX_DENIED.test(a))) return deny(`${name} exec -p/--package/-c/--call is not allowed.`);
    }
    return checkToolTarget(`${name} ${verb}`, args[1], args.slice(2), ctx, verb === 'exec');
  }
  if (PACKAGE_VERBS.has(verb)) return ALLOW;
  // `yarn tsc`, `pnpm eslint`: a bare tool name runs that tool's binary.
  if (name !== 'npm' && Object.hasOwn(BUILD_TOOLS, verb)) return checkToolTarget(name, verb, args.slice(1), ctx, true);
  return deny(`${name} ${verb} is not allowed (ci, install, test, run <name>, exec <tool>, audit, ls, outdated).`);
}

/**
 * Build and format tools: option allowlists or denylists so that they never write outside their
 * normal output or load code from a path (B3). Each returns a Verdict.
 * @type {Record<string, (args: string[], ctx: Ctx) => Verdict>}
 */
const BUILD_TOOLS = {
  tsc(args) {
    for (let i = 0; i < args.length; i += 1) {
      if (['--noEmit', '--pretty', '--build', '-b'].includes(args[i])) continue;
      if ((args[i] === '-p' || args[i] === '--project') && args[i + 1] !== undefined) {
        i += 1;
        continue;
      }
      return deny(`tsc ${args[i]} is not allowed (only --noEmit, -p/--project <path>, --pretty, --build/-b).`);
    }
    return ALLOW;
  },
  eslint(args) {
    for (let i = 0; i < args.length; i += 1) {
      const a = args[i];
      // eslint's parser takes no abbreviations, and --cache is its own option.
      if (longOption(a, ['--output-file', '--fix', '--rulesdir', '--resolve-plugins-relative-to', '--cache-location'], Infinity) || shortCluster(a, 'o') || (shortCluster(a, 'f') && a !== '-f')) {
        return deny(`eslint ${a.split('=')[0]} is not allowed (no output file or cache location, no --fix, no rule or plugin paths).`);
      }
      const format = a === '-f' || a === '--format' ? args[++i] ?? '' : a.startsWith('--format=') ? a.slice(9) : null;
      if (format !== null && !/^[a-z][a-z0-9-]*$/.test(format)) return deny('eslint -f/--format takes only a formatter name, not a path.');
    }
    return ALLOW;
  },
  prettier(args) {
    const option = args.find((a) => a.startsWith('-') && a !== '--check' && a !== '--list-different');
    return option ? deny(`prettier ${option.split('=')[0]} is not allowed (only --check and --list-different).`) : ALLOW;
  },
  gofmt(args, ctx) {
    const option = args.find((a) => a.startsWith('-') && !['-l', '-d', '-s', '-e', '-w'].includes(a));
    if (option) return deny(`gofmt ${option.split('=')[0]} is not allowed (only -l, -d, -s, -e, -w).`);
    if (!args.includes('-w')) return ALLOW;
    for (const p of args.filter((a) => !a.startsWith('-'))) {
      const problem = pathProblem(p, ctx, true);
      if (problem) return deny(problem);
    }
    return ALLOW;
  },
  mkdocs(args) {
    if (args[0] !== 'build' || !args.slice(1).every((a) => ['--strict', '-s', '--clean'].includes(a))) {
      return deny('mkdocs only as mkdocs build [--strict|-s] [--clean].');
    }
    return ALLOW;
  },
};

/** Options of go build/test/vet/mod that write files, change directory, run commands or load code (B3, C2), also as -test.…, anywhere in the args. */
const GO_DENIED = /^--?(test\.)?(o|coverprofile|cpuprofile|memprofile|trace|blockprofile|mutexprofile|outputdir|vettool|exec|toolexec|modfile|overlay|pkgdir|ldflags|gcflags|asmflags|gccgoflags|C|testlogfile|gocoverdir|fuzzcachedir)(=|$)/;

/** @param {string[]} args @returns {Verdict} */
function checkGo(args) {
  if (!['build', 'test', 'vet', 'mod', 'run'].includes(args[0] ?? '')) return deny(`go ${args[0] ?? ''} is not allowed (build, test, vet, mod, run ./…).`);
  const option = args.find((a) => GO_DENIED.test(a));
  if (option) return deny(`go ${option.split('=')[0]} writes files or runs commands; it is not allowed.`);
  if (args[0] === 'run' && !(args[1] ?? '').startsWith('./')) return deny('go run only ./… packages.');
  return ALLOW;
}

/** pytest: an option allowlist; positional words are test paths (B3). @param {string[]} args @returns {Verdict} */
function checkPytest(args) {
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (!a.startsWith('-') || /^-[qvxsl]+$/.test(a)) continue;
    if ((a === '-k' || a === '-m') && args[i + 1] !== undefined) {
      i += 1;
      continue;
    }
    if (/^--(tb=\w+|maxfail=\d+|durations=\d+|lf|ff|co|collect-only|no-header|cov|cov=[\w./-]+|cov-report=(term|term-missing))$/.test(a)) continue;
    return deny(`pytest ${a.split('=')[0]} is not allowed (only -q -v -x -s -l, -k/-m <expr>, --tb=, --maxfail=, --durations=, --lf, --ff, --co, --no-header, --cov[=pkg], --cov-report=term[-missing]).`);
  }
  return ALLOW;
}

const NODE_OPTION = /^(--test|--test-only|--experimental-test-coverage|--no-warnings|--test-name-pattern=.+)$/;
const NODE_OPTIONS_TEXT = 'only --test, --test-name-pattern=<x>, --test-only, --experimental-test-coverage, --no-warnings';

/** node: allowed options, then a script (B3). With --test every word is an allowed option or a project test file. @param {string[]} args @param {Ctx} ctx @returns {Verdict} */
function checkNode(args, ctx) {
  if (args.some((a) => /\/dev\/|\/proc\//.test(a))) return deny('node must not read from /dev or /proc.');
  let i = 0;
  for (; i < args.length && args[i].startsWith('-'); i += 1) {
    if (!NODE_OPTION.test(args[i])) return deny(`node ${args[i].split('=')[0]} is not allowed (${NODE_OPTIONS_TEXT}); run a script file.`);
  }
  if (args.includes('--test')) {
    for (const a of args.slice(i)) {
      if (a.startsWith('-')) {
        if (!NODE_OPTION.test(a)) return deny(`node ${a.split('=')[0]} is not allowed (${NODE_OPTIONS_TEXT}).`);
        continue;
      }
      const problem = projectFileProblem(a, ctx);
      if (problem) return deny(`node --test: ${problem}`);
    }
    return ALLOW;
  }
  const script = args[i];
  if (script === undefined) return ALLOW;
  const abs = path.resolve(ctx.cwd, expandWord(script, ctx.deps));
  const binDir = harnessBinDir(ctx.deps);
  const rest = args.slice(i + 1);
  const tool = path.dirname(abs) === binDir ? path.basename(abs).toLowerCase() : '';
  if (tool === 'enqueue.mjs') {
    return rest.length === 2 && /^[1-9]\d*$/.test(rest[0]) && /^[0-9a-f]{40}$/.test(rest[1])
      ? ALLOW
      : deny('enqueue.mjs takes exactly two arguments: a PR number without leading zero and the 40-char lowercase hex SHA.');
  }
  if (tool === 'gh-write.mjs') {
    // Defense in depth: gh-write checks its body files itself; the target of harness-issue is fixed inside.
    for (let j = 0; j < rest.length; j += 1) {
      const file = rest[j] === '--body-file' ? rest[j + 1] ?? '' : rest[j].startsWith('--body-file=') ? rest[j].slice(12) : null;
      if (file === null) continue;
      const problem = fileProblem(file, ctx);
      if (problem) return deny(`gh-write.mjs --body-file: ${problem}`);
    }
    return ALLOW;
  }
  if (tool === 'sync.mjs') {
    return rest.length === 0 ? ALLOW : deny('sync.mjs takes no arguments.');
  }
  if (tool === 'install.mjs') return deny('install.mjs is for the founder; agents update the harness with sync.mjs.');
  if (tool === 'ai.mjs') {
    // The Control Center changes the config (a rule file) and credentials: agents only read it.
    const read = ['status', 'providers', 'agents', 'assignments', 'runs', 'route', 'recommend'];
    return read.includes(rest[0] ?? 'status') && !(rest[0] === 'providers' && rest.length > 1)
      ? ALLOW : deny('ai.mjs: agents only read (status, providers, agents, assignments, runs, route, recommend); changes, tests, benchmarks and the UI are the founder\'s.');
  }
  if (inside(binDir, abs) !== null && !/(^|\/)\.\.(\/|$)/.test(script)) return ALLOW;
  const problem = projectFileProblem(script, ctx);
  return problem ? deny(`node: ${problem}`) : ALLOW;
}

/** @param {string[]} args @param {Ctx} ctx @returns {Verdict} */
function checkPython(args, ctx) {
  if (args[0] === '-m') {
    if (args[1] === 'pytest') return checkPytest(args.slice(2));
    if (args[1] === 'mkdocs') return BUILD_TOOLS.mkdocs(args.slice(2), ctx);
    if (args[1] === 'unittest') return ALLOW;
    if (args[1] === 'pip' && args[2] === 'install' && args[3] === '-r' && args.length === 5) return ALLOW;
    return deny('python may run only -m pytest|unittest|mkdocs, -m pip install -r <file> or a project script.');
  }
  if (args[0] === undefined || args[0].startsWith('-')) return deny('python may run only a project script or -m pytest|unittest|mkdocs.');
  const problem = projectFileProblem(args[0], ctx);
  return problem ? deny(`python: ${problem}`) : ALLOW;
}

/** @param {string} name @param {string[]} args @param {Ctx} ctx @returns {Verdict} */
function checkProgram(name, args, ctx) {
  if (Object.hasOwn(READ_ONLY, name)) {
    const problem = READ_ONLY[name](args);
    return problem ? deny(`${problem}.`) : ALLOW;
  }
  if (['mkdir', 'touch', 'cp', 'mv', 'rm', 'chmod'].includes(name)) return checkWrite(name, args, ctx);
  if (name === 'git') return checkGit(args, ctx);
  if (name === 'gh') return checkGh(args, ctx);
  if (name === 'node') return checkNode(args, ctx);
  if (name === 'python3' || name === 'python') return checkPython(args, ctx);
  if (name === 'npm' || name === 'pnpm' || name === 'yarn') return checkPackageManager(name, args, ctx);
  if (name === 'npx') {
    if (args.some((a) => NPX_DENIED.test(a))) return deny('npx -p/--package/-c/--call is not allowed.');
    if ((args[0] ?? '-').startsWith('-')) return deny('npx: put the package name first, without npx options.');
    return checkToolTarget('npx', args[0], args.slice(1), ctx, true);
  }
  if (name === 'go') return checkGo(args);
  if (Object.hasOwn(BUILD_TOOLS, name)) return BUILD_TOOLS[name](args, ctx);
  return deny(`${name} ${NOT_ALLOWED}.`);
}

// ---------------------------------------------------------------------------------------------
// Commands
// ---------------------------------------------------------------------------------------------

const ALLOWED_EXPANSION = /^\$(HOME|\{HOME\}|\?)$/;
const ALLOWED_VARIABLES = /\$\{HOME\}|\$HOME(?![A-Za-z0-9_])|\$\?/g;

/**
 * Character-level checks on the raw command, before tokenizing (B1). They close the cases where
 * the tokenizer and bash could read the text differently: backslashes (escapes, line
 * continuation), comments, brace expansion and expansions inside any quotes.
 * @param {string} command @returns {string | null}
 */
function rawTextProblem(command) {
  if (command.includes('\\')) return 'backslashes are not allowed; quote text with \'…\' or "…" instead.';
  const text = command.replace(ALLOWED_VARIABLES, 'V');
  const dollar = /\$(\{[^}]*\}?|[A-Za-z_][A-Za-z0-9_]*|.)?/.exec(text);
  if (dollar) return `the expansion ${dollar[0]} is not allowed, also not inside quotes (only $HOME, \${HOME}, $?).`;
  if (/\{[^}]*(,|\.\.)/.test(text)) return 'brace expansion ({a,b}, {1..3}) is not allowed, also not inside quotes; write every word out.';
  /** @type {string | null} */
  let quote = null;
  const boundary = (/** @type {string | undefined} */ c) => c === undefined || /[\s;&|]/.test(c);
  for (let i = 0; i < text.length; i += 1) {
    const c = text[i];
    if (quote) {
      if (c === quote) quote = null;
    } else if (c === "'" || c === '"') quote = c;
    else if (c === '#') return '# outside quotes is not allowed (comments); quote it, for example "fix #12".';
    else if (c === '{' || c === '}') return '{ and } outside quotes are not allowed (brace expansion, groups); quote them, for example "repos/{owner}/{repo}".';
    // C1: an unquoted glob can expand to file names that start with - and become options.
    // A lone [ or ] word (test alias) is no glob.
    else if (c === '*' || c === '?' || ((c === '[' || c === ']') && !(boundary(text[i - 1]) && boundary(text[i + 1])))) {
      return `unquoted glob characters (* ? [ ]) are not allowed; name the paths explicitly, or quote patterns ("a*b", '.[0]').`;
    }
  }
  return quote ? 'a quote is not closed.' : null;
}

/** @param {{ fd: string, op: string, target: string }} r @param {Ctx} ctx @returns {Verdict} */
function checkRedirect(r, ctx) {
  if (r.fd === '2' && r.op === '>&' && r.target === '1') return ALLOW;
  if ((r.op === '>' || r.op === '>>') && ['', '1', '2'].includes(r.fd)) {
    const problem = dashName(r.target) || pathProblem(r.target, ctx);
    return problem ? deny(problem) : ALLOW;
  }
  return deny(`the redirect ${r.fd}${r.op}${r.target} is not allowed (only 2>&1, > file, >> file).`);
}

/** @param {Segment} segment @param {Ctx} ctx @returns {Verdict} */
function checkSegment(segment, ctx) {
  for (const r of segment.redirects) {
    const verdict = checkRedirect(r, ctx);
    if (!verdict.allow) return verdict;
  }
  const [first, ...args] = segment.words;
  if (first === undefined) return ALLOW;
  if (segment.piped && !PIPE_TARGETS.has(first)) return deny(`piping into ${first} is not allowed (only head, tail, grep, rg, wc, sort, uniq, jq, cat, sed).`);
  if (first === 'cd') {
    if (args.length > 1 || (args[0] ?? '').startsWith('-')) return deny('cd takes one directory.');
    return /[$`*?[\]{}]/.test(expandWord(args[0] ?? '~', ctx.deps)) ? deny('spell the cd directory out literally.') : ALLOW;
  }
  if (first.startsWith('./')) {
    const problem = projectFileProblem(first, ctx);
    return problem ? deny(problem) : ALLOW;
  }
  return checkProgram(first, args, ctx);
}

/** @param {string} command @param {string} cwd @param {Deps} deps @returns {Verdict} */
function checkCommand(command, cwd, deps) {
  if (command.includes('GUARD_SELFTEST')) return deny('guard active');
  const raw = rawTextProblem(command);
  if (raw) return deny(raw);
  if (/\$\(|`|<\(|>\(|\(\(/.test(command)) return deny('command and process substitution and shell arithmetic are not allowed; write text to a file and use git commit -F <file> / -F body=@<file>.');
  const { segments, expansions, heredoc, subshell, background } = parseCommand(command);
  if (heredoc) return deny('heredocs (<<) are not allowed; write files with the Write tool and commit with git commit -F <file>.');
  if (subshell) return deny('( and ) are not allowed; chain commands with && instead.');
  if (background) return deny('background jobs (&) are not allowed.');
  const expansion = expansions.find((e) => !ALLOWED_EXPANSION.test(e));
  if (expansion !== undefined) return deny(`the expansion ${expansion} is not allowed (only $HOME, \${HOME}, $?).`);
  for (const segment of segments) {
    for (const w of [...segment.words, ...segment.redirects.map((r) => r.target)]) {
      if (w === '[[') return deny('[[ … ]] is not allowed; use [ … ] or test.');
      if (w.startsWith('~') && w !== '~' && !w.startsWith('~/')) return deny(`"${w}": only ~ and ~/… are allowed.`);
      if (/nordbrise-harness|credentials\.json/i.test(w)) return deny('the AI layer\'s credential store and state are the founder\'s; agents read the Control Center only through node .claude/harness/bin/ai.mjs status.');
      const sys = systemPathProblem(w, cwd, deps);
      if (sys) return deny(sys);
      const recursive = RECURSIVE_READERS.has(path.basename(segment.words[0] ?? ''));
      for (const part of w.split(/[=:,]/)) {
        if (!part || part.startsWith('-')) continue;
        if (!part.includes('/') && !part.startsWith('~') && !part.startsWith('$') && !recursive) continue;
        const store = storeProblem(path.resolve(cwd, expandWord(part, deps)), deps, recursive);
        if (store) return deny(store);
      }
    }
  }
  let cwds = [cwd];
  for (const segment of segments) {
    for (const dir of cwds) {
      const verdict = checkSegment(segment, { cwd: dir, deps });
      if (!verdict.allow) return verdict;
    }
    if (segment.words[0] === 'cd') {
      const target = expandWord(segment.words[1] ?? '~', deps);
      // The cd may fail; later commands are checked against every directory they may run in.
      cwds = [...new Set([...cwds, ...cwds.map((dir) => path.resolve(dir, target))])];
    }
  }
  return ALLOW;
}

// ---------------------------------------------------------------------------------------------
// git
// ---------------------------------------------------------------------------------------------

/** Long options that run commands, load code or write files; abbreviations are denied too. */
const DANGEROUS_GIT_LONG = [
  '--open-files-in-pager', '--exec', '--exec-path', '--upload-pack', '--receive-pack', '--template', '--ext-diff',
  '--extcmd', '--config-env', '--pathspec-from-file', '--output', '--textconv',
];
/** @param {string} arg */
function dangerousGitOption(arg) {
  if (!arg.startsWith('--')) return false;
  const name = arg.split('=')[0];
  return DANGEROUS_GIT_LONG.some((d) => (name.length >= 3 && d.startsWith(name)) || name.startsWith(d));
}
const SAFE_CONFIG_KEYS = new Set(['user.name', 'user.email', 'core.editor']);
/** `-c key=value`: only user.name, user.email and core.editor=true. @param {string} kv */
function safeConfigPair(kv) {
  const eq = kv.indexOf('=');
  const key = (eq < 0 ? kv : kv.slice(0, eq)).toLowerCase();
  if (key === 'core.editor') return kv.slice(eq + 1) === 'true';
  return SAFE_CONFIG_KEYS.has(key);
}
const CLAUDE_BRANCH = /^claude\/[\w./-]+$/;
const START_POINT = /^(origin\/)?[\w./-]+$/;

/** @param {string[]} args @param {Ctx} ctx @returns {Verdict} */
function checkGit(args, ctx) {
  const dangerous = args.find(dangerousGitOption);
  if (dangerous) return deny(`git ${dangerous.split('=')[0]} runs commands or writes files; it is not allowed (no abbreviations either).`);
  let i = 0;
  while (args[i] === '-c') {
    if (!safeConfigPair(args[i + 1] ?? '')) return deny(`git -c ${(args[i + 1] ?? '').split('=')[0]} is not allowed (only user.name, user.email, core.editor=true).`);
    i += 2;
  }
  const sub = args[i] ?? '';
  const rest = args.slice(i + 1);
  if (sub.startsWith('-')) return deny(`git ${sub} is not allowed; run git <subcommand> in the project directory.`);
  // B4: pathspec magic (:!x, :(top)x, :/) can widen a path to rule files.
  const pathWords = ['add', 'rm', 'restore', 'mv'].includes(sub) ? rest : ['diff', 'log', 'show'].includes(sub) ? rest.slice(rest.indexOf('--') + 1 || rest.length) : [];
  const magic = pathWords.find((a) => a.startsWith(':'));
  if (magic !== undefined) return deny(`git pathspec magic ("${magic}") is not allowed; name the paths plainly.`);
  switch (sub) {
    case 'status': case 'diff': case 'log': case 'show': case 'add': case 'rev-parse': case 'ls-files':
      return ALLOW;
    case 'commit':
      return checkCommit(rest);
    case 'push':
      return checkPush(rest, ctx.cwd, ctx.deps);
    case 'fetch':
      // An allowlist: pull refs, globs, refspecs and SHAs can bring in code by strangers (fork PRs).
      if (rest.length === 0 || (rest[0] === 'origin' && rest.slice(1).every(isBranchName))) return ALLOW;
      return deny(`git fetch only as git fetch [origin [branch …]], with plain branch names; ${PR_CODE}`);
    case 'merge': {
      const ok = rest.filter((a) => a !== '--no-edit');
      return ok.length === 1 && ['origin/main', 'main'].includes(ok[0]) ? ALLOW : deny('git merge only origin/main or main, optionally with --no-edit.');
    }
    case 'checkout':
      return rest[0] === '-b' && CLAUDE_BRANCH.test(rest[1] ?? '') && rest.length <= 3 && (rest[2] === undefined || START_POINT.test(rest[2]))
        ? ALLOW
        : deny('git checkout only as checkout -b claude/… [start]; use git switch or git restore otherwise.');
    case 'switch':
      if (rest[0] === '-c') {
        return CLAUDE_BRANCH.test(rest[1] ?? '') && rest.length <= 3 && (rest[2] === undefined || START_POINT.test(rest[2])) ? ALLOW : deny('git switch -c only creates claude/… branches.');
      }
      return rest.length === 1 && START_POINT.test(rest[0]) ? ALLOW : deny('git switch takes one branch name.');
    case 'branch':
      if (rest.length === 0 || rest.every((a) => /^(-a|-r|-v|-vv|--list|--show-current|--all|--remotes)$/.test(a))) return ALLOW;
      return rest[0] === '-d' && rest.length > 1 && rest.slice(1).every((b) => CLAUDE_BRANCH.test(b)) ? ALLOW : deny('git branch only lists or deletes claude/… branches (-d).');
    case 'restore':
      return checkGitPaths(sub, rest, ['--staged', '--worktree', '-S', '-W'], ['--source', '-s'], ctx);
    case 'rm':
      return checkGitPaths(sub, rest, ['-r', '--cached', '-f', '-q', '--quiet'], [], ctx);
    case 'mv':
      return checkGitPaths(sub, rest, ['-f', '-v', '-k'], [], ctx);
    case 'stash': {
      const [verb, ...more] = rest;
      if (verb === 'list') return ALLOW;
      if ((verb === 'apply' || verb === 'drop') && more.length <= 1) return ALLOW;
      if (verb === 'push' && more.length === 2 && more[0] === '-m') return ALLOW;
      return deny('git stash only as push -m <msg>, list, apply, drop.');
    }
    default:
      return deny(`git ${sub} ${NOT_ALLOWED}.`);
  }
}

/** @param {string[]} args @returns {Verdict} */
function checkCommit(args) {
  for (let i = 0; i < args.length; i += 1) {
    if (args[i] === '-a') continue;
    if (['-m', '-F', '-am'].includes(args[i]) && args[i + 1] !== undefined) {
      i += 1;
      continue;
    }
    return deny(`git commit ${args[i]} is not allowed (only -m <msg>, -F <file>, -a).`);
  }
  return ALLOW;
}

/** git restore/rm/mv: every path checked, the project root counts as protected. */
/** @param {string} sub @param {string[]} args @param {string[]} flags @param {string[]} valued @param {Ctx} ctx @returns {Verdict} */
function checkGitPaths(sub, args, flags, valued, ctx) {
  /** @type {string[]} */
  const paths = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === '--') paths.push(...args.slice(i + 1));
    if (a === '--') break;
    if (valued.includes(a)) i += 1;
    else if (valued.some((v) => v.startsWith('--') && a.startsWith(`${v}=`))) continue;
    else if (a.startsWith('-')) {
      if (!flags.includes(a)) return deny(`git ${sub} ${a} is not allowed.`);
    } else paths.push(a);
  }
  if (paths.length === 0) return deny(`git ${sub} needs a path.`);
  const checks = sub === 'mv' ? [...paths, ...paths.slice(0, -1).map((s) => path.posix.join(paths.at(-1) ?? '', path.posix.basename(s)))] : paths;
  for (const p of checks) {
    const problem = pathProblem(p, ctx, true);
    if (problem) return deny(problem);
  }
  return ALLOW;
}

const PUSH_LONG_OPTIONS = new Set([
  '--set-upstream', '--verbose', '--quiet', '--progress', '--no-progress', '--no-verify', '--verify',
  '--dry-run', '--porcelain', '--atomic', '--no-atomic', '--push-option', '--repo', '--ipv4', '--ipv6',
]);

/**
 * Destinations must be branches: `HEAD`, `HEAD:claude/…`, `…:refs/heads/claude/…`, or a bare
 * `claude/…` that is the current branch (a bare name could also be a tag).
 * @param {string[]} args @param {string} dir @param {Deps} deps @returns {Verdict}
 */
function checkPush(args, dir, deps) {
  /** @type {string[]} */
  const positional = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === '--') {
      positional.push(...args.slice(i + 1));
      break;
    }
    if (a.startsWith('--')) {
      const name = a.split('=')[0];
      if (!PUSH_LONG_OPTIONS.has(name)) return deny(`git push ${name} is not allowed: push one claude/… branch, never force or tags.`);
      if ((name === '--push-option' || name === '--repo') && !a.includes('=')) i += 1;
      continue;
    }
    if (a === '-o') {
      i += 1;
      continue;
    }
    if (a.startsWith('-') && a.length > 1) {
      if (!/^-([uvqn46]+|o.+)$/.test(a)) return deny(`git push ${a} is not allowed (no force, no delete).`);
      continue;
    }
    positional.push(a);
  }
  const refspecs = positional.slice(1);
  /** @type {string | null | undefined} */
  let current;
  const branch = () => {
    if (current === undefined) {
      try {
        current = deps.currentBranch(dir);
      } catch {
        current = null;
      }
    }
    return current;
  };
  const noBranch = 'could not read the current branch; push with HEAD:refs/heads/claude/….';
  if (refspecs.length === 0) refspecs.push('HEAD');
  for (const spec of refspecs) {
    if (spec.startsWith('+')) return deny('force refspecs (+…) are not allowed.');
    if (spec.startsWith(':')) return deny('deleting remote branches is not allowed.');
    if (/[{}*?[\]~^]/.test(spec)) return deny(`spell the refspec "${spec}" out literally.`);
    const colon = spec.indexOf(':');
    const src = colon < 0 ? spec : spec.slice(0, colon);
    const dst = colon < 0 ? null : spec.slice(colon + 1);
    if (dst !== null && dst.startsWith('refs/heads/claude/')) continue;
    if (dst !== null && (src === 'HEAD' || src === '@') && dst.startsWith('claude/')) continue;
    if (dst === null && (src === 'HEAD' || src === '@' || src === branch() || src === `refs/heads/${branch()}`)) {
      const name = branch();
      if (name === null) return deny(noBranch);
      if (name.startsWith('claude/')) continue;
      return deny(`the current branch "${name}" is no claude/… branch; agents push only claude/… branches.`);
    }
    if (dst === null && src.startsWith('refs/heads/claude/')) continue;
    return deny(`agents push only claude/… branches: use HEAD, HEAD:claude/… or refs/heads/claude/…, not "${spec}".`);
  }
  return ALLOW;
}

// ---------------------------------------------------------------------------------------------
// gh
// ---------------------------------------------------------------------------------------------

/** gh groups and the subcommands agents may run (null: any). */
const GH_ALLOWED = {
  auth: ['status'],
  label: ['list', 'create', 'edit'],
  release: ['list', 'download'],
  workflow: ['list', 'view'],
  secret: ['list'],
  variable: ['list', 'get'],
  cache: ['list'],
  extension: ['list'],
  alias: ['list'],
  config: ['list'],
  'ssh-key': ['list'],
  'gpg-key': ['list'],
  browse: null,
  help: null,
  version: null,
  completion: null,
};

/** @param {string[]} args @param {Ctx} ctx @returns {Verdict} */
function checkGh(args, ctx) {
  const i = args.findIndex((a) => !a.startsWith('-'));
  if (i < 0) return ALLOW;
  if (args.some((a) => HAS_EXPANSION.test(a))) return deny('write gh commands without $ or backticks; put text into a file (--body-file).');
  const group = args[i];
  const sub = args[i + 1] ?? '';
  const rest = args.slice(i + 1);
  if (group === 'api') return checkApi(rest, ctx);
  if ((group === 'issue' || group === 'pr') && ['view', 'list', 'status'].includes(sub)) return deny(READ_VIA_GH_READ);
  if (group === 'search' && ['issues', 'prs'].includes(sub)) return deny(READ_VIA_GH_READ);
  if (group === 'status') return deny(READ_VIA_GH_READ);
  if (group === 'pr' && sub === 'merge') return deny(NO_MERGE);
  if (group === 'pr' && sub === 'review') return deny('agents never post GitHub reviews; report to the orchestrator and comment on the issue.');
  if (group === 'pr' && sub === 'diff') return deny(`${USE_REST_TOOLS} Read the diff with node .claude/harness/bin/gh-read.mjs diff <n>.`);
  if (group === 'pr' && sub === 'checks') return deny(`${USE_REST_TOOLS} Read CI with node .claude/harness/bin/gh-read.mjs checks <n>.`);
  if (group === 'run' || ((group === 'issue' || group === 'pr') && PORCELAIN_WRITES.has(sub))) return deny(USE_REST_TOOLS);
  if (group === 'auth' && (sub !== 'status' || rest.some((a) => /^--show-token(=|$)/.test(a) || /^-[^-]*t/.test(a)))) {
    return deny(`gh auth ${sub} is not allowed (credentials).`);
  }
  if (!Object.hasOwn(GH_ALLOWED, group)) return deny(`gh ${group} is not allowed for agents.`);
  const allowed = GH_ALLOWED[/** @type {keyof typeof GH_ALLOWED} */ (group)];
  if (allowed && !allowed.includes(sub)) return deny(`gh ${group} ${sub} is not allowed for agents (settings, releases, secrets, text by others).`);
  if (rest.some((a) => longOption(a, ['--repo']) || shortCluster(a, 'R') || REPO_URL.test(a))) {
    return deny(`gh ${group} ${sub} works only on the origin repository: no -R/--repo, no URLs.`);
  }
  if (group === 'label' && sub === 'edit' && rest.some((a) => FOUNDER_LABEL.test(a))) return deny(FOUNDER_CONTROL);
  return ALLOW;
}

const REPO_URL = /:\/\/|github\.com[/:]/i;

const API_METHODS = new Set(['GET', 'POST', 'PATCH', 'PUT', 'DELETE']);
/** @type {Record<string, string>} */
const API_FIELD_FLAGS = { '-f': 'f', '--raw-field': 'f', '-F': 'F', '--field': 'F' };
const API_CANONICAL = 'canonical gh api form: gh api <endpoint> [-X METHOD] [-f key=value] [-F key=value] [--jq expr] [-H "Accept: …"], every option and its value as two separate words';

/**
 * Parses only the canonical gh api form (F1); any other spelling is an error.
 * @param {string[]} args
 */
function parseApi(args) {
  /** @type {string | null} */
  let method = null;
  /** @type {string | null} */
  let jq = null;
  /** @type {string[]} */
  const positional = [];
  /** @type {{ flag: string, key: string, value: string }[]} */
  const fields = [];
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (!a.startsWith('-')) {
      positional.push(a);
      continue;
    }
    const value = args[i + 1];
    if (value === undefined) return { error: `${a} needs a value` };
    i += 1;
    if (a === '-X' || a === '--method') {
      if (!API_METHODS.has(value)) return { error: `method must be one of GET, POST, PATCH, PUT, DELETE, not "${value}"` };
      method = value;
    } else if (Object.hasOwn(API_FIELD_FLAGS, a)) {
      const eq = value.indexOf('=');
      const key = eq < 0 ? value : value.slice(0, eq);
      if (eq < 0 || !/^[a-z_[\]]+$/.test(key)) return { error: `field "${value}" must be key=value with a plain key` };
      fields.push({ flag: API_FIELD_FLAGS[a], key, value: value.slice(eq + 1) });
    } else if (a === '--jq' || a === '-q') jq = value;
    else if (a === '-H') {
      if (!/^Accept:\s*\S/i.test(value)) return { error: 'only an Accept header is allowed' };
    } else return { error: `${a} is not allowed${a === '--paginate' ? ' (page with ?page=N)' : ''}` };
  }
  return { method, jq, positional, fields };
}

const R = 'repos/[^/]+/[^/]+';
/** GET endpoints agents may read directly (F4); everything else may carry text by other people. */
const READABLE = [
  `${R}`, `${R}/milestones`,
  `${R}/milestones/\\d+`, `${R}/labels`, `${R}/contents/.+`, `${R}/branches`, `${R}/branches/.+`, `${R}/git/refs?/(heads|tags)/.+`,
].map((p) => new RegExp(`^${p}$`, 'i'));
const SETTINGS = new RegExp(`^${R}(/.+)?/(rulesets|secrets|protection|hooks|keys)(/|$)`, 'i');

/** @param {string[]} args @param {Ctx} ctx @returns {Verdict} */
function checkApi(args, ctx) {
  const parsed = parseApi(args);
  if ('error' in parsed) return deny(`${parsed.error}; ${API_CANONICAL}.`);
  const { method: explicit, jq, positional, fields } = parsed;
  if (positional.length !== 1) return deny(`gh api takes exactly one endpoint; ${API_CANONICAL}.`);
  if (positional[0].includes('#')) return deny('gh api endpoints must not contain #.');
  let decoded = positional[0];
  try {
    decoded = decodeURIComponent(positional[0]);
  } catch {
    // keep the raw text; the literal check below rejects % in the path
  }
  if (PULL_REF.test(positional[0]) || PULL_REF.test(decoded) || fields.some((f) => /^(refs\/)?pull\//i.test(f.value) || PULL_REF.test(f.value))) {
    return deny(PR_CODE);
  }
  if ((explicit ?? (fields.length > 0 ? 'POST' : 'GET')) === 'GET' && fields.some((f) => f.flag === 'F' && f.value.startsWith('@'))) {
    return deny('gh api reads never send fields from a file (-F key=@file).');
  }
  const endpoint = positional[0].replace(/^https:\/\/api\.github\.com\//i, '').replace(/^\/+/, '').split('?')[0];
  if (endpoint.endsWith('/')) return deny('gh api endpoints must not end with /.');
  const method = explicit ?? (fields.length > 0 ? 'POST' : 'GET');
  if (/^graphql$/i.test(endpoint)) return deny('gh api graphql is not allowed; use REST endpoints (and gh-read for issue/PR text).');
  const literal = endpoint.replace(/\{(owner|repo|branch)\}/g, 'x');
  if (/[%\\{}\s]|(^|\/)\.\.?(\/|$)|\/\/|:owner|:repo/.test(literal)) {
    return deny('spell the gh api endpoint out literally, without escapes or dot segments.');
  }
  if (SETTINGS.test(literal)) return deny('rulesets, secrets, branch protection, hooks and keys belong to the founder.');
  if (/(^|\/)merges?(\/|$)|(^|\/)ccr(\/|$)|auto_merge/i.test(literal)) return deny(NO_MERGE);
  if (fields.some((f) => f.key === 'body') && /\/(issues|pulls)\/\d+$/i.test(literal)) {
    return deny('agents never edit issue or PR bodies; add the revision as a new comment.');
  }
  if (method === 'GET') {
    if (/\/contents(\/|$)/i.test(literal)) {
      const query = positional[0].includes('?') ? positional[0].slice(positional[0].indexOf('?') + 1) : '';
      const keys = [...new URLSearchParams(query).keys(), ...fields.map((f) => f.key)];
      const odd = keys.find((k) => /^ref/i.test(k) && k.toLowerCase() !== 'ref');
      if (odd !== undefined) return deny(`contents reads take only the key ref, not ${odd}.`);
      const refs = [...new URLSearchParams(query)].filter(([k]) => k.toLowerCase() === 'ref').map(([, v]) => v);
      refs.push(...fields.filter((f) => f.key === 'ref').map((f) => f.value));
      if (refs.some((r) => !isBranchName(r))) return deny(`contents reads take ref only as a branch name (or no ref for the default branch); ${PR_CODE}`);
    }
    if (/^user$/i.test(literal)) return jq === '.login' ? ALLOW : deny('read the user only with --jq .login.');
    if (!READABLE.some((r) => r.test(literal))) return deny(`gh api ${endpoint} is not on the guard's read list; ${READ_VIA_GH_READ}`);
    const [, owner, name] = /^repos\/([^/]+)\/([^/]+)/i.exec(endpoint) ?? [];
    const problem = originProblem(owner, name, ctx.deps);
    return problem ? deny(`gh api reads ${problem}`) : ALLOW;
  }
  if (/\/(issues|pulls)\/comments\/\d+$|\/pulls\/\d+\/reviews\/\d+(\/|$)/i.test(literal)) {
    return deny('agents never edit or delete comments or reviews.');
  }
  if (/\/pulls\/\d+\/reviews(\/|$)/i.test(literal)) {
    return deny('agents never post GitHub reviews; report to the orchestrator and comment on issues/<n>/comments.');
  }
  if (/\/labels\/(on-hold|autopilot-stop)$/i.test(literal)) return deny(FOUNDER_CONTROL);
  if (/\/issues\/\d+\/labels$/i.test(literal) && method !== 'POST') return deny(`${FOUNDER_CONTROL} Add labels with POST issues/<n>/labels.`);
  if (/\/(issues|pulls)\/\d+$/i.test(literal) && fields.some((f) => f.key === 'title')) {
    return deny('agents never rename issues or PRs (the founder controls rely on titles such as Autopilot).');
  }
  if (/\/(issues|pulls)\/\d+$/i.test(literal) && fields.some((f) => f.key === 'state')) {
    return deny('close issues only with node .claude/harness/bin/gh-write.mjs issue-close <n> and PRs with gh-write.mjs pr-close <n> (they keep founder-controlled items open).');
  }
  if (/\/issues\/\d+$/i.test(literal) && fields.some((f) => f.key.startsWith('labels'))) return deny(`${FOUNDER_CONTROL} Add labels with POST issues/<n>/labels.`);
  if (endpoint !== literal) return deny('spell owner and repo out in gh api writes, without {owner}/{repo}.');
  let repo;
  try {
    repo = ctx.deps.repo();
  } catch {
    return deny('could not read the origin repository; gh api writes are blocked.');
  }
  const writable = new RegExp(`^repos/${repo.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}/(issues|pulls|labels|milestones)(/|$)`, 'i');
  if (!writable.test(endpoint)) return deny(`gh api writes are allowed only on issues, pulls, labels and milestones of ${repo}.`);
  for (const f of fields) {
    if (f.flag === 'F' && f.value.startsWith('@')) {
      const problem = fileProblem(f.value.slice(1), ctx);
      if (problem) return deny(problem);
    }
  }
  return ALLOW;
}

/**
 * Why `owner`/`name` is not the origin repository, or null. `{owner}` and `{repo}` stand for origin
 * (gh fills them in from the only remote; agents cannot add remotes or set a default repo).
 * @param {string | undefined} owner @param {string | undefined} name @param {Deps} deps
 */
function originProblem(owner, name, deps) {
  if (typeof owner !== 'string' || typeof name !== 'string') return 'only the origin repository; name its owner and repo.';
  if (owner === '{owner}' && name === '{repo}') return null;
  let origin;
  try {
    origin = deps.repo().toLowerCase().split('/');
  } catch {
    return 'only the origin repository, and the guard could not read origin.';
  }
  const ownerOk = owner === '{owner}' || owner.toLowerCase() === origin[0];
  const nameOk = name === '{repo}' || name.toLowerCase() === origin[1];
  return ownerOk && nameOk ? null : `only the origin repository ${origin.join('/')}, not ${owner}/${name}.`;
}

/** Why gh must not send this file, or null. @param {string} file @param {Ctx} ctx */
function fileProblem(file, ctx) {
  if (file === '' || file === '-') return 'send text from a file in the repository or the temp directory, not stdin.';
  if (file.startsWith('~')) return 'gh sends only files from the repository or the temp directory.';
  const abs = path.resolve(ctx.cwd, file);
  if (![ctx.deps.projectDir, tmpdir(), '/tmp'].some((r) => inside(r, abs) !== null)) {
    return 'gh sends only files from the repository or the temp directory.';
  }
  if (/(^|\/)(\.env[^/]*|\.git\/.*|.*\.(pem|key|p8|p12)|id_[^/]*|settings\.local\.json|\.git-credentials|\.netrc|\.npmrc|hosts\.yml)$/.test(abs)) {
    return 'gh never sends secrets, keys, .env, .git or local settings.';
  }
  return null;
}

// ---------------------------------------------------------------------------------------------
// MCP, files
// ---------------------------------------------------------------------------------------------

/** The only GitHub MCP tools agents may call: code reads, on origin only. Writes go through bin/gh-write.mjs. */
/** PR diffs and files are not here: they go through gh-read.mjs diff <n> with its author rule. */
const MCP_CODE_TOOLS = new Set(['get_file_contents']);
const MCP_WRITE = 'GitHub MCP writes are not allowed; use bin/gh-write.mjs.';
const MCP_OFF = 'MCP tools are switched off in autonomous runs; use bin/gh-read.mjs and bin/gh-write.mjs.';
const MCP_READ_SHAPE = /^(get|list|search|read)_|_read$/i;

/** An allowlist: everything but the code reads above is denied. @param {string} tool @param {Record<string, any>} toolInput @param {Deps} deps @returns {Verdict} */
function checkMcp(tool, toolInput, deps) {
  const name = (tool.split('__').pop() ?? '').toLowerCase();
  if (!MCP_CODE_TOOLS.has(name)) {
    if (MCP_READ_SHAPE.test(name)) {
      return deny(`the GitHub MCP tool ${name} is not allowed; MCP reads are limited to get_file_contents of origin; PR diffs come from gh-read.mjs diff <n>. ${READ_VIA_GH_READ}`);
    }
    return deny(MCP_WRITE);
  }
  const extra = Object.keys(toolInput).find((k) => !['owner', 'repo', 'path', 'ref'].includes(k));
  if (extra !== undefined) return deny(`get_file_contents takes only owner, repo, path and ref, not ${extra}.`);
  if (toolInput.ref !== undefined && !isBranchName(toolInput.ref)) return deny(`get_file_contents ref must be a plain branch name; ${PR_CODE}`);
  const problem = originProblem(toolInput.owner, toolInput.repo, deps);
  return problem ? deny(`GitHub MCP tools reach ${problem}`) : ALLOW;
}

/** @param {Record<string, any>} toolInput @param {Deps} deps @returns {Verdict} */
function checkFileEdit(toolInput, deps) {
  const file = toolInput.file_path ?? toolInput.notebook_path;
  if (typeof file !== 'string' || file === '') return deny('the guard could not read the file path.');
  const reason = protectedReason(path.resolve(deps.projectDir, file), deps);
  return reason ? deny(reason) : ALLOW;
}

/**
 * Read tools may read anything but the AI layer's stores and /proc (the environment of other
 * processes). Grep and Glob read recursively. @param {string} tool @param {Record<string, any>} toolInput @param {Deps} deps
 */
function checkRead(tool, toolInput, deps) {
  for (const key of ['file_path', 'path', 'notebook_path', 'pattern', 'glob']) {
    const v = toolInput[key];
    if (typeof v !== 'string' || v === '') continue;
    if (/nordbrise-harness|credentials\.json/i.test(v)) return deny('the AI layer\'s credential store and state are the founder\'s; agents read the Control Center only through node .claude/harness/bin/ai.mjs status.');
    if (key === 'pattern' && tool === 'Grep') continue;
    const abs = path.resolve(deps.projectDir, expandWord(v, deps));
    const sys = systemPathProblem(abs, deps.projectDir, deps);
    if (sys) return deny(sys);
    const store = storeProblem(abs, deps, tool === 'Grep' || tool === 'Glob' || tool === 'LS');
    if (store) return deny(store);
  }
  return ALLOW;
}

// ---------------------------------------------------------------------------------------------
// Entry points
// ---------------------------------------------------------------------------------------------

/**
 * @param {{ tool_name: string, tool_input: object, cwd?: string }} input
 * @param {Deps} deps
 * @returns {Verdict}
 */
export function decide(input, deps) {
  if (!isActive(deps.env)) return ALLOW;
  const tool = String(input?.tool_name ?? '');
  /** @type {Record<string, any>} */
  const toolInput = input?.tool_input && typeof input.tool_input === 'object' ? input.tool_input : {};
  if (tool === 'WebFetch' || tool === 'WebSearch') return deny(`${tool} is switched off in autonomous runs.`);
  if (/^(Edit|Write|NotebookEdit|MultiEdit)$/.test(tool)) return checkFileEdit(toolInput, deps);
  if (/^mcp__/i.test(tool)) {
    return /github/i.test(tool) ? checkMcp(tool, toolInput, deps) : deny(MCP_OFF);
  }
  if (/^(Read|Grep|Glob|LS|NotebookRead)$/.test(tool)) return checkRead(tool, toolInput, deps);
  if (tool !== 'Bash' && tool !== 'Monitor') return ALLOW;
  if (typeof toolInput.command !== 'string') return deny('the guard could not read the command.');
  const cwd = typeof input.cwd === 'string' && input.cwd ? input.cwd : deps.projectDir;
  return checkCommand(toolInput.command, cwd, deps);
}

/** @param {string} url @returns {string} `owner/name` */
export function repoFromUrl(url) {
  const match = /([^/:]+)\/([^/]+?)(?:\.git)?\/?$/.exec(url.trim());
  if (!match) throw new Error(`cannot read owner/name from ${url}`);
  return `${match[1]}/${match[2]}`;
}

/** Real dependencies of decide() (also used by the generic runtime's tool layer). @param {string} projectDir @returns {Deps} */
export function realDeps(projectDir) {
  /** @param {string[]} args @param {string} cwd */
  const git = (args, cwd) => execFileSync('git', args, { cwd, encoding: 'utf8', timeout: 5000 }).trim();
  return {
    env: process.env,
    projectDir,
    currentBranch: (cwd) => git(['rev-parse', '--abbrev-ref', 'HEAD'], cwd),
    repo: () => repoFromUrl(git(['remote', 'get-url', 'origin'], projectDir)),
  };
}

/**
 * The hook: reads the call from stdin, writes the reason of a block to stderr and returns the
 * exit code (0 allow, 2 block). hooks/guard-entry.mjs calls it and turns any throw into exit 2.
 * @returns {0 | 2}
 */
export function runHook() {
  if (!isActive(process.env)) return 0;
  /** @type {Verdict} */
  let verdict;
  try {
    const input = JSON.parse(readFileSync(0, 'utf8'));
    const projectDir = process.env.CLAUDE_PROJECT_DIR || (typeof input?.cwd === 'string' && input.cwd) || process.cwd();
    verdict = decide(input, realDeps(projectDir));
  } catch (error) {
    verdict = deny(`the guard could not check this call (${String(error).slice(0, 200)}); nothing ran.`);
  }
  if (verdict.allow) return 0;
  process.stderr.write(`Blocked by the harness guard: ${verdict.reason}\n`);
  return 2;
}

if (process.argv[1] && realpathSync(process.argv[1]) === fileURLToPath(import.meta.url)) process.exit(runHook());
