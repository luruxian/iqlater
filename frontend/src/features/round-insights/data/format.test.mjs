import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

// Transpile and execute the real format.ts so the rules are tested, not matched as text.
const source = readFileSync(new URL('./format.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const { formatDurationMs, formatTokenCount, formatPercent, ratioOf, shortId, formatClockTime, formatDateTime } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`
);

test('formatDurationMs formats seconds, minutes and hours', () => {
  assert.equal(formatDurationMs(872_000), '14m 32s');
  assert.equal(formatDurationMs(48_000), '48s');
  assert.equal(formatDurationMs(1200), '1.2s');
  assert.equal(formatDurationMs(1000), '1s');
  assert.equal(formatDurationMs(350), '350ms');
  assert.equal(formatDurationMs(300_000), '5m');
  assert.equal(formatDurationMs(3_900_000), '1h 5m');
  assert.equal(formatDurationMs(7_200_000), '2h');
});

test('formatDurationMs handles zero, rounding boundaries and unknown', () => {
  assert.equal(formatDurationMs(0), '0s');
  assert.equal(formatDurationMs(9_960), '10s');
  assert.equal(formatDurationMs(59_600), '1m');
  assert.equal(formatDurationMs(999.6), '1s');
  assert.equal(formatDurationMs(null), '-');
  assert.equal(formatDurationMs(undefined), '-');
  assert.equal(formatDurationMs(Number.NaN), '-');
  assert.equal(formatDurationMs(-5), '-');
});

test('formatTokenCount compacts and keeps unknown distinct from zero', () => {
  assert.equal(formatTokenCount(0), '0');
  assert.equal(formatTokenCount(812), '812');
  assert.equal(formatTokenCount(9500), '9.5k');
  assert.equal(formatTokenCount(41_300), '41k');
  assert.equal(formatTokenCount(301_000), '301k');
  assert.equal(formatTokenCount(3_800_000), '3.8M');
  assert.equal(formatTokenCount(999_700), '1M');
  assert.equal(formatTokenCount(2_100_000_000), '2.1B');
  assert.equal(formatTokenCount(null), '-');
  assert.equal(formatTokenCount(undefined), '-');
  assert.equal(formatTokenCount(-1), '-');
});

test('formatPercent and ratioOf never turn unknown into zero', () => {
  assert.equal(formatPercent(0.834), '83%');
  assert.equal(formatPercent(0.1234, 1), '12.3%');
  assert.equal(formatPercent(0), '0%');
  assert.equal(formatPercent(null), '-');
  assert.equal(formatPercent(Number.NaN), '-');
  assert.equal(ratioOf(1, 4), 0.25);
  assert.equal(ratioOf(0, 4), 0);
  assert.equal(ratioOf(1, 0), null);
  assert.equal(ratioOf(null, 4), null);
  assert.equal(ratioOf(1, null), null);
});

test('shortId keeps short ids and truncates long ones', () => {
  assert.equal(shortId('gid://axonhub/Trace/12'), '12');
  assert.equal(shortId('abc'), 'abc');
  assert.equal(shortId('trace-0123456789abcdef'), 'trace-01234…');
  assert.equal(shortId(null), '-');
  assert.equal(shortId(''), '-');
});

test('formatClockTime and formatDateTime use local time and treat invalid input as unknown', () => {
  const iso = new Date(2026, 11, 1, 4, 5, 6).toISOString();
  assert.equal(formatClockTime(iso), '04:05:06');
  assert.equal(formatDateTime(iso), '2026-12-01 04:05:06');
  assert.equal(formatClockTime('nope'), '-');
  assert.equal(formatClockTime(null), '-');
  assert.equal(formatDateTime(undefined), '-');
});