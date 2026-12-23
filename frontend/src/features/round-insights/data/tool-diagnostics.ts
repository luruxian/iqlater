// 职责: 汇总工具结果，限制错误类型为界面已知分类。
// 关联文件:
//   frontend/src/features/round-insights/data/schema.ts
//   frontend/src/features/round-insights/components/tool-cards.tsx
import type { RoundToolStat } from './schema';

const categories = [
  'test_failed',
  'permission',
  'not_found',
  'command_missing',
  'network',
  'timeout',
  'compile',
  'dependency',
  'invalid_argument',
  'other',
];

export function categoryKey(category: string | null) {
  return `roundInsights.diagnostic.category.${category && categories.includes(category) ? category : 'other'}`;
}

export function toolTotals(stats: RoundToolStat[]) {
  const total = { calls: 0, success: 0, certain: 0, inferred: 0, running: 0, unknown: 0 };
  for (const s of stats) {
    total.calls += s.calls;
    total.certain += s.certainFailures;
    total.inferred += s.inferredFailures;
    total.running += s.running;
    total.unknown += s.unknown;
    total.success += Math.max(0, s.calls - s.certainFailures - s.inferredFailures - s.running - s.unknown);
  }
  return total;
}
