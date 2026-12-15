// @ts-check
import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { findProblems, parseAddedLines, parseNameStatus } from './check-diff.mjs';

describe('check-diff', () => {
  it('parses name-status rows', () => {
    assert.deepEqual(parseNameStatus('M\ta.go\nR100\told.go\tnew.go\n'), [
      { status: 'M', path: 'a.go' },
      { status: 'R100', oldPath: 'old.go', path: 'new.go' },
    ]);
  });

  it('parses added lines per file', () => {
    const diff = '+++ b/a.test.ts\n@@ -1 +1 @@\n-old\n+new line\n';
    assert.deepEqual(parseAddedLines(diff), [{ file: 'a.test.ts', line: 'new line' }]);
  });

  it('allows ordinary code and the example env file', () => {
    const changes = [
      { status: 'M', path: 'server/internal/fees/fees.go' },
      { status: 'A', path: '.env.example' },
    ];
    assert.deepEqual(findProblems(changes, [{ file: 'a.ts', line: 'const x = 1;' }]), []);
  });

  it('blocks secret and key files', () => {
    const changes = [
      { status: 'A', path: 'server/.env' },
      { status: 'A', path: 'certs/dev.pem' },
      { status: 'R100', oldPath: 'notes.txt', path: 'club.p12' },
    ];
    assert.equal(findProblems(changes, []).length, 3);
  });

  it('blocks focused tests and expect-error in JS and TS files', () => {
    const lines = [
      { file: 'frontend/src/a.test.tsx', line: 'it.only("x", () => {})' },
      { file: 'frontend/src/b.test.ts', line: 'fdescribe("x", () => {})' },
      { file: 'frontend/src/c.ts', line: '// @ts-' + 'expect-error' },
    ];
    assert.equal(findProblems([], lines).length, 3);
  });

  it('ignores other file types and the check itself', () => {
    const lines = [
      { file: 'docs/user/x.md', line: 'it.only(' },
      { file: 'scripts/guard/check-diff.mjs', line: 'fit(' },
    ];
    assert.deepEqual(findProblems([], lines), []);
  });
});
