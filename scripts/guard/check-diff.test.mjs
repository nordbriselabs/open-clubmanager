// @ts-check
import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { findProblems, parseAddedLines, parseNameStatus } from './check-diff.mjs';

const none = () => false;

describe('check-diff', () => {
  it('parses name-status rows', () => {
    assert.deepEqual(parseNameStatus('M\ta.go\nR100\told.go\tnew.go\n'), [
      { status: 'M', path: 'a.go' },
      { status: 'R100', oldPath: 'old.go', path: 'new.go' },
    ]);
  });

  it('parses added lines per file', () => {
    const diff = '+++ b/x_test.go\n@@ -1 +1 @@\n-old\n+t.Skip("later")\n';
    assert.deepEqual(parseAddedLines(diff), [{ file: 'x_test.go', line: 't.Skip("later")' }]);
  });

  it('allows new migrations and ordinary code', () => {
    const changes = [
      { status: 'A', path: 'server/internal/db/migrations/00019_new.sql' },
      { status: 'M', path: 'server/internal/fees/fees.go' },
      { status: 'A', path: '.env.example' },
    ];
    assert.deepEqual(findProblems(changes, [{ file: 'a.ts', line: 'const x = 1;' }], none), []);
  });

  it('blocks changed, renamed and deleted migrations', () => {
    for (const change of [
      { status: 'M', path: 'server/internal/db/migrations/00001_init.sql' },
      { status: 'D', path: 'server/internal/db/migrations/00001_init.sql' },
      { status: 'R100', oldPath: 'server/internal/db/migrations/00001_init.sql', path: 'server/internal/db/migrations/00001_x.sql' },
    ]) {
      assert.equal(findProblems([change], [], none).length, 1, change.status);
    }
  });

  it('blocks secrets', () => {
    assert.equal(findProblems([{ status: 'A', path: 'server/.env' }, { status: 'A', path: 'certs/dev.pem' }], [], none).length, 2);
  });

  it('blocks lowered bars in added lines', () => {
    const lines = [
      { file: 'server/a_test.go', line: '\tt.Skip("flaky")' },
      { file: 'frontend/src/a.test.tsx', line: 'it.only("x", () => {})' },
      { file: 'frontend/src/a.tsx', line: '// eslint-disable-next-line' },
      { file: 'frontend/src/b.ts', line: '// @ts-ignore' },
    ];
    assert.equal(findProblems([], lines, none).length, 4);
  });

  it('does not flag the guard scripts that name the patterns', () => {
    assert.deepEqual(findProblems([], [{ file: 'scripts/guard/check-diff.mjs', line: '// eslint-disable' }], none), []);
  });

  it('blocks deleting a test while its code stays', () => {
    const changes = [{ status: 'D', path: 'server/internal/fees/fees_test.go' }];
    assert.equal(findProblems(changes, [], (f) => f === 'server/internal/fees/fees.go').length, 1);
    assert.equal(findProblems(changes, [], none).length, 0);
  });
});
