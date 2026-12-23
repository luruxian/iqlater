import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

const js = (file) =>
  ts.transpileModule(readFileSync(new URL(file, import.meta.url), 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
  }).outputText;
const url = (source) => `data:text/javascript;base64,${Buffer.from(source).toString('base64')}`;
const { windowAnalysis, windowTrend, windowParts, isAttachment, showTileLabel, windowRatio, cells, rects, matchesSource, detailFilter } =
  await import(url(js('./context-window-layout.ts').replace('../data/attribution', url(js('../data/attribution.ts')))));
test('unknown capacity never fabricates a percentage', () => {
  assert.equal(windowRatio(558, 0), null);
  assert.equal(windowRatio(null, 1000000), null);
  assert.equal(windowRatio(0, 1000), 0);
  assert.equal(windowRatio(558, 1000000), 0.000558);
});
test('400-cell mixed fills retain tiny inputs and reconcile with area', () => {
  const a = [{ value: 310 }, { value: 248 }];
  for (const p of [0, 0.000558, 0.4, 1]) {
    const result = cells(a, p);
    assert.equal(result.length, 400);
    for (const list of result) {
      assert.ok(Math.abs(list.reduce((s, r) => s + r.to - r.from, 0) - 1) < 1e-8);
    }
    assert.ok(
      Math.abs(
        result
          .flat()
          .filter((x) => x.item)
          .reduce((s, x) => s + x.to - x.from, 0) -
          400 * p
      ) < 1e-8
    );
    for (const order of [false, true]) assert.ok(Math.abs(rects(a, p, order).reduce((s, r) => s + r.width * r.height, 0) - 1) < 1e-8);
  }
});
test('allocations preserve zero vs unknown; no false delta across missing bodies', () => {
  const steps = [['a'], ['a', 'b'], [], ['a'], ['b']].map((blockIDs, i) => ({ requestID: String(i), available: i !== 2, blockIDs }));
  const blocks = [
    { id: 'a', kind: 'user', bytes: 4000, textEstimate: 40 },
    { id: 'b', kind: 'skill', bytes: 60, textEstimate: 60 },
  ];
  const { rows, totals, observed } = windowAnalysis(
    { steps, blocks },
    [1, 0, 2, 3, 4].map((i) => ({ requestID: String(i), inputTokens: [100, 200, 0, null, 0][i] }))
  );
  assert.equal(totals.get('a'), 180);
  assert.equal(totals.get('b'), 120);
  assert.equal(observed.get('b'), 2);
  assert.deepEqual([...rows[1].added], ['b']);
  assert.equal(rows[3].comparable, false);
  assert.equal(rows[3].entries[0].share, null);
  assert.equal(rows[3].rawTotal, 40);
  assert.equal(windowTrend(rows, false, false)[3].estimated, true);
  assert.equal(windowTrend(rows, false, false)[3].sum, 40);
  assert.equal(windowTrend(rows, false, true)[3].sum, null);
  assert.equal(windowTrend(rows, false, false)[4].sum, 0);
  assert.deepEqual(rows[4].removed, ['a']);
});
test('103 calls: input peak and all bar heights are based on usage before parsing', () => {
  const steps = Array.from({ length: 103 }, (_, i) => ({
    requestID: `${i}`,
    available: i < 88,
    state: i < 88 ? 'ready' : 'deferred',
    blockIDs: i < 88 ? ['a'] : [],
  }));
  const calls = steps.map((s, i) => ({ requestID: s.requestID, inputTokens: i === 102 ? 436853 : i === 89 ? 429728 : 427141 }));
  const { rows, peak } = windowAnalysis({ steps, blocks: [{ id: 'a', kind: 'user', bytes: 600 }] }, calls);
  assert.equal(peak, 436853);
  const full = windowTrend(rows, false, false);
  assert.equal(full[89].bands.get('pending'), 429728);
  assert.equal(full[102].sum, 436853);
  full.forEach((r, i) => assert.equal(r.sum, calls[i].inputTokens));
  assert.equal(windowTrend(rows, false, true)[89].sum, null);
  assert.equal(windowTrend(rows, true, false)[89].sum, null);
});
test('11 images: count bytes only in byte mode, never invent media token shares', () => {
  const blocks = Array.from({ length: 11 }, (_, i) => ({
    id: `img-${i}`,
    kind: 'image',
    bytes: i === 0 ? 3011364 - 10 * 270000 : 270000,
    textBytes: 0,
  }));
  blocks.push({ id: 'text', kind: 'user', bytes: 2000, textBytes: 1850, textEstimate: 510 });
  const { rows, totals } = windowAnalysis({ steps: [{ available: true, requestID: '1', blockIDs: blocks.map((b) => b.id) }], blocks }, [
    { requestID: '1', inputTokens: 416909 },
  ]);
  assert.equal(blocks.filter(isAttachment).length, 11);
  assert.equal(rows[0].groups.get('image'), 3011364);
  assert.equal(rows[0].unknown, 11);
  assert.equal(rows[0].rawTotal, 510);
  assert.deepEqual(windowParts(rows[0], false, false, false).legend, [{ kind: 'user', raw: 510, value: 416909 }]);
  assert.equal(windowParts(rows[0], false, true, false).legend.find((u) => u.kind === 'image').raw, null);
  assert.equal(totals.has('img-0'), false);
  assert.equal(windowTrend(rows, true, false)[0].sum, 3013364);
  assert.equal(windowTrend(rows, false, false)[0].sum, 416909);
  assert.equal(windowTrend(rows, false, true)[0].sum, 416909);
});
test('raw legend, anchored geometry, source drilldown, order and trend use the same blocks', () => {
  const blocks = [
    { id: 'a', kind: 'tool_result', bytes: 5, textEstimate: 120 },
    { id: 'b', kind: 'image', action: 'tool_attachment', width: 1536, height: 960, bytes: 3000000, textEstimate: 0 },
    { id: 'c', kind: 'summary', bytes: 5, textEstimate: 1000 },
  ];
  const steps = [['a'], ['a', 'b', 'c']].map((blockIDs, i) => ({ requestID: String(i), available: true, blockIDs }));
  const { rows } = windowAnalysis({ blocks, steps }, [
    { requestID: '0', inputTokens: 2000 },
    { requestID: '1', inputTokens: 500 },
  ]);
  const r = rows[1];
  assert.equal(r.rawTotal, 2000);
  const { legend, units } = windowParts(r, false, false, true);
  assert.deepEqual(legend, [
    { kind: 'inject', raw: 1000, value: 250 },
    { kind: 'tool_result', raw: 1000, value: 250 },
  ]);
  assert.deepEqual(
    units.map((u) => [u.block.id, u.raw, u.value]),
    [
      ['a', 120, 30],
      ['b', 880, 220],
      ['c', 1000, 250],
    ]
  );
  for (const detailed of [true, false]) {
    const { units } = windowParts(r, false, detailed, false);
    const bands = windowTrend(rows, false, false, detailed)[1].bands;
    for (const u of units) assert.equal(bands.get(u.kind), u.value);
    assert.equal(windowTrend(rows, false, true, detailed)[1].sum, 470);
  }
  assert.equal(windowParts(r, true, true, false).legend[0].value, 3000000);
});
test('user and tool images remain distinct in details, byte mode, order and timeline', () => {
  const blocks = ['attachment', 'tool_attachment'].map((action, i) => ({
    kind: 'image',
    action,
    id: String(i),
    bytes: 40000,
    textEstimate: 0,
    width: 544,
    height: 544,
  }));
  const steps = [{ available: true, requestID: 'r', blockIDs: ['0', '1'] }];
  const { rows } = windowAnalysis({ steps, blocks }, [{ requestID: 'r', inputTokens: 200 }]);
  const ids = (filter) => blocks.filter((b) => matchesSource(b, filter)).map((b) => b.id);
  assert.deepEqual(ids('image'), ['0', '1']);
  assert.deepEqual(ids(detailFilter('image')), ['0']);
  assert.deepEqual(ids('tool_attachment:image'), ['1']);
  assert.deepEqual(ids('group:user'), ['0']);
  assert.deepEqual(ids('group:tool_result'), ['1']);
  assert.deepEqual(
    windowParts(rows[0], false, false, false).legend.map((p) => p.kind),
    ['user', 'tool_result']
  );
  for (const bytes of [true, false]) {
    const { legend, units } = windowParts(rows[0], bytes, true, true);
    for (const list of [legend, units]) {
      assert.deepEqual(
        list.map((p) => p.kind),
        ['image', 'tool_attachment:image']
      );
      assert.deepEqual(
        list.map((p) => p.raw),
        bytes ? [40000, 40000] : [188, 188]
      );
    }
    assert.deepEqual([...windowTrend(rows, bytes, false, true)[0].bands.keys()], ['image', 'tool_attachment:image']);
  }
});
test('missing usage never plots a full-height bar; suppress tile labels based on actual pixels', () => {
  const { rows, peak } = windowAnalysis(
    { steps: [{ available: true, requestID: '1', blockIDs: ['a'] }], blocks: [{ id: 'a', kind: 'file', bytes: 50000 }] },
    [{ requestID: '1', inputTokens: null }]
  );
  assert.equal(peak, null);
  assert.equal(windowTrend(rows, false, false)[0].sum, null);
  assert.equal(windowTrend(rows, true, false)[0].sum, 50000);
  assert.equal(showTileLabel(100, 120), false);
  assert.equal(showTileLabel(220, 48), false);
  assert.equal(showTileLabel(160, 90), true);
  for (const kind of ['audio', 'video', 'file', 'image']) assert.equal(isAttachment({ kind }), true);
  for (const kind of ['tool_result', 'other', 'opaque']) assert.equal(isAttachment({ kind }), false);
});
