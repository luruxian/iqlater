import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

// Transpile and execute the real project-budget-display.ts so the display rules are tested.
const source = readFileSync(new URL('./project-budget-display.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const { budgetRatio, bannerKind } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`
);

test('budgetRatio', () => {
  assert.equal(budgetRatio(40, 50), 0.8);
  assert.equal(budgetRatio(1, 0), null);
  assert.equal(budgetRatio(1, null), null);
});

test('bannerKind', () => {
  const b = (level, suspended = false) => ({ level, suspended });
  assert.equal(bannerKind(b('none')), 'hidden');
  assert.equal(bannerKind(b('normal')), 'info');
  assert.equal(bannerKind(b('warning')), 'warning');
  assert.equal(bannerKind(b('exceeded')), 'danger');
  assert.equal(bannerKind(b('none', true)), 'suspended');
  assert.equal(bannerKind(b('exceeded', true)), 'suspended');
});
