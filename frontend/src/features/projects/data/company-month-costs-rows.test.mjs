// 职责: 校验公司本月费用汇总的行顺序、文案键和合计行。
// 关联文件:
//   frontend/src/features/projects/data/company-month-costs-rows.ts
import assert from 'node:assert/strict';
import test from 'node:test';
import { costRows } from './company-month-costs-rows.ts';

const kinds = ['departments', 'archived_departments', 'deleted_departments', 'token_diagnosis', 'channel_test', 'other'];

test('every kind has its own label, in the order of the API, and the total comes last', () => {
  const lines = kinds.map((kind, i) => ({ kind, cost: i + 1, unpricedCount: i }));
  const rows = costRows({ lines, totalCost: 21, unpricedCount: 15 });
  assert.deepEqual(
    rows.map((r) => r.labelKey),
    [...kinds.map((k) => `projects.costs.${k}`), 'projects.costs.total']
  );
  assert.deepEqual(rows[3], { labelKey: 'projects.costs.token_diagnosis', cost: 4, unpricedCount: 3, total: false });
  assert.deepEqual(rows.at(-1), { labelKey: 'projects.costs.total', cost: 21, unpricedCount: 15, total: true });
});

test('an unknown kind is shown as other instead of a raw key', () => {
  const rows = costRows({ lines: [{ kind: 'brand_new', cost: 2, unpricedCount: 0 }], totalCost: 2, unpricedCount: 0 });
  assert.equal(rows[0].labelKey, 'projects.costs.other');
  assert.equal(rows[0].cost, 2);
});
