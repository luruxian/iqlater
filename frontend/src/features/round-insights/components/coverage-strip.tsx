// 职责: 展示概览的数据覆盖度条（有用量/有耗时记录的调用占比）以及分析被截断的提示。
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
//   没有调用（callCount=0）时占比未知，显示 '-'，不显示 0%。

import { TriangleAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Card, CardContent } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import { formatPercent, ratioOf } from '../data/format';
import type { RoundInsightSummary } from '../data/schema';

function CoverageItem({ label, part, total }: { label: string; part: number; total: number }) {
  const ratio = ratioOf(part, total);
  const dot = ratio == null ? 'bg-muted-foreground/40' : ratio >= 0.9 ? 'bg-emerald-500' : 'bg-amber-500';

  return (
    <span className='inline-flex items-center gap-1.5 text-sm'>
      <span className={cn('size-2 rounded-full', dot)} />
      <span className='text-muted-foreground'>{label}</span>
      <span className='font-semibold'>{formatPercent(ratio)}</span>
      <span className='text-muted-foreground text-xs'>
        ({part.toLocaleString()} / {total.toLocaleString()})
      </span>
    </span>
  );
}

export function CoverageStrip({ summary, isLoading }: { summary?: RoundInsightSummary; isLoading: boolean }) {
  const { t } = useTranslation();
  const coverage = summary?.coverage;

  return (
    <div className='space-y-2'>
      <Card className='py-3'>
        <CardContent className='flex flex-wrap items-center gap-x-6 gap-y-2 px-4'>
          <span className='text-sm font-semibold'>{t('roundInsights.coverage.title')}</span>
          {isLoading || !coverage ? (
            <Skeleton className='h-5 w-72' />
          ) : coverage.callCount === 0 ? (
            <span className='text-muted-foreground text-sm'>{t('roundInsights.coverage.noCalls')}</span>
          ) : (
            <>
              <CoverageItem label={t('roundInsights.coverage.usage')} part={coverage.callsWithUsage} total={coverage.callCount} />
              <CoverageItem label={t('roundInsights.coverage.latency')} part={coverage.callsWithLatency} total={coverage.callCount} />
            </>
          )}
        </CardContent>
      </Card>
      {coverage?.truncated && (
        <Alert>
          <TriangleAlert className='size-4' />
          <AlertDescription>{t('roundInsights.coverage.truncated')}</AlertDescription>
        </Alert>
      )}
    </div>
  );
}
