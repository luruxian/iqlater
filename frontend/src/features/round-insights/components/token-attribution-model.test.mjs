// 职责: 校验输入归因的分母、缺失值、权限与避免跨维度重复计算的建议。
// 关联文件:
//   frontend/src/features/round-insights/components/token-attribution-model.ts
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import {
  attributionFindings,
  dimensions,
  inputComposition,
  isUnused,
  mcpStatus,
  metricBase,
  metrics,
  rankSources,
  toolSource,
} from './token-attribution-model.ts';

const row = (name, props = {}) => ({
  name,
  dimension: 'tool',
  raw: 30,
  first: 10,
  repeated: 40,
  definitions: 10,
  arguments: 10,
  results: 30,
  calls: 1,
  occurrences: 3,
  unused: false,
  cost: 0.25,
  ...props,
});
const data = {
  total: 4,
  measured: 3,
  processed: 4,
  covered: 3,
  input: 600,
  coveredInput: 600,
  first: 100,
  repeated: 500,
  priced: 2,
  inputCost: 1,
  totalCost: 2,
  canInspect: true,
  truncated: false,
  rows: [
    row('foo'),
    row('bar', { first: 5, repeated: 60, raw: 12, cost: null }),
    row('foo', { dimension: 'mcp' }),
    row('demo.md', { dimension: 'file' }),
  ],
};

test('MCP state distinguishes missing markers from definitions, activity, hidden identities and partial scans', () => {
  const named = row('demo', { dimension: 'mcp', calls: 0, results: 0 });
  const plain = [row('read'), row('other', { calls: 0 }), row('')];
  const sample = { ...data, rows: plain };
  assert.deepEqual(mcpStatus(sample), { state: 'none', services: 0, calls: 0, tools: 2, used: 1 });
  assert.equal(mcpStatus({ ...sample, processed: 2 }).state, 'pending');
  assert.equal(mcpStatus({ ...sample, truncated: true }).state, 'pending');
  for (const [overrides, state] of [
    [{}, 'loaded'],
    [{ kind: 'mcp_deferred' }, 'deferred'],
    [{ kind: 'mcp_deferred', calls: 1 }, 'active'],
    [{ calls: 2 }, 'active'],
    [{ results: 4 }, 'results'],
    [{ name: '', calls: 3 }, 'unknown'],
  ]) {
    assert.equal(mcpStatus({ ...sample, rows: [...plain, { ...named, ...overrides }] }).state, state);
  }
  assert.deepEqual(toolSource(row('mcp__demo_tools__read')), { label: 'mcp', server: 'demo_tools', tool: 'read' });
  assert.equal(toolSource(row('list_mcp_resources')).label, 'tool');
  assert.equal(toolSource(row('read')).label, 'tool');
  assert.equal(toolSource(row('read', { kind: 'harness_tool' })).label, 'harness_tool');
  assert.equal(toolSource(row('exec_command', { kind: 'codex_tool' })).label, 'codex_tool');
  assert.equal(toolSource(row('', { kind: 'mcp_tool' })).label, 'mcp');
});

test('all metrics use the covered scope rather than visible rows or raw input as denominator', () => {
  assert.deepEqual(
    metrics.map((m) => metricBase(data, m)),
    [600, 100, 500, 1]
  );
  for (const [metric, value, share] of [
    ['total', 50, 50 / 600],
    ['first', 10, 0.1],
    ['repeated', 40, 0.08],
    ['cost', 0.25, 0.25],
  ]) {
    const list = rankSources(data, 'tool', metric);
    const foo = list.find((x) => x.row.name === 'foo');
    assert.equal(foo.value, value);
    assert.equal(foo.share, share);
    assert.equal(list[0].row.name, metric === 'repeated' || metric === 'total' ? 'bar' : 'foo');
  }
  assert.equal(data.rows[0].name, 'foo');
  assert.equal(rankSources({ ...data, canInspect: false }, 'file', 'first').length, 0);
  assert.equal(rankSources(data, 'file', 'first').length, 1);
});

test('empty input, null costs, zero cost and activity without usage are distinct', () => {
  const unavailable = { ...data, covered: 0 };
  for (const m of metrics) {
    assert.equal(metricBase(unavailable, m), null);
    assert.deepEqual(rankSources(unavailable, 'tool', m), []);
  }
  assert.deepEqual(attributionFindings(unavailable), []);
  assert.equal(metricBase({ ...data, priced: 0 }, 'cost'), null);
  const zero = {
    ...data,
    inputCost: 0,
    rows: [row('missing', { raw: 0, first: 0, repeated: 0, cost: null }), row('zero', { first: 0, repeated: 0, cost: 0 })],
  };
  for (const m of metrics) {
    const rows = rankSources(zero, 'tool', m);
    assert.equal(rows[0].value, 0);
    assert.equal(rows[1].value, null);
    assert.equal(rows[1].share, null);
    if (m === 'cost') assert.equal(rows[0].share, null);
  }
});

test('only complete evidence supports an unused definition, not a missing usage record alone', () => {
  const v = row('x', { unused: true, calls: 0 });
  assert.equal(isUnused(data, v), true);
  for (const props of [{ truncated: true }, { processed: 3 }, { covered: 2 }, { covered: 0, measured: 0 }])
    assert.equal(isUnused({ ...data, ...props }, v), false);
  for (const props of [{ unused: false }, { calls: 1 }, { name: '' }, { dimension: 'file' }, { definitions: 0 }])
    assert.equal(isUnused(data, { ...v, ...props }), false);
});

test('suggestions link the largest contributor and never add tool plus MCP parent totals', () => {
  const unused = { calls: 0, unused: true, results: 0 };
  const rows = [
    row('read'),
    row('small', unused),
    row('large', { ...unused, definitions: 25 }),
    row('parent', { ...unused, dimension: 'mcp', definitions: 35 }),
    row('detail', { dimension: 'detail' }),
    row('hidden', { dimension: 'file', first: 800, results: 800, repeated: 800 }),
  ];
  const suggestions = attributionFindings({ ...data, rows, canInspect: false });
  assert.deepEqual(
    suggestions.map((s) => [s.type, s.row.name, s.value]),
    [
      ['main', 'detail', 50],
      ['repeat', 'detail', 40],
      ['results', 'read', 30],
      ['unused', 'large', 35],
    ]
  );
  assert.equal(suggestions.at(-1).items, 2);
  const onlyMcp = attributionFindings({ ...data, rows: [rows[3]] });
  assert.equal(onlyMcp[0].value, 35);
  assert.equal(onlyMcp[0].items, 1);
});

test('empty v1 findings do not re-enable the legacy row heuristics', () => {
  assert.ok(attributionFindings(data).length > 0);
  assert.deepEqual(attributionFindings({ ...data, facts: { findings: [] } }), []);
});

const detail = (kind, first, repeated = 0) => row('', { dimension: 'detail', kind, first, repeated });
test('composition uses only calibrated detail, groups equal kinds and preserves the exact remainder', () => {
  const rows = [...data.rows, detail('a', 50, 100), detail('b', 50, 50), detail('c', 0, 80), detail('d', 0, 70), detail('e', 0, 60), detail('a', 0, 140)];
  const parts = inputComposition({ ...data, rows });
  assert.deepEqual(parts.map((p) => [p.row?.kind, p.tokens]), [['a', 290], ['b', 100], ['c', 80], [undefined, 130]]);
  assert.equal(parts.reduce((n, p) => n + p.tokens, 0), 600);
  assert.equal(parts.reduce((n, p) => n + p.basisPoints, 0), 10000);
});

test('largest remainder rounds to exactly 100.00%, including ties and tiny categories', () => {
  const shares = (...values) => {
    const first = values.reduce((a, b) => a + b, 0);
    const rows = values.map((n, i) => detail(String(i), n));
    return inputComposition({ ...data, rows, first, repeated: 0, coveredInput: first }).map((p) => p.basisPoints);
  };
  assert.deepEqual(shares(1, 1, 1), [3334, 3333, 3333]);
  assert.deepEqual(shares(1, 2, 4), [5714, 2857, 1429]);
  assert.deepEqual(shares(0, 3), [10000]);
  assert.deepEqual(shares(1, Number.MAX_SAFE_INTEGER - 1), [10000, 0]);
});

test('a capped file ranking does not hide balanced input details for 519 requests', () => {
  const counts = [172363932, 33541995, 10586186, 6402769, 2229461, 1410781, 1094793, 695832, 572913, 75567];
  const rows = [...counts.map((n, i) => detail(String(i), 100, n - 100)), ...Array.from({ length: 200 }, (_, i) => row(`file-${i}`, { dimension: 'file' }))];
  const report = { ...data, rows, truncated: true, total: 519, processed: 519, covered: 519, first: 1000, repeated: 228973229, coveredInput: 228974229 };
  assert.deepEqual(inputComposition(report).map((p) => p.basisPoints), [7528, 1465, 462, 545]);
  assert.deepEqual(inputComposition({ ...report, rows: rows.slice(1) }), []);
});

test('composition is hidden for incomplete, missing, zero or inconsistent data', () => {
  const rows = [detail('a', 100, 500)];
  for (const change of [
    { processed: 3 }, { covered: 0 }, { coveredInput: 0 }, { coveredInput: undefined },
    { rows: data.rows }, { rows: [detail('a', 100, 499)] }, { rows: [detail('a', 100, 501)] },
    { rows: [detail('a', 200, 400)] }, { rows: [detail('a', -1, 500), detail('b', 101)] },
  ]) assert.deepEqual(inputComposition({ ...data, rows, ...change }), []);
});

test('all attribution and advice labels and interpolation variables are paired in both locales', () => {
  const load = (lang) => JSON.parse(readFileSync(new URL(`../../../locales/${lang}/roundInsights.json`, import.meta.url), 'utf8'));
  const zh = load('zh-CN'),
    en = load('en');
  const keys = (locale) =>
    Object.keys(locale)
      .filter((key) => key.startsWith('roundInsights.attribution.') || key.startsWith('roundInsights.advice.'))
      .sort();
  const vars = (text) => (text.match(/{{[^}]+}}/g) ?? []).sort();
  assert.deepEqual(keys(zh), keys(en));
  for (const key of keys(zh)) assert.deepEqual(vars(zh[key]), vars(en[key]), key);
  for (const key of [...dimensions.map((g) => `group.${g}`), ...metrics.map((m) => `metric.${m}`)])
    assert.ok(zh[`roundInsights.attribution.${key}`]);
});
