import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

// Transpile and execute the real bars.ts so the rules are tested, not matched as text.
const source = readFileSync(new URL('./bars.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const { computeRoundBar, computeCallSegments, computeAxisTicks, MIN_CALL_BAR_PCT } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`
);

const approx = (actual, expected, epsilon = 1e-3) =>
  assert.ok(Math.abs(actual - expected) <= epsilon, `expected ${actual} ≈ ${expected}`);

test('computeRoundBar splits first token, generation, failed attempts and gaps against the row duration', () => {
  const bar = computeRoundBar({ durationMs: 1000, firstTokenMs: 100, modelMs: 600, failedMs: 100, gapMs: 300 });
  approx(bar.firstTokenPct, 10);
  approx(bar.generationPct, 40); // 600 - 100 - 100
  approx(bar.failedPct, 10);
  approx(bar.gapPct, 30);
  assert.ok(bar.totalPct <= 100);
  assert.equal(bar.compressed, false);
});

test('computeRoundBar returns empty segments for zero, missing or negative duration', () => {
  for (const durationMs of [0, -10, null, undefined, Number.NaN]) {
    const bar = computeRoundBar({ durationMs, firstTokenMs: 10, modelMs: 20, failedMs: 0, gapMs: 5 });
    assert.deepEqual(bar, {
      firstTokenPct: 0,
      generationPct: 0,
      failedPct: 0,
      gapPct: 0,
      totalPct: 0,
      compressed: false,
    });
  }
});

test('computeRoundBar treats null segments as 0 and never produces negatives', () => {
  const bar = computeRoundBar({ durationMs: 1000, firstTokenMs: null, modelMs: null, failedMs: -50, gapMs: undefined });
  assert.equal(bar.firstTokenPct, 0);
  assert.equal(bar.generationPct, 0);
  assert.equal(bar.failedPct, 0);
  assert.equal(bar.gapPct, 0);
});

test('computeRoundBar clamps generation at 0 when first token plus failed exceed model time', () => {
  const bar = computeRoundBar({ durationMs: 1000, firstTokenMs: 300, modelMs: 350, failedMs: 200, gapMs: 0 });
  assert.equal(bar.generationPct, 0);
  approx(bar.firstTokenPct, 30);
  approx(bar.failedPct, 20);
});

test('computeRoundBar compresses proportionally when segments would exceed 100%', () => {
  // parallel calls: modelMs and gaps together are longer than the round itself
  const bar = computeRoundBar({ durationMs: 1000, firstTokenMs: 200, modelMs: 1800, failedMs: 0, gapMs: 400 });
  assert.equal(bar.compressed, true);
  assert.ok(bar.totalPct <= 100 + 1e-9);
  assert.ok(bar.totalPct > 99.9);
  // 200 : 1600 : 0 : 400 ratio is preserved
  approx(bar.firstTokenPct / bar.gapPct, 0.5, 1e-2);
  approx(bar.generationPct / bar.gapPct, 4, 1e-2);
});

const START = '2026-12-01T10:00:00.000Z';
const at = (seconds) => new Date(Date.parse(START) + seconds * 1000).toISOString();

test('computeCallSegments positions a call and its first-token share on the round axis', () => {
  const segments = computeCallSegments({ startedAt: at(20), endedAt: at(40), firstTokenMs: 5000 }, null, START, 100_000);
  approx(segments.leftPct, 20);
  approx(segments.widthPct, 20);
  approx(segments.firstTokenPct, 5);
  approx(segments.generationPct, 15);
  assert.equal(segments.firstTokenKnown, true);
  assert.equal(segments.gapWidthPct, 0);
});

test('computeCallSegments draws the gap between the previous end and this start', () => {
  const segments = computeCallSegments({ startedAt: at(50), endedAt: at(60), firstTokenMs: null }, at(30), START, 100_000);
  approx(segments.gapLeftPct, 30);
  approx(segments.gapWidthPct, 20);
  assert.equal(segments.firstTokenKnown, false);
  assert.equal(segments.firstTokenPct, 0);
  approx(segments.generationPct, segments.widthPct);
});

test('computeCallSegments draws no gap for overlapping or unparseable previous calls', () => {
  const overlap = computeCallSegments({ startedAt: at(10), endedAt: at(20), firstTokenMs: 0 }, at(15), START, 100_000);
  assert.equal(overlap.gapWidthPct, 0);
  const invalid = computeCallSegments({ startedAt: at(10), endedAt: at(20), firstTokenMs: 0 }, 'nope', START, 100_000);
  assert.equal(invalid.gapWidthPct, 0);
});

test('computeCallSegments clamps first token to the call length and keeps the bar inside the axis', () => {
  const long = computeCallSegments({ startedAt: at(90), endedAt: at(150), firstTokenMs: 999_999 }, null, START, 100_000);
  assert.ok(long.leftPct + long.widthPct <= 100 + 1e-9);
  assert.ok(long.firstTokenPct <= long.widthPct);
  assert.ok(long.generationPct >= 0);

  const before = computeCallSegments({ startedAt: at(-10), endedAt: at(10), firstTokenMs: 0 }, at(-30), START, 100_000);
  assert.equal(before.leftPct, 0);
  assert.equal(before.gapWidthPct, 0);
});

test('computeCallSegments gives instant calls a visible minimum width', () => {
  const instant = computeCallSegments({ startedAt: at(10), endedAt: at(10), firstTokenMs: null }, null, START, 100_000);
  assert.equal(instant.widthPct, MIN_CALL_BAR_PCT);
  const reversed = computeCallSegments({ startedAt: at(10), endedAt: at(5), firstTokenMs: 100 }, null, START, 100_000);
  assert.equal(reversed.widthPct, MIN_CALL_BAR_PCT);
  assert.equal(reversed.firstTokenPct <= reversed.widthPct, true);
});

test('computeCallSegments returns null for zero duration or invalid times', () => {
  assert.equal(computeCallSegments({ startedAt: at(1), endedAt: at(2), firstTokenMs: null }, null, START, 0), null);
  assert.equal(computeCallSegments({ startedAt: at(1), endedAt: at(2), firstTokenMs: null }, null, START, null), null);
  assert.equal(computeCallSegments({ startedAt: 'x', endedAt: at(2), firstTokenMs: null }, null, START, 1000), null);
  assert.equal(computeCallSegments({ startedAt: at(1), endedAt: at(2), firstTokenMs: null }, null, 'x', 1000), null);
});

test('computeAxisTicks picks round steps and handles empty durations', () => {
  assert.deepEqual(computeAxisTicks(0), []);
  assert.deepEqual(computeAxisTicks(null), []);
  const ticks = computeAxisTicks(471_000); // 7m51s
  assert.equal(ticks[0].ms, 0);
  assert.equal(ticks[0].leftPct, 0);
  assert.ok(ticks.length >= 2 && ticks.length <= 9);
  assert.equal(ticks[1].ms, 60_000);
  assert.ok(ticks.every((tick) => tick.leftPct >= 0 && tick.leftPct <= 100));
  const tiny = computeAxisTicks(500);
  assert.deepEqual(tiny.map((tick) => tick.ms), [0]);
});
