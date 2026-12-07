// 职责: 把按成员的用量统计与成员月预算合并成展示行，并判定预算状态。
// 关联文件:
//   frontend/src/features/usage-statistics/data/member-budgets.ts
//   frontend/src/features/usage-statistics/data/usage-stats.ts
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   纯函数且不得 import 任何模块，测试直接转译并执行本文件。
//   恰好等于预算不算超额；预算为 0 且已有花费时 ratio 为 null。

export type BudgetStatus =
  | { kind: 'unset' }
  | { kind: 'within'; ratio: number }
  | { kind: 'over'; ratio: number | null };

export interface UsageRowInput {
  userId: string;
  userName: string;
  requestCount: number;
  totalTokens: number;
  totalCost: number;
  failedCount?: number;
  retryCount?: number;
}

export interface BudgetRowInput {
  userID: string;
  userName: string;
  isOwner: boolean;
  monthlyBudget: number | null;
  monthSpent: number;
  monthUnpricedCount: number;
  suspended: boolean;
}

export interface MemberUsageRow {
  userId: string;
  userName: string;
  requestCount: number;
  totalTokens: number;
  totalCost: number;
  failedCount: number;
  retryCount: number;
  budget: {
    monthlyBudget: number | null;
    monthSpent: number;
    monthUnpricedCount: number;
    suspended: boolean;
    isOwner: boolean;
  } | null;
}

export function budgetStatus(spent: number, budget: number | null | undefined): BudgetStatus {
  if (budget === null || budget === undefined) {
    return { kind: 'unset' };
  }
  if (budget === 0) {
    return spent > 0 ? { kind: 'over', ratio: null } : { kind: 'within', ratio: 0 };
  }
  const ratio = spent / budget;
  return spent > budget ? { kind: 'over', ratio } : { kind: 'within', ratio };
}

export function mergeMemberUsageRows(usage: UsageRowInput[], budgets: BudgetRowInput[]): MemberUsageRow[] {
  const rows = new Map<string, MemberUsageRow>();

  for (const u of usage) {
    rows.set(u.userId, {
      userId: u.userId,
      userName: u.userName,
      requestCount: u.requestCount,
      totalTokens: u.totalTokens,
      totalCost: u.totalCost,
      failedCount: u.failedCount ?? 0,
      retryCount: u.retryCount ?? 0,
      budget: null,
    });
  }

  for (const b of budgets) {
    const budget = {
      monthlyBudget: b.monthlyBudget,
      monthSpent: b.monthSpent,
      monthUnpricedCount: b.monthUnpricedCount,
      suspended: b.suspended,
      isOwner: b.isOwner,
    };
    const existing = rows.get(b.userID);
    if (existing) {
      existing.budget = budget;
    } else {
      rows.set(b.userID, {
        userId: b.userID,
        userName: b.userName,
        requestCount: 0,
        totalTokens: 0,
        totalCost: 0,
        failedCount: 0,
        retryCount: 0,
        budget,
      });
    }
  }

  return [...rows.values()].sort(
    (a, b) => b.requestCount - a.requestCount || (a.userName < b.userName ? -1 : a.userName > b.userName ? 1 : 0)
  );
}
