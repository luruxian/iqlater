// 职责: 校验归因事实的宽松解析、发现排序与分类、证据定位行和逐轮排行。
// 关联文件:
//   frontend/src/features/round-insights/data/attribution-facts.ts
import assert from 'node:assert/strict';
import test from 'node:test';
import { canLocate, evidenceRow, factKind, parseFacts, roundRow, stepSpan, topRounds } from './attribution-facts.ts';

const facts = (extra = {}) => ({
  v: 1,
  scope: 'session',
  cache: { input: 1000, cached: 700, hitRate: 0.7, breaks: [{ step: 4, position: 2, uncachedDelta: 300, cause: 'tools' }] },
  findings: [
    { id: 'a', kind: 'repeat', impactTokens: 100, share: 0.1, roundID: 'r1', step: 2, position: 3, label: 'read' },
    { id: 'b', kind: 'cache_break', impactTokens: 900, share: 0.9, roundID: 'r2', step: 4, position: 2, label: 'tools' },
    { id: 'c', kind: 'unused_definitions', impactTokens: 500, share: 0.5, roundID: 'r1', step: 1, position: 1, label: '' },
  ],
  rounds: [
    { roundID: 'r1', index: 1, steps: 3, input: 100, uncached: 30, share: 0.1 },
    { roundID: 'r2', index: 2, steps: 5, input: 900, uncached: 300, share: 0.9 },
  ],
  ...extra,
});

test('parseFacts accepts only version 1 objects or their JSON text', () => {
  assert.equal(parseFacts(null), null);
  assert.equal(parseFacts(undefined), null);
  assert.equal(parseFacts('not json'), null);
  assert.equal(parseFacts([]), null);
  assert.equal(parseFacts({ ...facts(), v: 2 }), null);
  assert.equal(parseFacts(JSON.stringify(facts()))?.findings.length, 3);
  assert.equal(parseFacts(facts())?.scope, 'session');
});

test('findings stay in server order and never interpret an old estimate as an observation', () => {
  const parsed = parseFacts(facts());
  assert.deepEqual(
    parsed.findings.map((f) => [f.id, f.kind]),
    [
      ['a', 'repeat'],
      ['b', 'cache'],
      ['c', 'unused'],
    ]
  );
  assert.equal(factKind('big_block'), 'block');
  assert.equal(factKind('tool_result'), 'result');
  assert.equal(factKind('growth'), 'growth');
  assert.equal(factKind('repeat_file'), 'repeatFile');
  assert.equal(factKind('unrecognized_result'), 'other');
  for (const f of parsed.findings) {
    assert.equal(f.observedTokens, 0);
    assert.equal('share' in f || 'impactTokens' in f, false);
  }
  assert.equal(factKind('something_new'), 'other');
  assert.equal(factKind(7), 'other');
});

test('malformed entries are dropped and numbers are clamped', () => {
  const parsed = parseFacts(
    facts({
      findings: [null, 'x', { id: 'ok', kind: 'growth', impactTokens: -5, share: 3, step: 1.6, label: 'a\u0000b\nc' }],
      rounds: [{ index: 1 }, { roundID: 'r9', input: 'many', share: -1 }, 7],
      cache: 'broken',
    })
  );
  assert.equal(parsed.findings.length, 1);
  assert.deepEqual(parsed.findings[0], {
    id: 'ok',
    kind: 'growth',
    observedTokens: 0,
    roundID: '',
    step: 2,
    position: 0,
    label: 'a b c',
    peakTokens: 0,
    toStep: 0,
    count: 0,
  });
  assert.deepEqual(parsed.rounds, [{ roundID: 'r9', index: 2, steps: 0, input: 0, uncached: 0, share: 0 }]);
  assert.equal(parsed.cache, null);
});

test('context_size carries the peak and obsolete price assumptions are not retained', () => {
  const parsed = parseFacts(
    facts({
      cache: { input: 1000, cached: 700, cacheReadWeight: 0.1, equivalent: 370, cachedCostShare: 0.19, peakInput: 118000, breaks: [] },
      findings: [{ id: 'c', kind: 'context_size', impactTokens: 5000, share: 0.25, roundID: 'r1', step: 5, position: 1, label: '', peakTokens: 118000 }],
    })
  );
  assert.equal(factKind('context_size'), 'context');
  assert.deepEqual([parsed.findings[0].kind, parsed.findings[0].peakTokens], ['context', 118000]);
  assert.deepEqual(parsed.cache, { input: 1000, cached: 700, uncached: 300, hitRate: null, breaks: [], peakTokens: 118000 });
});

test('run findings keep their range, count and label and classify the new kinds', () => {
  assert.deepEqual(
    ['retry_loop', 'failed_run', 'edit_churn', 'exploration_run', 'slow_step'].map(factKind),
    ['retry', 'failed', 'churn', 'explore', 'slow']
  );
  const parsed = parseFacts(
    facts({
      findings: [
        { id: 'r', kind: 'retry_loop', impactTokens: 8000, share: 0.4, roundID: 'r1', step: 4, fromStep: 4, toStep: 6, count: 3, label: 'exec' },
        { id: 'e', kind: 'edit_churn', impactTokens: 100, share: 0.1, roundID: 'r1', fromStep: 10, toStep: 15, count: 6, label: 'file-2' },
        { id: 's', kind: 'slow_step', impactTokens: 50, share: 0.01, roundID: 'r1', step: 12, count: 95.4, label: 'exec' },
        { id: 'b', kind: 'failed_run', impactTokens: 20, share: 0.01, roundID: 'r1', step: 9, toStep: 3, count: 'many' },
        { id: 'u', kind: 'brand_new_kind', impactTokens: 10, share: 0.01, roundID: 'r1', step: 1, label: 'x' },
      ],
    })
  );
  const by = (id) => parsed.findings.find((f) => f.id === id);
  assert.deepEqual([by('r').kind, by('r').step, by('r').toStep, by('r').count, by('r').label], ['retry', 4, 6, 3, 'exec']);
  assert.deepEqual([by('e').step, by('e').toStep, by('e').count], [10, 15, 6]);
  assert.deepEqual([by('s').toStep, by('s').count], [0, 95]);
  assert.deepEqual([by('b').toStep, by('b').count], [0, 0]);
  assert.equal(by('u').kind, 'other');
});

test('observed totals are independent of counts, step range and peak input', () => {
  const findings = ['tool_result', 'big_block', 'cache_break', 'growth'].map((kind) => ({kind, observedTokens: 2003, count: 7, step: 3, toStep: 5}));
  for (const f of parseFacts(facts({findings})).findings) {
    assert.deepEqual([f.observedTokens, f.count, f.peakTokens, f.step, f.toStep], [2003, 7, 0, 3, 5]);
  }
});

test('a step span needs an end after the start', () => {
  assert.deepEqual(stepSpan(3, 5), { from: 3, to: 5 });
  assert.equal(stepSpan(3, 3), null);
  assert.equal(stepSpan(3, 2), null);
  assert.equal(stepSpan(3, 0), null);
  assert.equal(stepSpan(3, undefined), null);
  assert.equal(stepSpan(0, 5), null);
});

test('cache facts derive the uncached input when it is missing', () => {
  const cache = parseFacts(facts()).cache;
  assert.equal(cache.uncached, 300);
  assert.equal(cache.hitRate, 0.7);
  assert.deepEqual(cache.breaks, [{ step: 4, position: 2, uncachedDelta: 300, cause: 'tools' }]);
});

test('evidence rows locate by round, step and position and need a step', () => {
  const row = evidenceRow({ roundID: 'r2', step: 4, position: 2, label: 'tools' });
  assert.deepEqual([row.dimension, row.kind, row.roundID, row.step, row.position], ['detail', 'tools', 'r2', 4, 2]);
  assert.equal(canLocate({ roundID: 'r2', step: 4 }), true);
  assert.equal(canLocate({ roundID: '', step: 4 }), false);
  assert.equal(canLocate({ roundID: 'r2', step: 0 }), false);
});

test('the round ranking keeps the ten largest rounds and opens a round without a step', () => {
  const rounds = Array.from({ length: 14 }, (_, i) => ({ roundID: `r${i}`, index: i + 1, steps: 2, input: i === 3 ? 5000 : 100 + i, uncached: i, share: 0.05 }));
  const { rows, total } = topRounds(parseFacts(facts({ rounds })));
  assert.equal(total, 14);
  assert.equal(rows.length, 10);
  assert.equal(rows[0].roundID, 'r3');
  assert.deepEqual(
    rows.slice(1).map((r) => r.index),
    [14, 13, 12, 11, 10, 9, 8, 7, 6]
  );
  const open = roundRow(rows[0]);
  assert.deepEqual([open.roundID, open.step, open.position], ['r3', 0, 0]);
  assert.deepEqual(topRounds(null), { rows: [], total: 0 });
});
