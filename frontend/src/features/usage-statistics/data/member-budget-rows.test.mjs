import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

// Transpile and execute the real member-budget-rows.ts so the display rules are
// tested, not matched as source text.
const source = readFileSync(new URL('./member-budget-rows.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2023 },
});
const { budgetStatus, mergeMemberUsageRows } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`
);

test('budgetStatus', () => {
  assert.deepEqual(budgetStatus(10, null), { kind: 'unset' });
  assert.deepEqual(budgetStatus(10, undefined), { kind: 'unset' });
  assert.deepEqual(budgetStatus(188, 500), { kind: 'within', ratio: 0.376 });
  assert.deepEqual(budgetStatus(500, 500), { kind: 'within', ratio: 1 });
  assert.deepEqual(budgetStatus(612.4, 500).kind, 'over');
  assert.deepEqual(budgetStatus(0, 0), { kind: 'within', ratio: 0 });
  assert.deepEqual(budgetStatus(1, 0), { kind: 'over', ratio: null });
});

test('mergeMemberUsageRows keeps members without usage and former members without budget', () => {
  const usage = [
    { userId: 'u1', userName: '张三', requestCount: 812, totalTokens: 100, totalCost: 9 },
    { userId: 'u9', userName: '离职者', requestCount: 5, totalTokens: 10, totalCost: 1 },
  ];
  const budgets = [
    { userID: 'u1', userName: '张三', isOwner: false, monthlyBudget: 500, monthSpent: 188, monthUnpricedCount: 0, suspended: false },
    { userID: 'u6', userName: '赵六', isOwner: true, monthlyBudget: null, monthSpent: 0, monthUnpricedCount: 2, suspended: true },
  ];
  const rows = mergeMemberUsageRows(usage, budgets);

  assert.deepEqual(rows.map((r) => r.userName), ['张三', '离职者', '赵六']);
  assert.equal(rows[0].budget.monthlyBudget, 500);
  assert.equal(rows[1].budget, null);
  assert.equal(rows[2].requestCount, 0);
  assert.equal(rows[2].totalCost, 0);
  assert.deepEqual(rows[2].budget, {
    monthlyBudget: null,
    monthSpent: 0,
    monthUnpricedCount: 2,
    suspended: true,
    isOwner: true,
  });
});

test('mergeMemberUsageRows carries failure and retry counts and defaults them to 0', () => {
  const usage = [
    { userId: 'u1', userName: '张三', requestCount: 4, totalTokens: 0, totalCost: 0, failedCount: 2, retryCount: 5 },
    { userId: 'u2', userName: '李四', requestCount: 1, totalTokens: 0, totalCost: 0 },
  ];
  const budgets = [
    { userID: 'u3', userName: '王五', isOwner: false, monthlyBudget: null, monthSpent: 0, monthUnpricedCount: 0, suspended: false },
  ];
  const rows = mergeMemberUsageRows(usage, budgets);

  assert.deepEqual(
    rows.map((r) => [r.userId, r.failedCount, r.retryCount]),
    [['u1', 2, 5], ['u2', 0, 0], ['u3', 0, 0]]
  );
});

test('mergeMemberUsageRows breaks request-count ties by name ascending', () => {
  const usage = [
    { userId: 'b', userName: 'Bob', requestCount: 3, totalTokens: 0, totalCost: 0 },
    { userId: 'a', userName: 'Alice', requestCount: 3, totalTokens: 0, totalCost: 0 },
  ];
  assert.deepEqual(mergeMemberUsageRows(usage, []).map((r) => r.userId), ['a', 'b']);
});
