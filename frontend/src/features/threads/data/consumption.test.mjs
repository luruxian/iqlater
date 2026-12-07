import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

// Transpile and execute the real consumption.ts so the rules are tested, not matched as text.
const source = readFileSync(new URL('./consumption.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const { exceededDimensions, sortingToThreadOrder, highConsumptionWhere, effectiveThreshold } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`
);

test('exceededDimensions lists the exceeded dimensions', () => {
  assert.deepEqual(exceededDimensions('both'), ['cost', 'tokens']);
  assert.deepEqual(exceededDimensions('cost'), ['cost']);
  assert.deepEqual(exceededDimensions('tokens'), ['tokens']);
  assert.deepEqual(exceededDimensions('none'), []);
});

test('sortingToThreadOrder maps consumption columns to order fields', () => {
  assert.deepEqual(sortingToThreadOrder([{ id: 'totalCost', desc: true }]), { field: 'TOTAL_COST', direction: 'DESC' });
  assert.deepEqual(sortingToThreadOrder([{ id: 'totalTokens', desc: true }]), { field: 'TOTAL_TOKENS', direction: 'DESC' });
  assert.deepEqual(sortingToThreadOrder([{ id: 'costPerTurn', desc: false }]), { field: 'COST_PER_TURN', direction: 'ASC' });
  assert.deepEqual(sortingToThreadOrder([{ id: 'tokensPerTurn', desc: false }]), { field: 'TOKENS_PER_TURN', direction: 'ASC' });
});

test('sortingToThreadOrder falls back to CREATED_AT DESC', () => {
  const fallback = { field: 'CREATED_AT', direction: 'DESC' };
  assert.deepEqual(sortingToThreadOrder([]), fallback);
  assert.deepEqual(sortingToThreadOrder([{ id: 'unknown', desc: false }]), fallback);
});

test('highConsumptionWhere only filters when enabled', () => {
  assert.deepEqual(highConsumptionWhere(true), { highConsumptionNEQ: 'none' });
  assert.deepEqual(highConsumptionWhere(false), {});
});

test('sortingToThreadOrder maps createdAt', () => {
  assert.deepEqual(sortingToThreadOrder([{ id: 'createdAt', desc: false }]), { field: 'CREATED_AT', direction: 'ASC' });
});

test('effectiveThreshold never goes below the minimum line', () => {
  assert.equal(effectiveThreshold(null, 1), 1);
  assert.equal(effectiveThreshold(2.5, 1), 2.5);
  assert.equal(effectiveThreshold(0.8, 1), 1);
  assert.equal(effectiveThreshold(undefined, 250000), 250000);
});
