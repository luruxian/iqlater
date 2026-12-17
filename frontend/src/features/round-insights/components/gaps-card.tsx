// 职责: “调用之间的间隔去哪了”卡片：模型内时间、普通间隔、长间隔（>=60 秒）的占比。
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
//   间隔 = 下一次调用开始 - 上一次调用结束，包含工具执行、客户端排队和用户确认，不是工具耗时，卡片内必须保留这条说明。

import { useTranslation } from 'react-i18next';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import { formatDurationMs, formatPercent, ratioOf } from '../data/format';
import type { RoundInsightSummary } from '../data/schema';

function GapRow({ label, ms, total, barClass }: { label: string; ms: number; total: number; barClass: string }) {
  const ratio = ratioOf(ms, total);

  return (
    <div className='space-y-1'>
      <div className='flex items-baseline justify-between gap-2 text-sm'>
        <span>{label}</span>
        <span className='text-muted-foreground shrink-0 text-xs'>
          {formatDurationMs(ms)} · <span className='text-foreground font-medium'>{formatPercent(ratio)}</span>
        </span>
      </div>
      <div className='bg-muted h-2.5 overflow-hidden rounded-full'>
        <div className={barClass} style={{ width: `${Math.min((ratio ?? 0) * 100, 100)}%`, height: '100%' }} />
      </div>
    </div>
  );
}

export function GapsCard({ summary, isLoading }: { summary?: RoundInsightSummary; isLoading: boolean }) {
  const { t } = useTranslation();
  const modelMs = summary?.modelMs ?? 0;
  const gapMs = summary?.gapMs ?? 0;
  const longGapMs = Math.min(summary?.longGapMs ?? 0, gapMs);
  const normalGapMs = Math.max(gapMs - longGapMs, 0);
  const total = modelMs + gapMs;

  return (
    <Card>
      <CardHeader>
        <CardTitle className='text-base'>{t('roundInsights.gaps.title')}</CardTitle>
        {summary && total > 0 && <CardDescription>{t('roundInsights.gaps.subtitle', { total: formatDurationMs(gapMs) })}</CardDescription>}
      </CardHeader>
      <CardContent className='space-y-3'>
        {isLoading || !summary ? (
          <Skeleton className='h-24 w-full' />
        ) : total <= 0 ? (
          <p className='text-muted-foreground py-4 text-center text-sm'>{t('roundInsights.gaps.empty')}</p>
        ) : (
          <>
            <GapRow label={t('roundInsights.gaps.model')} ms={modelMs} total={total} barClass='bg-indigo-600' />
            <GapRow label={t('roundInsights.gaps.normal')} ms={normalGapMs} total={total} barClass='bg-amber-500' />
            <GapRow label={t('roundInsights.gaps.long')} ms={longGapMs} total={total} barClass='bg-amber-300' />
          </>
        )}
        <p className='text-muted-foreground rounded-md border border-dashed p-3 text-xs'>{t('roundInsights.gaps.note')}</p>
      </CardContent>
    </Card>
  );
}
