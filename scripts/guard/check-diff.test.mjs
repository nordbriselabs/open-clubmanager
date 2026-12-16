// @ts-check
import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { findProblems, parseNameStatus } from './check-diff.mjs';

describe('check-diff', () => {
  it('parses name-status rows', () => {
    assert.deepEqual(parseNameStatus('M\ta.go\nR100\told.go\tnew.go\n'), [
      { status: 'M', path: 'a.go' },
      { status: 'R100', oldPath: 'old.go', path: 'new.go' },
    ]);
  });

  it('allows ordinary code and the example env file', () => {
    const changes = [
      { status: 'M', path: 'server/internal/fees/fees.go' },
      { status: 'A', path: '.env.example' },
    ];
    assert.deepEqual(findProblems(changes), []);
  });

  it('blocks secret and key files', () => {
    const changes = [
      { status: 'A', path: 'server/.env' },
      { status: 'A', path: 'certs/dev.pem' },
      { status: 'R100', oldPath: 'notes.txt', path: 'club.p12' },
    ];
    assert.equal(findProblems(changes).length, 3);
  });
});
