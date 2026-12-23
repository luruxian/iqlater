// 职责: 合并可见会话的轮次状态与非取消异常事件，按有效轮次计算最终失败率。
// 关联文件:
//   frontend/src/features/round-insights/data/schema.ts
//   frontend/src/features/round-insights/components/round-outcomes.tsx
import type { RoundInsightSummary, RoundAttempt } from './schema';

export const statuses = ['completed', 'running', 'recovered', 'partial', 'failed', 'canceled'] as const;
type Counts = Pick<
  RoundInsightSummary,
  `${(typeof statuses)[number]}Rounds` | 'roundCount' | 'anomalyRoundCount' | 'anomalyEventCount' | 'canceledCalls'
>;

export function combineOutcomes(summaries: readonly Counts[]) {
  const counts: Counts = {
    completedRounds: 0,
    runningRounds: 0,
    recoveredRounds: 0,
    partialRounds: 0,
    failedRounds: 0,
    canceledRounds: 0,
    roundCount: 0,
    anomalyRoundCount: 0,
    anomalyEventCount: 0,
    canceledCalls: 0,
  };
  const keys = Object.keys(counts) as (keyof Counts)[];
  for (const s of summaries) for (const k of keys) counts[k] += s[k];
  const eligible = counts.roundCount - counts.runningRounds - counts.canceledRounds;
  return { ...counts, eligible, rate: eligible > 0 ? counts.failedRounds / eligible : null };
}

export function failedExecution(item: Pick<RoundAttempt, 'status' | 'failure'>) {
  return item.status === 'failed' && item.failure?.class !== 'canceled';
}
