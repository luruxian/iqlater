// 职责: 会话消耗列表的纯函数：超标维度、排序状态到服务端排序、"只看高消耗"过滤条件。
// 关联文件:
//   frontend/src/features/threads/index.tsx
//   frontend/src/features/threads/components/thread-consumption-badge.tsx
//   frontend/src/features/threads/components/thread-consumption-banner.tsx
// 注意事项:
//   本文件不能 import 任何模块，测试通过转译后直接执行它。
//   未知列或空排序回落到 CREATED_AT DESC，与后端默认排序一致。

export type HighConsumptionLevel = 'none' | 'cost' | 'tokens' | 'both';

export type ThreadConsumptionOrderField = 'CREATED_AT' | 'TOTAL_COST' | 'TOTAL_TOKENS' | 'COST_PER_TURN' | 'TOKENS_PER_TURN';

const ORDER_FIELD_BY_COLUMN: Record<string, ThreadConsumptionOrderField> = {
  createdAt: 'CREATED_AT',
  totalCost: 'TOTAL_COST',
  totalTokens: 'TOTAL_TOKENS',
  costPerTurn: 'COST_PER_TURN',
  tokensPerTurn: 'TOKENS_PER_TURN',
};

export function exceededDimensions(level: HighConsumptionLevel): Array<'cost' | 'tokens'> {
  switch (level) {
    case 'both':
      return ['cost', 'tokens'];
    case 'cost':
      return ['cost'];
    case 'tokens':
      return ['tokens'];
    default:
      return [];
  }
}

export function sortingToThreadOrder(sorting: Array<{ id: string; desc: boolean }>): {
  field: ThreadConsumptionOrderField;
  direction: 'ASC' | 'DESC';
} {
  const primary = sorting[0];
  const field = primary ? ORDER_FIELD_BY_COLUMN[primary.id] : undefined;
  if (!primary || !field) {
    return { field: 'CREATED_AT', direction: 'DESC' };
  }
  return { field, direction: primary.desc ? 'DESC' : 'ASC' };
}

export function highConsumptionWhere(onlyHigh: boolean): Record<string, unknown> {
  return onlyHigh ? { highConsumptionNEQ: 'none' } : {};
}

// 后端判定要求每轮值 >= max(百分位阈值, 最低线)；阈值为空（样本不足）时只有最低线。
export function effectiveThreshold(threshold: number | null | undefined, minLine: number): number {
  return Math.max(threshold ?? minLine, minLine);
}
