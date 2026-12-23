// 职责: 概览页的 5 张 KPI 卡片（轮次数、时长 P50/P95、时间去向、每轮 Token、异常轮次）。
// 关联文件:
//   frontend/src/features/round-insights/data/format.ts
//   frontend/src/features/round-insights/data/schema.ts
//   frontend/src/features/round-insights/index.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   后端的 Int 汇总值在没有数据时是 0，这里按 roundCount / callsWithUsage 判断后显示 '-'，避免把“没有数据”显示成 0。
//   缓存命中率 = cachedTokens / inputTokens，输入为 0 时未知。
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Card, CardContent } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import { formatDurationMs, formatPercent, formatTokenCount, ratioOf } from '../data/format';
import type { RoundInsightSummary } from '../data/schema';
import { OutcomeSummary } from './round-outcomes';

function Kpi({ label, value, hint, isLoading }: { label: string; value: ReactNode; hint?: ReactNode; isLoading: boolean }) {
  return (
    <Card className='py-4'>
      <CardContent className='space-y-1 px-4'>
        <div className='text-muted-foreground text-sm'>{label}</div>
        {isLoading ? (
          <>
            <Skeleton className='h-8 w-24' />
            <Skeleton className='h-4 w-32' />
          </>
        ) : (
          <>
            <div className='text-2xl font-bold tracking-tight'>{value}</div>
            <div className='text-muted-foreground text-xs'>{hint}</div>
          </>
        )}
      </CardContent>
    </Card>
  );
}

export function SummaryCards({ summary, isLoading }: { summary?: RoundInsightSummary; isLoading: boolean }) {
  const { t } = useTranslation();
  const loading = isLoading || !summary;
  const hasRounds = (summary?.roundCount ?? 0) > 0;

  const p50 = summary?.durationP50Ms ?? 0;
  const p95 = summary?.durationP95Ms ?? 0;
  const multiple = p50 > 0 ? (p95 / p50).toFixed(1) : null;

  const timeTotal = (summary?.modelMs ?? 0) + (summary?.gapMs ?? 0);
  const modelShare = ratioOf(summary?.modelMs, timeTotal);
  const gapShare = ratioOf(summary?.gapMs, timeTotal);

  const hasUsage = (summary?.coverage.callsWithUsage ?? 0) > 0;
  const cacheRate = ratioOf(summary?.cachedTokens, summary?.inputTokens);

  const anomalyShare = ratioOf(summary?.anomalyRoundCount, summary?.roundCount);

  return (
    <>
      <div className='grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-5'>
        <Kpi
          label={t('roundInsights.kpi.rounds')}
          value={(summary?.roundCount ?? 0).toLocaleString()}
          hint={t('roundInsights.kpi.roundsHint', { count: summary?.callCount ?? 0 })}
          isLoading={loading}
        />
        <Kpi
          label={t('roundInsights.kpi.duration')}
          value={
            hasRounds ? (
              <>
                {formatDurationMs(p50)}{' '}
                <span className='text-lg font-semibold text-amber-600 dark:text-amber-400'>/ {formatDurationMs(p95)}</span>
              </>
            ) : (
              '-'
            )
          }
          hint={hasRounds && multiple ? t('roundInsights.kpi.durationHint', { multiple }) : undefined}
          isLoading={loading}
        />
        <Kpi
          label={t('roundInsights.kpi.timeSplit')}
          value={modelShare == null ? '-' : t('roundInsights.kpi.timeSplitValue', { percent: formatPercent(modelShare) })}
          hint={
            gapShare == null
              ? undefined
              : t('roundInsights.kpi.timeSplitHint', { percent: formatPercent(gapShare), long: formatDurationMs(summary?.longGapMs) })
          }
          isLoading={loading}
        />
        <Kpi
          label={t('roundInsights.kpi.tokens')}
          value={hasUsage ? formatTokenCount(summary?.tokensPerRoundMedian) : '-'}
          hint={
            hasUsage
              ? cacheRate == null
                ? t('roundInsights.kpi.tokensHintUnknown')
                : t('roundInsights.kpi.tokensHint', { rate: formatPercent(cacheRate) })
              : undefined
          }
          isLoading={loading}
        />
        <Kpi
          label={t('roundInsights.kpi.anomalies')}
          value={
            <span className={cn((summary?.anomalyRoundCount ?? 0) > 0 && 'text-amber-600 dark:text-amber-400')}>
              {formatPercent(anomalyShare)}
            </span>
          }
          hint={
            hasRounds
              ? t('roundInsights.kpi.anomaliesHint', { count: summary?.anomalyRoundCount ?? 0, total: summary?.roundCount ?? 0 })
              : undefined
          }
          isLoading={loading}
        />
      </div>
      {!loading && <OutcomeSummary summaries={[summary]} />}
    </>
  );
}
