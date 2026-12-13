#!/usr/bin/env node
// @ts-check
/**
 * PreToolUse guard for Bash, Monitor and GitHub MCP tools (CLAUDE.md → "Guardrails").
 *
 * Blocks: pushes to anything but `claude/…` branches, force-pushes, tag pushes, `gh` commands
 * that change releases, repository settings, secrets, workflows or rulesets, `gh api` writes
 * outside issues, pulls, labels and milestones of this repository, edits and deletes of comments
 * and reviews, approvals, credential reads, and every merge except
 *
 *   gh api -X PUT repos/nordbriselabs/open-clubmanager/pulls/<n>/merge -f merge_method=squash -f sha=<sha>
 *
 * as a command of its own, from the main session of a cloud run, for a team PR that changes no
 * founder path, carries no hold label, has green CI and is not stopped by `autopilot-stop`.
 *
 * It protects against accidents and is not a security boundary: the ruleset on `main` and
 * `.github/CODEOWNERS` are. Exit code 2 blocks the call and shows stderr to the agent.
 * Tests: `node --test .claude/hooks/`.
 */
import { execFileSync } from 'node:child_process';
import { readFileSync, realpathSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export const REPO = 'nordbriselabs/open-clubmanager';
const FOUNDER_PATHS = [
  /^CLAUDE\.md$/,
  /(^|\/)CLAUDE\.md$/,
  /^\.claude\//,
  /^\.github\//,
  /^scripts\/guard\//,
  /^LICENSE/,
  /^NOTICE/,
  /^licenses\//,
  /^src-tauri\/tauri\.conf\.json$/,
];
const HOLD_LABELS = ['on-hold', 'needs-decision'];
/** Authors whose PRs the team may merge, with the head branch prefix each must use. */
const MERGEABLE_AUTHORS = { 'nordbrise-agent': 'claude/', 'dependabot[bot]': 'dependabot/' };
const GOOD_CONCLUSIONS = new Set(['success', 'neutral', 'skipped']);

/** Words without which a shell command cannot do anything this guard blocks. */
const GUARDED_WORDS = /\b(git|gh|curl|wget|http|https)\b|api\.github\.com|credential/;

/** @typedef {{ allow: true } | { allow: false, reason: string }} Verdict */
/**
 * @typedef {object} Deps
 * @property {Record<string, string | undefined>} env
 * @property {string} projectDir
 * @property {(cwd: string) => string} currentBranch
 * @property {(endpoint: string) => any} ghJson
 * @property {(file: string) => string} readFile
 * @property {(file: string) => string} realPath
 */

/** @type {Verdict} */
const ALLOW = { allow: true };
/** @param {string} reason @returns {Verdict} */
const deny = (reason) => ({ allow: false, reason });

// ---------------------------------------------------------------------------------------------
// Shell parsing
// ---------------------------------------------------------------------------------------------

/**
 * Splits a command into segments (at unquoted `&&`, `||`, `;`, `|`, `&`, newlines) of words,
 * with quotes removed. `raw` keeps the segment text to look for `$` and backticks.
 * @param {string} command
 * @returns {{ words: string[], raw: string }[]}
 */
export function splitCommand(command) {
  const text = command.replace(/\\\n/g, '');
  /** @type {{ words: string[], raw: string }[]} */
  const segments = [];
  /** @type {string[]} */
  let words = [];
  let word = '';
  let inWord = false;
  let raw = '';
  /** @type {string | null} */
  let quote = null;
  const endWord = () => {
    if (inWord) words.push(word);
    word = '';
    inWord = false;
  };
  const endSegment = () => {
    endWord();
    if (words.length > 0) segments.push({ words, raw: raw.trim() });
    words = [];
    raw = '';
  };
  for (let i = 0; i < text.length; i += 1) {
    const c = text[i];
    if (quote) {
      raw += c;
      if (c === quote) quote = null;
      else if (c === '\\' && quote === '"' && i + 1 < text.length) {
        word += text[i + 1];
        raw += text[i + 1];
        i += 1;
      } else word += c;
      continue;
    }
    if (c === "'" || c === '"') {
      quote = c;
      inWord = true;
      raw += c;
      continue;
    }
    if (c === '\\' && i + 1 < text.length) {
      word += text[i + 1];
      raw += c + text[i + 1];
      inWord = true;
      i += 1;
      continue;
    }
    const redirect = c === '&' && (text[i - 1] === '>' || text[i + 1] === '>');
    if (!redirect && (c === '\n' || c === ';' || c === '|' || c === '&')) {
      endSegment();
      continue;
    }
    if (c === ' ' || c === '\t') {
      endWord();
      raw += c;
      continue;
    }
    word += c;
    inWord = true;
    raw += c;
  }
  endSegment();
  return segments;
}

const WRAPPERS = new Set(['env', 'command', 'sudo', 'nice', 'nohup', 'time', 'exec', 'builtin']);
const SHELLS = new Set(['bash', 'sh', 'zsh', 'dash', 'eval', 'source', '.', 'xargs', 'parallel']);

/** `2>&1`, `>file`, `&>log`, `<in`: a redirection, with its target attached or in the next word. */
const REDIRECTION = /^(\d*|&)(>>?|<<?|>&|<&|>\|)(.*)$/;

/** Drops redirections and their targets, which the shell does not pass as arguments. @param {string[]} words */
function stripRedirections(words) {
  /** @type {string[]} */
  const kept = [];
  for (let i = 0; i < words.length; i += 1) {
    const match = REDIRECTION.exec(words[i]);
    if (!match) kept.push(words[i]);
    else if (match[3] === '') i += 1; // the target is the next word
  }
  return kept;
}

/** Drops `VAR=value` prefixes and wrappers such as `env` or `timeout 30`. @param {string[]} words */
function stripPrefixes(words) {
  let i = 0;
  while (i < words.length) {
    const w = words[i];
    if (/^[A-Za-z_][A-Za-z0-9_]*=/.test(w)) i += 1;
    else if (WRAPPERS.has(path.basename(w))) i += 1;
    else if (path.basename(w) === 'timeout') {
      i += 1;
      while (i < words.length && /^-/.test(words[i])) i += 1;
      i += 1; // the duration
    } else break;
  }
  return words.slice(i);
}

// ---------------------------------------------------------------------------------------------
// git
// ---------------------------------------------------------------------------------------------

const GIT_OPTIONS_WITH_VALUE = new Set(['-C', '-c', '--git-dir', '--work-tree', '--namespace']);

/** @param {string[]} args @param {string} raw @param {string} cwd @param {Deps} deps @returns {Verdict} */
function checkGit(args, raw, cwd, deps) {
  let i = 0;
  let dir = cwd;
  while (i < args.length && args[i].startsWith('-')) {
    if (args[i] === '-C' && i + 1 < args.length) dir = path.resolve(cwd, args[i + 1]);
    if (GIT_OPTIONS_WITH_VALUE.has(args[i])) i += 2;
    else i += 1;
  }
  const sub = args[i];
  if (sub === 'credential' || sub === 'credential-store' || sub === 'credential-cache') {
    return deny('git credential commands print credentials.');
  }
  if (sub === 'send-pack') return deny('use git push to a claude/… branch instead of send-pack.');
  if (sub !== 'push') return ALLOW;
  return checkPush(args.slice(i + 1), raw, dir, deps);
}

const PUSH_OPTIONS_WITH_VALUE = new Set(['-o', '--push-option', '--repo']);

/** @param {string[]} args @param {string} raw @param {string} dir @param {Deps} deps @returns {Verdict} */
function checkPush(args, raw, dir, deps) {
  if (/[$`]/.test(raw)) {
    return deny('write git push without $ or backticks, with the branch spelled out.');
  }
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
      if (
        /^--(force|force-with-lease|force-if-includes|mirror|all|branches|tags|follow-tags|delete|prune|receive-pack|exec)$/.test(
          name,
        )
      ) {
        return deny(`git push ${name} is not allowed: push one claude/… branch, never force.`);
      }
      if (PUSH_OPTIONS_WITH_VALUE.has(name) && !a.includes('=')) i += 1;
      continue;
    }
    if (a.startsWith('-') && a.length > 1) {
      if (/[fd]/.test(a.slice(1))) return deny('git push -f / -d is not allowed.');
      if (PUSH_OPTIONS_WITH_VALUE.has(a)) i += 1;
      continue;
    }
    positional.push(a);
  }
  const refspecs = positional.slice(1);
  if (refspecs.length === 0) {
    let branch;
    try {
      branch = deps.currentBranch(dir);
    } catch {
      return deny('could not read the current branch; name the claude/… branch explicitly.');
    }
    return branch.startsWith('claude/')
      ? ALLOW
      : deny(`the current branch "${branch}" is no claude/… branch; agents push only claude/… branches.`);
  }
  for (const spec of refspecs) {
    if (spec.startsWith('+')) return deny('force refspecs (+…) are not allowed.');
    if (spec.startsWith(':')) return deny('deleting remote branches with git push is not allowed.');
    let [src, dst] = spec.includes(':') ? spec.split(':', 2) : [spec, spec];
    if (dst === 'HEAD' || (src === 'HEAD' && !spec.includes(':'))) {
      try {
        dst = deps.currentBranch(dir);
      } catch {
        return deny('could not read the current branch; name the claude/… branch explicitly.');
      }
    }
    dst = dst.replace(/^refs\/heads\//, '');
    if (dst.startsWith('refs/')) return deny(`pushing ${dst} is not allowed (tags and other refs are the founder's).`);
    if (!dst.startsWith('claude/')) return deny(`agents push only claude/… branches, not "${dst}".`);
  }
  return ALLOW;
}

// ---------------------------------------------------------------------------------------------
// gh
// ---------------------------------------------------------------------------------------------

/** gh command groups that change settings; only the listed subcommands are allowed. */
const GH_GROUPS = {
  release: ['list', 'view', 'download'],
  repo: ['view', 'list', 'clone'],
  secret: ['list'],
  variable: ['list', 'get'],
  workflow: ['list', 'view'],
  run: ['list', 'view', 'watch', 'download'],
  ruleset: ['list', 'view', 'check'],
  cache: ['list'],
  extension: ['list', 'search', 'browse'],
  alias: ['list'],
  gist: ['list', 'view'],
  'ssh-key': ['list'],
  'gpg-key': ['list'],
  config: ['get', 'list'],
  org: ['list'],
  codespace: [],
  attestation: ['verify', 'download'],
  label: ['list', 'create', 'edit', 'clone'],
};

/** @param {string[]} args @param {string} raw @param {{ only: boolean, input: any }} ctx @param {Deps} deps @returns {Verdict} */
function checkGh(args, raw, ctx, deps) {
  const i = args.findIndex((a) => !a.startsWith('-'));
  if (i < 0) return ALLOW;
  const group = args[i];
  const sub = args[i + 1];
  const rest = args.slice(i + 1);
  if (group === 'api') return checkApi(rest, raw, ctx, deps);
  if (group === 'auth') {
    if (sub === 'status' && !rest.some((a) => /^(-t|--show-token)$/.test(a))) return ALLOW;
    return deny(`gh auth ${sub ?? ''} is not allowed (credentials).`);
  }
  if (group === 'pr') {
    if (sub === 'merge') return deny(`merge only with the gh api form in CLAUDE.md → "Merging".`);
    if (sub === 'review' && rest.some((a) => /^(-a|--approve)$/.test(a))) {
      return deny('agents never approve pull requests.');
    }
    return ALLOW;
  }
  if (group in GH_GROUPS) {
    const allowed = GH_GROUPS[/** @type {keyof typeof GH_GROUPS} */ (group)];
    if (sub && allowed.includes(sub)) return ALLOW;
    return deny(`gh ${group} ${sub ?? ''} changes settings or releases; that is the founder's.`);
  }
  return ALLOW;
}

const API_OPTIONS_WITH_VALUE = new Set([
  '-X', '--method', '-f', '--raw-field', '-F', '--field', '-H', '--header', '--input',
  '-q', '--jq', '-t', '--template', '--cache', '--hostname', '-p', '--preview',
]);
const FIELD_OPTIONS = new Set(['-f', '--raw-field', '-F', '--field']);

/**
 * @param {string[]} args
 * @returns {{ method: string | null, endpoint: string | null, fields: { flag: string, key: string, value: string }[], input: string | null }}
 */
export function parseApi(args) {
  /** @type {string | null} */
  let method = null;
  /** @type {string | null} */
  let endpoint = null;
  /** @type {string | null} */
  let input = null;
  /** @type {{ flag: string, key: string, value: string }[]} */
  const fields = [];
  for (let i = 0; i < args.length; i += 1) {
    let a = args[i];
    /** @type {string | undefined} */
    let value;
    if (a.startsWith('--') && a.includes('=')) {
      value = a.slice(a.indexOf('=') + 1);
      a = a.slice(0, a.indexOf('='));
    } else if (/^-[XfFHqtp]./.test(a)) {
      value = a.slice(2);
      a = a.slice(0, 2);
    }
    if (API_OPTIONS_WITH_VALUE.has(a)) {
      if (value === undefined) {
        value = args[i + 1] ?? '';
        i += 1;
      }
      if (a === '-X' || a === '--method') method = value.toUpperCase();
      else if (a === '--input') input = value;
      else if (FIELD_OPTIONS.has(a)) {
        const eq = value.indexOf('=');
        fields.push({ flag: a, key: eq < 0 ? value : value.slice(0, eq), value: eq < 0 ? '' : value.slice(eq + 1) });
      }
      continue;
    }
    if (a.startsWith('-')) continue;
    if (endpoint === null) endpoint = a;
  }
  return { method, endpoint, fields, input };
}

const WRITABLE = new RegExp(`^repos/${REPO}/(issues|pulls|labels|milestones)(/|$)`);
const MERGE = new RegExp(`^repos/${REPO}/pulls/(\\d+)/merge$`);

/** @param {string[]} args @param {string} raw @param {{ only: boolean, input: any }} ctx @param {Deps} deps @returns {Verdict} */
function checkApi(args, raw, ctx, deps) {
  const { method: explicit, endpoint: rawEndpoint, fields, input } = parseApi(args);
  if (rawEndpoint === null) return ALLOW;
  const endpoint = rawEndpoint.replace(/^https:\/\/api\.github\.com\//, '').replace(/^\//, '').split('?')[0];
  const method = explicit ?? (fields.length > 0 || input !== null ? 'POST' : 'GET');

  if (endpoint === 'graphql') {
    const text = fields.map((f) => f.value).join(' ') + (input ? safeRead(input, deps) : '');
    return /\bmutation\b/i.test(text) ? deny('GraphQL mutations are not allowed; use the REST endpoints.') : ALLOW;
  }
  if (method === 'GET' || method === 'HEAD') return ALLOW;

  if (/[$`]/.test(raw)) return deny('write gh api writes without $ or backticks; put text into a file and use -F body=@file.');
  if (/[{}%\\;]|(^|\/)\.\.?(\/|$)|:owner|:repo/.test(endpoint)) {
    return deny(`spell the endpoint out literally (repos/${REPO}/…), without placeholders or escapes.`);
  }
  const merge = MERGE.exec(endpoint);
  if (merge) return checkMerge(Number(merge[1]), method, fields, input, ctx, deps);
  if (!WRITABLE.test(endpoint)) {
    return deny(`gh api writes are allowed only on issues, pulls, labels and milestones of ${REPO}.`);
  }
  if (/\/(issues|pulls)\/comments\/\d+$/.test(endpoint) && method !== 'POST') {
    return deny('agents never edit or delete comments.');
  }
  if (/\/pulls\/\d+\/reviews\/\d+(\/dismissals)?$/.test(endpoint) && method !== 'POST') {
    return deny('agents never edit, delete or dismiss reviews.');
  }
  for (const f of fields) {
    if (f.key === 'event' && /^approve$/i.test(f.value)) return deny('agents never approve pull requests.');
    if (f.flag === '-F' || f.flag === '--field') {
      if (f.value.startsWith('@')) {
        const problem = fileProblem(f.value.slice(1), deps);
        if (problem) return deny(problem);
      }
    }
  }
  if (input !== null) {
    const problem = fileProblem(input, deps);
    if (problem) return deny(problem);
    if (/"event"\s*:\s*"approve"/i.test(safeRead(input, deps))) return deny('agents never approve pull requests.');
  }
  return ALLOW;
}

/** @param {string} file @param {Deps} deps */
function safeRead(file, deps) {
  try {
    return deps.readFile(file);
  } catch {
    return '';
  }
}

/** Why gh api must not send this file, or null. @param {string} file @param {Deps} deps */
function fileProblem(file, deps) {
  if (file === '-' || file === '') return 'send request bodies from a file in the repository or the temp directory, not stdin.';
  let real;
  try {
    real = deps.realPath(path.resolve(deps.projectDir, file));
  } catch {
    return `cannot read ${file}.`;
  }
  const roots = [deps.projectDir, tmpdir(), '/tmp'].map((r) => {
    try {
      return deps.realPath(r);
    } catch {
      return r;
    }
  });
  if (!roots.some((r) => real === r || real.startsWith(r + path.sep))) {
    return 'gh api sends only files from the repository or the temp directory.';
  }
  if (/(^|\/)(\.env[^/]*|\.git\/.*|.*\.(pem|key|p8|p12)|settings\.local\.json|\.git-credentials)$/.test(real)) {
    return 'gh api never sends secrets, keys, .env, .git or local settings.';
  }
  return null;
}

/**
 * @param {number} number @param {string} method
 * @param {{ flag: string, key: string, value: string }[]} fields @param {string | null} input
 * @param {{ only: boolean, input: any }} ctx @param {Deps} deps @returns {Verdict}
 */
function checkMerge(number, method, fields, input, ctx, deps) {
  const form = `gh api -X PUT repos/${REPO}/pulls/<n>/merge -f merge_method=squash -f sha=<head sha>`;
  if (method !== 'PUT' || input !== null) return deny(`merge only with exactly: ${form}`);
  if (!ctx.only) return deny('run the merge as a command of its own, not chained with others.');
  const byKey = new Map(fields.map((f) => [f.key, f]));
  if (fields.length !== byKey.size) return deny(`merge only with exactly: ${form}`);
  for (const f of fields) {
    if (!['merge_method', 'sha', 'commit_title', 'commit_message'].includes(f.key)) return deny(`unexpected merge field ${f.key}.`);
    if (f.value.startsWith('@')) return deny('merge fields are plain text, not files.');
  }
  if (byKey.get('merge_method')?.value !== 'squash') return deny('only squash merges.');
  const sha = byKey.get('sha')?.value ?? '';
  if (!/^[0-9a-f]{40}$/.test(sha)) return deny('pin the merge to the full 40-character head SHA (-f sha=…).');
  if (deps.env.CLAUDE_CODE_REMOTE !== 'true') return deny('only cloud runs merge; local sessions leave the merge to the founder.');
  if (typeof ctx.input?.agent_id === 'string' && ctx.input.agent_id !== '') {
    return deny('only the orchestrator (main session) merges, never a subagent.');
  }
  try {
    const reason = pullRequestProblem(number, sha, deps);
    return reason ? deny(`PR #${number} is not mergeable by the team: ${reason}`) : ALLOW;
  } catch (error) {
    return deny(`could not check PR #${number} (${String(error).slice(0, 200)}); nothing was merged. Try again in a later run.`);
  }
}

/** @param {string} file */
export const isFounderPath = (file) => FOUNDER_PATHS.some((p) => p.test(file));

/** Why the team may not merge this PR, or null. Throws when GitHub cannot be read. */
/** @param {number} number @param {string} sha @param {Deps} deps @returns {string | null} */
export function pullRequestProblem(number, sha, deps) {
  const base = `repos/${REPO}`;
  const pr = deps.ghJson(`${base}/pulls/${number}`);
  if (pr.state !== 'open') return 'it is not open.';
  if (pr.base?.ref !== 'main') return 'its base is not main.';
  if (pr.head?.repo?.full_name !== REPO) return 'its head is not in this repository.';
  if (pr.head?.sha !== sha) return 'the given SHA is not its current head; review the new head first.';
  const author = pr.user?.login ?? '';
  const prefix = MERGEABLE_AUTHORS[/** @type {keyof typeof MERGEABLE_AUTHORS} */ (author)];
  if (!prefix) return `its author ${author} is not the team.`;
  if (!String(pr.head?.ref ?? '').startsWith(prefix)) return `its branch is not ${prefix}….`;
  const labels = (pr.labels ?? []).map((/** @type {any} */ l) => l.name);
  const held = labels.find((/** @type {string} */ l) => HOLD_LABELS.includes(l));
  if (held) return `it is labelled ${held}.`;

  const stopped = deps.ghJson(`${base}/issues?labels=autopilot-stop&state=open&per_page=1`);
  if (Array.isArray(stopped) && stopped.length > 0) return 'autopilot-stop is set.';

  for (const match of String(pr.body ?? '').matchAll(/\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\s+#(\d+)/gi)) {
    const issue = deps.ghJson(`${base}/issues/${match[1]}`);
    const issueHeld = (issue.labels ?? []).map((/** @type {any} */ l) => l.name).find((/** @type {string} */ l) => HOLD_LABELS.includes(l));
    if (issueHeld) return `the issue #${match[1]} it closes is labelled ${issueHeld}.`;
  }

  for (let page = 1; page <= 30; page += 1) {
    const files = deps.ghJson(`${base}/pulls/${number}/files?per_page=100&page=${page}`);
    if (!Array.isArray(files)) throw new Error('unexpected file list');
    for (const f of files) {
      for (const name of [f.filename, f.previous_filename].filter(Boolean)) {
        if (isFounderPath(name)) return `it changes the founder path ${name}; it waits for the founder's merge.`;
      }
    }
    if (files.length < 100) break;
    if (page === 30) return 'it changes too many files to check.';
  }

  const runs = deps.ghJson(`${base}/commits/${sha}/check-runs?per_page=100`);
  const list = runs.check_runs ?? [];
  if (list.length === 0) return 'no CI ran on its head.';
  if ((runs.total_count ?? list.length) > list.length) return 'too many check runs to verify.';
  const bad = list.find((/** @type {any} */ r) => r.status !== 'completed' || !GOOD_CONCLUSIONS.has(r.conclusion));
  if (bad) return `CI is not green (${bad.name}: ${bad.conclusion ?? bad.status}).`;
  const status = deps.ghJson(`${base}/commits/${sha}/status`);
  if ((status.total_count ?? 0) > 0 && status.state !== 'success') return `a commit status is ${status.state}.`;
  return null;
}

// ---------------------------------------------------------------------------------------------
// Entry points
// ---------------------------------------------------------------------------------------------

const MCP_BLOCKED =
  /merge|push_files|create_or_update_file|delete_file|create_branch|update_ref|release|tag|secret|ruleset|protection|workflow|repositor|fork|collaborator|hook|team|org|dismiss|minimize|(update|delete|edit)_\w*comment|comment\w*_(update|delete|edit)/i;

/** @param {any} input @param {Deps} deps @returns {Verdict} */
export function checkCall(input, deps) {
  const tool = String(input?.tool_name ?? '');
  const toolInput = input?.tool_input && typeof input.tool_input === 'object' ? input.tool_input : {};
  if (tool.startsWith('mcp__')) {
    if (!/github/i.test(tool)) return ALLOW;
    const name = tool.split('__').pop() ?? '';
    if (MCP_BLOCKED.test(name)) return deny(`the GitHub MCP tool ${name} is not allowed; see CLAUDE.md → "Guardrails".`);
    if (/"event"\s*:\s*"approve"/i.test(JSON.stringify(toolInput))) return deny('agents never approve pull requests.');
    return ALLOW;
  }
  if (tool !== 'Bash' && tool !== 'Monitor') return ALLOW;
  const command = typeof toolInput.command === 'string' ? toolInput.command : '';
  if (!GUARDED_WORDS.test(command.replace(/\\\n/g, '').replace(/['"\\]/g, '').toLowerCase())) return ALLOW;

  const cwd = typeof input.cwd === 'string' && input.cwd ? input.cwd : deps.projectDir;
  const segments = splitCommand(command);
  for (const { words: allWords, raw } of segments) {
    const words = stripPrefixes(stripRedirections(allWords));
    if (words.length === 0) continue;
    const name = path.basename(words[0]);
    const args = words.slice(1);
    /** @type {Verdict} */
    let verdict = ALLOW;
    if (name === 'git') verdict = checkGit(args, raw, cwd, deps);
    else if (name === 'gh') verdict = checkGh(args, raw, { only: segments.length === 1, input }, deps);
    else if (SHELLS.has(name)) {
      const inner = args.join(' ');
      if (/\b(git\s+push|gh\s|gh$|merge|credential|api\.github\.com)/.test(inner)) {
        verdict = deny(`run git and gh directly, not through ${name}, so the guard can check them.`);
      }
    } else if (/^(curl|wget|http|https|xh)$/.test(name) && /api\.github\.com|github\.com\/.*\/(merge|releases|git\/refs)/.test(raw)) {
      verdict = deny('use gh api for GitHub, not curl or wget.');
    }
    if (!verdict.allow) return verdict;
  }
  return ALLOW;
}

/** @returns {Deps} */
function realDeps() {
  return {
    env: process.env,
    projectDir: process.env.CLAUDE_PROJECT_DIR || fileURLToPath(new URL('../..', import.meta.url)),
    currentBranch: (cwd) =>
      execFileSync('git', ['rev-parse', '--abbrev-ref', 'HEAD'], { cwd, encoding: 'utf8', timeout: 5000 }).trim(),
    ghJson: (endpoint) =>
      JSON.parse(
        execFileSync('gh', ['api', endpoint], {
          encoding: 'utf8',
          timeout: 20000,
          maxBuffer: 32 * 1024 * 1024,
          env: { ...process.env, GH_PROMPT_DISABLED: '1' },
        }),
      ),
    readFile: (file) => readFileSync(file, 'utf8'),
    realPath: (file) => realpathSync.native(file),
  };
}

if (process.argv[1] && realpathSync(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const raw = readFileSync(0, 'utf8');
  let input = null;
  try {
    input = JSON.parse(raw);
  } catch {
    input = null;
  }
  /** @type {Verdict} */
  let verdict;
  try {
    verdict = input ? checkCall(input, realDeps()) : GUARDED_WORDS.test(raw) ? deny('could not read this tool call.') : ALLOW;
  } catch (error) {
    verdict = deny(`the guard failed (${String(error).slice(0, 200)}); nothing ran.`);
  }
  if (verdict.allow) process.exit(0);
  process.stderr.write(`Blocked by the guard (.claude/hooks/guard.mjs): ${verdict.reason}\n`);
  process.exit(2);
}
