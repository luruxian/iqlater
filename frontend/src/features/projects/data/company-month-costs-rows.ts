// 职责: 把公司本月费用汇总转换成展示行（纯函数）。
// 关联文件:
//   frontend/src/features/projects/data/company-month-costs.ts
//   frontend/src/features/projects/components/company-month-costs.tsx
// 注意事项:
//   不得 import 任何模块。未知归类显示为“其他”，不能丢掉，否则各行相加不等于合计。

export type CompanyCostLine = { kind: string; cost: number; unpricedCount: number };
export type CompanyMonthCosts = { lines: CompanyCostLine[]; totalCost: number; unpricedCount: number };
export type CostRow = { labelKey: string; cost: number; unpricedCount: number; total: boolean };

const KINDS = ['departments', 'archived_departments', 'deleted_departments', 'token_diagnosis', 'channel_test', 'other'];

export function costRows(data: CompanyMonthCosts): CostRow[] {
  return [
    ...data.lines.map((line) => ({
      labelKey: `projects.costs.${KINDS.includes(line.kind) ? line.kind : 'other'}`,
      cost: line.cost,
      unpricedCount: line.unpricedCount,
      total: false,
    })),
    { labelKey: 'projects.costs.total', cost: data.totalCost, unpricedCount: data.unpricedCount, total: true },
  ];
}
