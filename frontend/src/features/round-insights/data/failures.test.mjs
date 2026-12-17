import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

// Transpile and execute the real failures.ts so the rules are tested, not matched as text.
const source = readFileSync(new URL('./failures.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const {
  groupFailuresByLayer,
  flattenFailureItems,
  failureClassLabelKey,
  failureLayerLabelKey,
  isKnownFailureClass,
  toolOutcomeTone,
} = await import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`);

const f = (layer, cls, confidence, count) => ({ layer, class: cls, confidence, count });

test('groupFailuresByLayer orders layers and splits certain from inferred', () => {
  const groups = groupFailuresByLayer([
    f('tool', 'exit_code', 'certain', 18),
    f('tool', 'error_text', 'inferred', 11),
    f('upstream', 'auth', 'certain', 22),
    f('upstream', 'unavailable', 'certain', 7),
    f('output', 'incomplete', 'certain', 4),
  ]);
  assert.deepEqual(
    groups.map((group) => group.layer),
    ['upstream', 'output', 'tool']
  );
  const tool = groups[2];
  assert.equal(tool.certain, 18);
  assert.equal(tool.inferred, 11);
  assert.equal(tool.total, 29);
  assert.equal(groups[0].items[0].class, 'auth');
  assert.equal(groups[0].items[0].inferred, false);
});

test('groupFailuresByLayer merges duplicates and drops empty, negative and invalid counts', () => {
  const groups = groupFailuresByLayer([
    f('upstream', 'auth', 'certain', 2),
    f('upstream', 'auth', 'certain', 3),
    f('upstream', 'timeout', 'certain', 0),
    f('upstream', 'other', 'certain', -4),
    f('upstream', 'rate_limit', 'certain', Number.NaN),
    f('output', 'incomplete', 'certain', null),
  ]);
  assert.equal(groups.length, 1);
  assert.equal(groups[0].total, 5);
  assert.equal(groups[0].items.length, 1);
});

test('groupFailuresByLayer handles empty, null and undefined input', () => {
  assert.deepEqual(groupFailuresByLayer([]), []);
  assert.deepEqual(groupFailuresByLayer(null), []);
  assert.deepEqual(groupFailuresByLayer(undefined), []);
  assert.deepEqual(flattenFailureItems([]), []);
});

test('any confidence other than certain is shown as inferred', () => {
  const groups = groupFailuresByLayer([f('tool', 'error_flag', 'inferred', 1), f('tool', 'error_flag', 'weird', 2), f('tool', 'error_flag', 'certain', 5)]);
  assert.equal(groups[0].certain, 5);
  assert.equal(groups[0].inferred, 3);
  assert.equal(groups[0].items.length, 2);
});

test('groupFailuresByLayer keeps unknown layers after the known ones', () => {
  const groups = groupFailuresByLayer([f('mystery', 'x', 'certain', 1), f('tool', 'exit_code', 'certain', 1), f('upstream', 'auth', 'certain', 1)]);
  assert.deepEqual(
    groups.map((group) => group.layer),
    ['upstream', 'tool', 'mystery']
  );
});

test('flattenFailureItems sorts by count descending across layers', () => {
  const items = flattenFailureItems([f('output', 'incomplete', 'certain', 4), f('upstream', 'auth', 'certain', 22), f('tool', 'exit_code', 'certain', 18)]);
  assert.deepEqual(
    items.map((item) => item.class),
    ['auth', 'exit_code', 'incomplete']
  );
});

test('label keys fall back instead of building keys that do not exist', () => {
  assert.equal(failureClassLabelKey('upstream', 'rate_limit'), 'roundInsights.failure.class.upstream.rate_limit');
  assert.equal(failureClassLabelKey('output', 'incomplete'), 'roundInsights.failure.class.output.incomplete');
  assert.equal(failureClassLabelKey('tool', 'error_text'), 'roundInsights.failure.class.tool.error_text');
  assert.equal(failureClassLabelKey('upstream', 'brand_new'), 'roundInsights.failure.class.unknown');
  assert.equal(failureClassLabelKey('tool', 'auth'), 'roundInsights.failure.class.unknown');
  assert.equal(failureClassLabelKey('tool', null), 'roundInsights.failure.class.unknown');
  assert.equal(failureLayerLabelKey('upstream'), 'roundInsights.failure.layer.upstream');
  assert.equal(failureLayerLabelKey('mystery'), 'roundInsights.failure.layer.unknown');
  assert.equal(isKnownFailureClass('upstream', 'other'), true);
  assert.equal(isKnownFailureClass('mystery', 'other'), false);
});

test('toolOutcomeTone never treats unknown or running as failure', () => {
  assert.equal(toolOutcomeTone('success', 'certain'), 'success');
  assert.equal(toolOutcomeTone('failure', 'certain'), 'failure-certain');
  assert.equal(toolOutcomeTone('failure', 'inferred'), 'failure-inferred');
  assert.equal(toolOutcomeTone('failure', 'none'), 'failure-inferred');
  assert.equal(toolOutcomeTone('running', 'none'), 'running');
  assert.equal(toolOutcomeTone('unknown', 'none'), 'unknown');
  assert.equal(toolOutcomeTone(null, null), 'unknown');
  assert.equal(toolOutcomeTone('whatever', 'certain'), 'unknown');
});
