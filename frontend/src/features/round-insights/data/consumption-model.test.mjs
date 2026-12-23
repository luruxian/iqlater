// 职责: 核验时间归属、输入分摊和元数据导出边界。
// 关联文件:
//   frontend/src/features/round-insights/data/consumption-model.ts
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

const { outputText } = ts.transpileModule(readFileSync(new URL('./consumption-model.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const deps = ts.transpileModule(readFileSync(new URL('./attribution.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const { consumption, requestCsv, sortedRows, apportion } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText.replace('./attribution', `data:text/javascript;base64,${Buffer.from(deps.outputText).toString('base64')}`)).toString('base64')}`
);
const iso = (n) => new Date(n).toISOString();
const call = (i, start, end, first = null) => ({
  requestID: 'r' + i,
  startedAt: iso(start),
  endedAt: iso(end),
  durationMs: end - start,
  firstTokenMs: first,
  inputTokens: 100,
  cachedTokens: 90,
  outputTokens: 5,
  cost: 0,
  status: 'completed',
  modelID: 'model',
});
const block = (id, name, steps, wallMs, bytes = 100) => ({ id, name, steps, wallMs, bytes, textEstimate: 25, kind: 'tool_result' });
function run(calls, blocks = [], absent = []) {
  const data = {
    steps: calls.map((c, i) => ({
      requestID: c.requestID,
      available: !absent.includes(i),
      blockIDs: blocks.filter((b) => b.steps.includes(i)).map((b) => b.id),
    })),
    blocks,
    truncated: !!absent.length,
  };
  return consumption({ round: { startedAt: iso(0), durationMs: Math.max(...calls.map((c) => Date.parse(c.endedAt))) }, calls }, data);
}
test('earlier requests own overlaps, including a nested request', () => {
  const a = run([call(0, 0, 200, 100), call(1, 50, 150), call(2, 170, 250, 70), call(3, 300, 400)]);
  assert.equal(a.overlapped, 130);
  assert.equal(a.times.first, 140);
  assert.equal(a.times.generation, 110);
  assert.equal(a.times.model, 100);
  assert.equal(a.times.unknown, 50);
  assert.equal(
    a.timeline.reduce((s, p) => s + p.ms, 0),
    400
  );
});
test('parallel tool reports capped by available gap, historical and repeated blocks not charged again', () => {
  const a = run(
    [call(0, 0, 100), call(1, 1100, 1200), call(2, 1210, 1300)],
    [
      block('historic', 'sleep', [0, 1, 2], 50000),
      block('sleep', 'sleep', [1, 2], 1200),
      block('exec', 'exec', [1, 2], 800),
      block('exec2', 'exec', [1], 50),
    ]
  );
  assert.equal(a.times.sleep, 1000);
  assert.equal(a.times.execution, 0);
  assert.equal(a.times.unknown, 10);
  assert.equal(a.groups.find((g) => g.name === 'exec').input, 100);
  assert.equal(a.waits.length, 1);
  assert.equal(a.groups.find((g) => g.name === 'sleep').count, 1);
  assert.equal(
    a.ranking.reduce((s, b) => s + b.tokens, 0),
    300
  );
});
test('missing coverage is unknown, not zero; complete steps remain allocatable', () => {
  const a = run(
    [call(0, 0, 100), call(1, 1100, 1200), { ...call(2, 1210, 1300), inputTokens: null, cachedTokens: null, cost: null, durationMs: null }],
    [block('a', 'read', [0, 1, 2], null)],
    [0]
  );
  assert.equal(a.mapped, 1);
  assert.equal(a.usageCount, 2);
  assert.equal(a.times.unknown, 1100);
  assert.equal(a.rows[2].uncached, null);
  assert.deepEqual(a.share, [{ kind: 'tool_result', value: 100, raw: 25 }]);
  assert.equal(a.unallocated, 100);
  assert.equal(a.uncache, 20);
  assert.equal(a.costCount, 2);
});
test('cumulative rounding balances fractions and skips zero-byte allocation', () => {
  const three = [1, 6, 99].map((bytes) => ({ bytes, kind: 'user', textEstimate: 1 }));
  assert.equal(
    apportion(7, three).reduce((s, x) => s + x.tokens, 0),
    7
  );
  assert.equal(apportion(0, three)[0].tokens, 0);
  assert.equal(apportion(2, [{ bytes: 0 }])[0].tokens, null);
});
test('large images neither dominate tool token estimates nor take residual tokens', () => {
  const rows = [
    { ...call(0, 0, 100), inputTokens: 416909 },
    { ...call(1, 150, 210), inputTokens: 429728 },
  ];
  const a = run(
    rows,
    [
      { ...block('pic', 'image', [0, 1], null, 3011364), kind: 'image', textBytes: 0 },
      { ...block('text', 'read', [0, 1], null, 120000), textEstimate: 30000 },
    ],
    [1]
  );
  assert.equal(a.opaque.length, 1);
  assert.equal(a.peak, 429728);
  assert.equal(a.unallocated, 429728);
  assert.equal(a.rows[0].unallocated, 0);
  assert.equal(a.rows[1].unallocated, 429728);
  assert.deepEqual(
    a.ranking.map((r) => r.block.id),
    ['text']
  );
  assert.equal(a.rows[0].allocations[0].tokens, null);
  assert.equal(
    a.share.reduce((s, x) => s + x.value, 0),
    416909
  );
  assert.equal(a.share[0].raw, 30000);
});
test('sort on a copy with null last and do not export formula payloads or prompt text', () => {
  const a = run([
    { ...call(0, 0, 100), cost: null },
    { ...call(1, 200, 400), modelID: '=SUM(1,2)', firstUserQuery: 'never export' },
  ]);
  assert.equal(sortedRows(a.rows, 'cost')[0].i, 1);
  assert.equal(a.rows[0].i, 0);
  const csv = requestCsv(a.rows, ['ID']);
  assert.ok(csv.includes("'=SUM(1,2)"));
  assert.ok(!csv.includes('never export'));
});
