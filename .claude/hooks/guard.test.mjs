// @ts-check
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { describe, it } from 'node:test';
import { REPO, checkCall, isFounderPath, parseApi, splitCommand } from './guard.mjs';

const SHA = 'a'.repeat(40);
const MERGE = `gh api -X PUT repos/${REPO}/pulls/7/merge -f merge_method=squash -f sha=${SHA}`;

/** A clean team PR; `overrides` replaces API answers by endpoint suffix. */
function github(overrides = {}) {
  /** @type {Record<string, any>} */
  const answers = {
    [`pulls/7`]: {
      state: 'open',
      base: { ref: 'main' },
      head: { sha: SHA, ref: 'claude/12-fees', repo: { full_name: REPO } },
      user: { login: 'nordbrise-agent' },
      labels: [],
      body: 'Closes #12',
    },
    'issues?labels=autopilot-stop&state=open&per_page=1': [],
    'issues/12': { labels: [{ name: 'feature' }] },
    'pulls/7/files?per_page=100&page=1': [{ filename: 'server/internal/fees/fees.go' }],
    [`commits/${SHA}/check-runs?per_page=100`]: {
      total_count: 2,
      check_runs: [
        { name: 'backend', status: 'completed', conclusion: 'success' },
        { name: 'docs', status: 'completed', conclusion: 'skipped' },
      ],
    },
    [`commits/${SHA}/status`]: { total_count: 0, state: 'pending' },
    ...overrides,
  };
  return (/** @type {string} */ endpoint) => {
    const key = endpoint.replace(`repos/${REPO}/`, '');
    if (!(key in answers)) throw new Error(`unexpected call ${endpoint}`);
    return structuredClone(answers[key]);
  };
}

/** @param {Partial<import('./guard.mjs').Deps>} [deps] */
function makeDeps(deps = {}) {
  return {
    env: { CLAUDE_CODE_REMOTE: 'true' },
    projectDir: '/repo',
    currentBranch: () => 'claude/12-fees',
    ghJson: github(),
    readFile: () => '',
    realPath: (/** @type {string} */ p) => p,
    ...deps,
  };
}

/** @param {string} command @param {any} [deps] @param {object} [extra] */
const bash = (command, deps = makeDeps(), extra = {}) =>
  checkCall({ tool_name: 'Bash', tool_input: { command }, ...extra }, deps);

/** @param {string} command @param {any} [deps] */
function blocked(command, deps) {
  const v = bash(command, deps);
  assert.equal(v.allow, false, `expected block: ${command}`);
  return v.allow ? '' : v.reason;
}
/** @param {string} command @param {any} [deps] */
function allowed(command, deps) {
  const v = bash(command, deps);
  assert.equal(v.allow, true, `expected allow: ${command} – ${v.allow ? '' : v.reason}`);
}

describe('shell parsing', () => {
  it('splits segments and removes quotes', () => {
    assert.deepEqual(
      splitCommand(`cd x && git "pu"sh origin 'claude/a b'; echo 1 2>&1 | cat`).map((s) => s.words),
      [['cd', 'x'], ['git', 'push', 'origin', 'claude/a b'], ['echo', '1', '2>&1'], ['cat']],
    );
  });
  it('parses gh api options', () => {
    assert.deepEqual(parseApi(['-XPUT', 'repos/x', '-f', 'a=b', '--field=c=@d', '--jq', '.x']), {
      method: 'PUT',
      endpoint: 'repos/x',
      fields: [
        { flag: '-f', key: 'a', value: 'b' },
        { flag: '--field', key: 'c', value: '@d' },
      ],
      input: null,
    });
  });
});

describe('ordinary commands', () => {
  for (const c of [
    'ls -la',
    'go test ./...',
    'git status && git diff origin/main...HEAD',
    'git commit -m "merge main into branch"',
    'git merge origin/main',
    `gh api repos/${REPO}/pulls/7/files?per_page=100 --jq '.[].filename'`,
    `gh api "repos/${REPO}/issues?per_page=100&page=1"`,
    'gh api graphql -f query="{ viewer { login } }"',
    'curl https://proxy.golang.org/x',
    'gh release list',
    'gh auth status',
  ]) {
    it(`allows ${c}`, () => allowed(c));
  }
});

describe('git push', () => {
  it('allows claude/ branches', () => {
    allowed('git push -u origin claude/12-fees');
    allowed('git push origin HEAD');
    allowed('git push');
    allowed('git push origin HEAD:claude/x');
    allowed('git -C /repo push origin claude/x');
  });
  it('ignores shell redirections', () => {
    allowed('git push -q -u origin claude/x 2>&1 | tail -1');
    allowed('git push origin claude/x > /tmp/push.log 2>/dev/null');
    allowed('git push origin claude/x &>/tmp/push.log');
    blocked('git push origin main 2>&1');
    blocked('git push origin main >/dev/null');
  });
  it('blocks main, tags, force and deletes', () => {
    blocked('git push origin main');
    blocked('git push origin HEAD:main');
    blocked('git push origin HEAD', makeDeps({ currentBranch: () => 'main' }));
    blocked('git push', makeDeps({ currentBranch: () => 'feature/x' }));
    blocked('git push origin v1.0.0');
    blocked('git push origin refs/tags/v1.0.0');
    blocked('git push --tags');
    blocked('git push --force origin claude/x');
    blocked('git push -uf origin claude/x');
    blocked('git push --force-with-lease origin claude/x');
    blocked('git push origin +claude/x');
    blocked('git push origin :claude/x');
    blocked('git push --delete origin claude/x');
    blocked('git push origin "$BRANCH"');
    blocked('FOO=1 timeout 30 git push origin main');
    blocked('cd server && git push origin main');
    blocked('bash -c "git push origin main"');
  });
  it('blocks credentials', () => {
    blocked('git credential fill');
    blocked('gh auth token');
    blocked('gh auth status --show-token');
  });
});

describe('gh commands that change settings', () => {
  for (const c of [
    'gh release create v1.0.0',
    'gh repo edit --visibility private',
    'gh secret set X',
    'gh workflow run ci.yml',
    'gh run rerun 1',
    'gh ruleset delete 1',
    'gh label delete bug',
    'gh pr merge 7 --squash',
    'gh pr review 7 --approve',
    'gh alias set x y',
  ]) {
    it(`blocks ${c}`, () => blocked(c));
  }
});

describe('gh api writes', () => {
  it('allows issues, pulls, labels and milestones', () => {
    allowed(`gh api repos/${REPO}/issues/12/comments -F body=@/tmp/comment.md`);
    allowed(`gh api -X POST repos/${REPO}/issues/12/labels -f "labels[]=needs-decision"`);
    allowed(`gh api -X PATCH repos/${REPO}/pulls/7 -f title="feat(fees): x"`);
    allowed(`gh api repos/${REPO}/pulls -f head=claude/x -f base=main -f title=t -F body=@body.md -F draft=true`);
    allowed(`gh api -X PUT repos/${REPO}/pulls/7/update-branch`);
    allowed(`gh api repos/${REPO}/pulls/7/reviews -f event=COMMENT -f body=ok`);
    allowed(`gh api repos/${REPO}/labels -f name=prio -f color=d93f0b`);
  });
  it('blocks everything else', () => {
    blocked(`gh api -X POST repos/${REPO}/releases -f tag_name=v1`);
    blocked(`gh api -X POST repos/${REPO}/git/refs -f ref=refs/tags/v1 -f sha=${SHA}`);
    blocked(`gh api -X PUT repos/${REPO}/contents/README.md -f message=x`);
    blocked(`gh api -X PUT repos/${REPO}/rulesets/1 --input rules.json`);
    blocked(`gh api -X POST repos/other/repo/issues -f title=x`);
    blocked(`gh api -X PATCH repos/${REPO}/issues/comments/5 -f body=x`);
    blocked(`gh api -X DELETE repos/${REPO}/pulls/comments/5`);
    blocked(`gh api -X PUT repos/${REPO}/pulls/7/reviews/3/dismissals -f message=x`);
    blocked(`gh api repos/${REPO}/pulls/7/reviews -f event=APPROVE`);
    blocked(`gh api repos/{owner}/{repo}/issues -f title=x`);
    blocked(`gh api repos/${REPO}/issues/1/comments -f body="$(cat x)"`);
    blocked(`gh api repos/${REPO}/issues/1/comments -F body=@/home/user/.ssh/id.pem`);
    blocked(`gh api repos/${REPO}/issues/1/comments -F body=@.env`);
    blocked(`gh api repos/${REPO}/issues/1/comments --input -`);
    blocked('gh api graphql -f query="mutation { mergePullRequest(input:{}) { clientMutationId } }"');
    blocked(`curl -X PUT https://api.github.com/repos/${REPO}/pulls/7/merge`);
  });
  it('blocks approvals sent as a file', () => {
    const deps = makeDeps({ readFile: () => '{"event": "APPROVE"}' });
    blocked(`gh api repos/${REPO}/pulls/7/reviews --input /tmp/review.json`, deps);
  });
});

describe('merge', () => {
  it('allows the exact form for a clean team PR', () => allowed(MERGE));
  it('allows a commit title', () => allowed(`${MERGE} -f commit_title="feat(fees): x (#7)"`));
  it('rejects other forms', () => {
    blocked(`gh api -X PUT repos/${REPO}/pulls/7/merge -f merge_method=merge -f sha=${SHA}`);
    blocked(`gh api -X PUT repos/${REPO}/pulls/7/merge -f merge_method=squash`);
    blocked(`gh api -X PUT repos/${REPO}/pulls/7/merge -f merge_method=squash -f sha=abc`);
    blocked(`echo go && ${MERGE}`);
    blocked(`gh api -X PUT repos/${REPO}/pulls/7/merge --input merge.json`);
  });
  it('merges only in cloud runs and only from the main session', () => {
    blocked(MERGE, makeDeps({ env: {} }));
    const v = bash(MERGE, makeDeps(), { agent_id: 'sub-1' });
    assert.equal(v.allow, false);
  });
  /** @param {Record<string, any>} overrides */
  const withGitHub = (overrides) => makeDeps({ ghJson: github(overrides) });
  const pr = github()(`repos/${REPO}/pulls/7`);
  it('blocks PRs the team may not merge', () => {
    assert.match(blocked(MERGE, withGitHub({ 'pulls/7': { ...pr, user: { login: 'someone' } } })), /author/);
    assert.match(blocked(MERGE, withGitHub({ 'pulls/7': { ...pr, head: { ...pr.head, ref: 'feat/x' } } })), /branch/);
    assert.match(blocked(MERGE, withGitHub({ 'pulls/7': { ...pr, head: { ...pr.head, sha: 'b'.repeat(40) } } })), /head/);
    assert.match(blocked(MERGE, withGitHub({ 'pulls/7': { ...pr, labels: [{ name: 'on-hold' }] } })), /on-hold/);
    assert.match(blocked(MERGE, withGitHub({ 'issues/12': { labels: [{ name: 'needs-decision' }] } })), /#12/);
    assert.match(blocked(MERGE, withGitHub({ 'issues?labels=autopilot-stop&state=open&per_page=1': [{ number: 1 }] })), /autopilot-stop/);
    assert.match(
      blocked(MERGE, withGitHub({ 'pulls/7/files?per_page=100&page=1': [{ filename: 'x.go', previous_filename: '.github/workflows/ci.yml' }] })),
      /founder path/,
    );
    assert.match(
      blocked(MERGE, withGitHub({ [`commits/${SHA}/check-runs?per_page=100`]: { total_count: 1, check_runs: [{ name: 'backend', status: 'completed', conclusion: 'failure' }] } })),
      /CI is not green/,
    );
    assert.match(blocked(MERGE, withGitHub({ [`commits/${SHA}/check-runs?per_page=100`]: { total_count: 0, check_runs: [] } })), /no CI/);
  });
  it('allows dependabot PRs', () => {
    allowed(MERGE, withGitHub({ 'pulls/7': { ...pr, user: { login: 'dependabot[bot]' }, head: { ...pr.head, ref: 'dependabot/npm/x' }, body: '' } }));
  });
  it('fails closed when GitHub cannot be read', () => {
    assert.match(blocked(MERGE, makeDeps({ ghJson: () => { throw new Error('HTTP 502'); } })), /could not check/);
  });
});

describe('founder paths', () => {
  for (const p of ['CLAUDE.md', 'server/CLAUDE.md', '.claude/settings.json', '.github/CODEOWNERS', 'scripts/guard/check-diff.mjs', 'LICENSE', 'src-tauri/tauri.conf.json']) {
    it(`gates ${p}`, () => assert.equal(isFounderPath(p), true));
  }
  for (const p of ['server/main.go', 'docs/user/index.md', 'scripts/check_docs_coverage.py']) {
    it(`does not gate ${p}`, () => assert.equal(isFounderPath(p), false));
  }
});

describe('GitHub MCP tools', () => {
  const mcp = (/** @type {string} */ name, input = {}) => checkCall({ tool_name: `mcp__github__${name}`, tool_input: input }, makeDeps());
  it('blocks merges, file writes and comment edits', () => {
    for (const n of ['merge_pull_request', 'enable_pr_auto_merge', 'push_files', 'create_or_update_file', 'update_issue_comment', 'create_release']) {
      assert.equal(mcp(n).allow, false, n);
    }
    assert.equal(mcp('create_pull_request_review', { event: 'APPROVE' }).allow, false);
  });
  it('allows reads and ordinary writes', () => {
    for (const n of ['pull_request_read', 'issue_read', 'create_pull_request', 'add_issue_comment']) assert.equal(mcp(n).allow, true, n);
  });
});

describe('hook process', () => {
  const hook = fileURLToPath(new URL('./guard.mjs', import.meta.url));
  const run = (/** @type {string} */ stdin) => spawnSync(process.execPath, [hook], { input: stdin, encoding: 'utf8' });
  it('exits 0 for harmless calls and 2 for blocked ones', () => {
    assert.equal(run(JSON.stringify({ tool_name: 'Bash', tool_input: { command: 'ls' } })).status, 0);
    const res = run(JSON.stringify({ tool_name: 'Bash', tool_input: { command: 'git push origin main' } }));
    assert.equal(res.status, 2);
    assert.match(res.stderr, /Blocked by the guard/);
  });
  it('blocks unreadable input that mentions a push', () => {
    assert.equal(run('not json git push').status, 2);
    assert.equal(run('not json').status, 0);
  });
});
