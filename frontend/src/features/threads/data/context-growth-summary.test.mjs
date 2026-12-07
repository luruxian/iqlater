import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

// Transpile and execute the real context-growth-summary.ts so the rules are tested, not matched as text.
const source = readFileSync(new URL('./context-growth-summary.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const { summarizeContextGrowth } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`
);

let n = 0;
const call = (traceID, input, cached = 0, extra = {}) => ({
  requestID: `r${++n}`,
  traceID,
  traceKind: 'user',
  createdAt: '2026-12-01T10:00:00Z',
  modelID: 'model-a',
  format: 'anthropic/messages',
  status: 'completed',
  inputTokens: input,
  cachedTokens: input === null ? null : cached,
  cacheWriteTokens: input === null ? null : 0,
  outputTokens: input === null ? null : 10,
  ...extra,
});

test('summary uses known calls only and ignores auxiliary calls', () => {
  const s = summarizeContextGrowth([
    call('t1', 1000, 0),
    call('t1', 3000, 1000),
    call('t1', null, null, { status: 'failed' }),
    call('t2', 6000, 3000),
    call('t2', 200, 0, { traceKind: 'auxiliary' }),
    call('t2', 5000, 4000),
  ]);

  assert.equal(s.callCount, 5);
  assert.equal(s.auxiliaryCount, 1);
  assert.equal(s.unknownCount, 1);
  assert.equal(s.first, 1000);
  assert.equal(s.peak, 6000);
  assert.equal(s.peakSeq, 4);
  assert.equal(s.last, 5000);
  assert.equal(s.multiple, 5);
  assert.equal(s.cacheHitRate, 8000 / 15000);
  assert.equal(s.dropCount, 0);

  const unknown = s.points[2];
  assert.equal(unknown.known, false);
  assert.equal(unknown.input, null);
  assert.equal(unknown.uncached, null);

  assert.deepEqual(s.points.map((p) => p.turnStart), [false, false, false, true, false]);
  assert.deepEqual(s.byTrace.t1, { callCount: 3, unknownCount: 1, first: 1000, last: 3000, multiple: 3 });
  assert.deepEqual(s.byTrace.t2, { callCount: 2, unknownCount: 0, first: 6000, last: 5000, multiple: 5000 / 6000 });
});

test('drops below half the previous known context and compaction calls are counted', () => {
  const s = summarizeContextGrowth([
    call('t1', 10000),
    call('t1', null),
    call('t1', 4000),
    call('t1', 4500, 0, { format: 'openai/responses_compact' }),
  ]);
  assert.deepEqual(s.points.map((p) => p.drop), [false, false, true, false]);
  assert.equal(s.dropCount, 1);
  assert.equal(s.compactionCount, 1);
});

test('no known usage yields no multiple or cache rate instead of zeros', () => {
  const s = summarizeContextGrowth([call('t1', null), call('t1', null)]);
  assert.equal(s.first, null);
  assert.equal(s.multiple, null);
  assert.equal(s.cacheHitRate, null);
  assert.equal(s.byTrace.t1.multiple, null);
  assert.equal(s.unknownCount, 2);
});

test('empty input', () => {
  const s = summarizeContextGrowth([]);
  assert.equal(s.callCount, 0);
  assert.equal(s.multiple, null);
});
