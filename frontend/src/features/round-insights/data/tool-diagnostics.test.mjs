import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

const { outputText } = ts.transpileModule(readFileSync(new URL('./tool-diagnostics.ts', import.meta.url), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.ESNext },
});
const { toolTotals, categoryKey } = await import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`);

test('tool totals keep inferred failures, running and unknown separate from success', () => {
  assert.deepEqual(
    toolTotals([
      { calls: 4, certainFailures: 1, inferredFailures: 0, running: 1, unknown: 1 },
      { calls: 3, certainFailures: 0, inferredFailures: 1, running: 0, unknown: 0 },
    ]),
    { calls: 7, certain: 1, inferred: 1, running: 1, unknown: 1, success: 3 }
  );
});
test('diagnostic category accepts known values and falls back without interpolating arbitrary text', () => {
  assert.equal(categoryKey('test_failed'), 'roundInsights.diagnostic.category.test_failed');
  for (const key of [null, 'unexpected', '__proto__']) assert.equal(categoryKey(key), 'roundInsights.diagnostic.category.other');
});
test('normal detail query does not request tool payloads', () => {
  const src = readFileSync(new URL('./round-insights.ts', import.meta.url), 'utf8');
  const detail = src.split('const ROUND_INSIGHT_QUERY = `')[1].split('`;')[0];
  assert.match(detail, /\bcategory\b/);
  assert.doesNotMatch(detail, /\b(description|command|errorExcerpt|output|roundToolDiagnostic)\b/);
});
