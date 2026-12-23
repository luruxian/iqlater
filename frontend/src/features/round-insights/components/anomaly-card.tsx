// 职责: 按上游和输出异常事件展示分布，取消和工具失败不参与统计。
// 关联文件:
//   frontend/src/features/round-insights/data/failures.ts
//   frontend/src/features/round-insights/components/segment-styles.ts
//   frontend/src/features/round-insights/index.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   条形宽度相对当前最大计数；未知（后端没有归入任何异常）不会出现在这里。

import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Skeleton } from '@/components/ui/skeleton';
import { failureClassLabelKey, failureLayerLabelKey, flattenFailureItems } from '../data/failures';
import type { RoundInsightSummary } from '../data/schema';
import { layerStyle, STRIPED_BACKGROUND } from './segment-styles';

export function AnomalyCard({ summary, isLoading }: { summary?: RoundInsightSummary; isLoading: boolean }) {
  const { t } = useTranslation();
  const items = flattenFailureItems(summary?.failures.filter((f) => f.layer !== 'tool' && f.class !== 'canceled'));
  const max = items[0]?.count ?? 0;

  return (
    <Card>
      <CardHeader>
        <CardTitle className='text-base'>{t('roundInsights.anomalies.title')}</CardTitle>
        {summary && <CardDescription>{t('roundInsights.outcome.events', { events: summary.anomalyEventCount, rounds: summary.anomalyRoundCount })}</CardDescription>}
      </CardHeader>
      <CardContent className='space-y-3'>
        {isLoading || !summary ? (
          <Skeleton className='h-24 w-full' />
        ) : items.length === 0 ? (
          <p className='text-muted-foreground py-4 text-center text-sm'>{t('roundInsights.anomalies.empty')}</p>
        ) : (
          items.map((item) => {
            const style = layerStyle(item.layer);
            return (
              <div
                key={`${item.layer}-${item.class}-${item.inferred}`}
                className='grid grid-cols-[auto_minmax(0,1fr)_minmax(0,1.2fr)_auto] items-center gap-3 text-sm'
              >
                <Badge variant='outline' className={cn('font-normal', style.badge)}>
                  {t(failureLayerLabelKey(item.layer))}
                </Badge>
                <span className='truncate'>
                  {t(failureClassLabelKey(item.layer, item.class))}
                  <span className='text-muted-foreground'>
                    {' · '}
                    {t(item.inferred ? 'roundInsights.failure.inferred' : 'roundInsights.failure.certain')}
                  </span>
                </span>
                <div className='bg-muted h-2.5 overflow-hidden rounded-full'>
                  <div
                    className={cn('h-full', style.bar, !item.inferred && 'bg-current')}
                    style={{
                      width: `${max > 0 ? (item.count / max) * 100 : 0}%`,
                      backgroundImage: item.inferred ? STRIPED_BACKGROUND : undefined,
                    }}
                  />
                </div>
                <span className='text-right font-medium tabular-nums'>{item.count.toLocaleString()}</span>
              </div>
            );
          })
        )}
        <p className='text-muted-foreground rounded-md border border-dashed p-3 text-xs'>{t('roundInsights.anomalies.note')}</p>
      </CardContent>
    </Card>
  );
}
