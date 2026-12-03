// 职责: 部门月预算的纯展示规则（用量比例、横幅类型）。
// 关联文件:
//   frontend/src/features/projects/data/project-budgets.ts
// 注意事项:
//   不得 import 任何模块，测试直接转译本文件执行。

export type ProjectBudgetLevel = 'none' | 'normal' | 'warning' | 'exceeded';

export type BannerKind = 'hidden' | 'info' | 'warning' | 'danger' | 'suspended';

/** 已用 / 预算；预算未设置或为 0 时无意义，返回 null。 */
export function budgetRatio(spent: number, budget: number | null): number | null {
  if (budget === null || budget === 0) return null;
  return spent / budget;
}

/** 手动暂停优先于预算等级。 */
export function bannerKind(b: { suspended: boolean; level: ProjectBudgetLevel }): BannerKind {
  if (b.suspended) return 'suspended';
  switch (b.level) {
    case 'normal':
      return 'info';
    case 'warning':
      return 'warning';
    case 'exceeded':
      return 'danger';
    default:
      return 'hidden';
  }
}
