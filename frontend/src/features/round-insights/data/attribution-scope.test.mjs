// 职责: 校验会话归因的范围参数、范围差异说明选择和用量、价格缺失提示。
// 关联文件:
//   frontend/src/features/round-insights/data/attribution-scope.ts
import assert from 'node:assert/strict';
import test from 'node:test';
import { coverageNotes, scopeNote, scopeRange, unsuccessfulScope } from './attribution-scope.ts';

const range = { since: '2026-12-21T00:00:00.000Z', until: '2026-12-28T00:00:00.000Z' };

test('only the filter scope sends since and until', () => {
  assert.deepEqual(scopeRange('filter', range), range);
  assert.equal(scopeRange('session', range), undefined);
  assert.equal(scopeRange('filter', undefined), undefined);
});

test('the scope note appears only when the filter shows fewer rounds than the session', () => {
  const session = { sessionRounds: 40, sessionTotal: 818 };
  assert.deepEqual(scopeNote({ rounds: 22, calls: 481 }, session), {
    windowRounds: 22,
    windowCalls: 481,
    sessionRounds: 40,
    sessionCalls: 818,
  });
  assert.equal(scopeNote({ rounds: 40, calls: 818 }, session), null);
  assert.equal(scopeNote(undefined, session), null);
  assert.equal(scopeNote({ rounds: 22, calls: 481 }, undefined), null);
  assert.equal(scopeNote({ rounds: 22, calls: 481 }, { sessionRounds: 0, sessionTotal: 0 }), null);
});

test('coverage notes name missing usage only after the scan finished', () => {
  const data = { total: 20, measured: 15, covered: 15, priced: 15, inputCost: 1 };
  assert.deepEqual(coverageNotes(data, true), { missingUsage: { measured: 15, total: 20 }, missingPrice: false });
  assert.equal(coverageNotes(data, false).missingUsage, null);
  assert.equal(coverageNotes({ ...data, measured: 20 }, true).missingUsage, null);
});

test('a missing input cost is reported once something is attributable', () => {
  const data = { total: 5, measured: 5, covered: 5, priced: 0, inputCost: null };
  assert.equal(coverageNotes(data, true).missingPrice, true);
  assert.equal(coverageNotes({ ...data, priced: 3, inputCost: null }, true).missingPrice, true);
  assert.equal(coverageNotes({ ...data, priced: 0, inputCost: 2 }, true).missingPrice, true);
  assert.equal(coverageNotes({ ...data, covered: 0 }, true).missingPrice, false);
  assert.equal(coverageNotes({ ...data, priced: 5, inputCost: 2 }, true).missingPrice, false);
});

test('the unsuccessful message needs every request to have failed or been canceled without usage', () => {
  const data = { total: 4, failed: 2, canceled: 2, measured: 0, sessionTotal: 4 };
  assert.equal(unsuccessfulScope(data, 'session'), 'session');
  assert.equal(unsuccessfulScope({ ...data, sessionTotal: 9 }, 'session'), 'filter');
  assert.equal(unsuccessfulScope({ ...data, sessionTotal: 9 }, 'tokens'), 'round');
  // A completed or running request, or any usage, has another reason.
  assert.equal(unsuccessfulScope({ ...data, failed: 1 }, 'session'), null);
  assert.equal(unsuccessfulScope({ ...data, measured: 1 }, 'session'), null);
  assert.equal(unsuccessfulScope({ total: 0, failed: 0, canceled: 0, measured: 0, sessionTotal: 4 }, 'session'), null);
});
