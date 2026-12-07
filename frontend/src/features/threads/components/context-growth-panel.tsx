// 职责: 会话详情页的上下文增长面板，按调用顺序画出每次调用的输入 Token（缓存部分单独着色）并列出增长摘要。
// 关联文件:
//   frontend/src/features/threads/data/context-growth.ts
//   frontend/src/features/threads/data/context-growth-summary.ts
//   frontend/src/features/threads/components/thread-detail-page.tsx
//   frontend/src/locales/en/threads.json
//   frontend/src/locales/zh-CN/threads.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   未知用量画成空位并在提示里写“未知”，不能显示成 0。
//   面板只陈述数字，不把上下文变大写成浪费。

import { useState } from 'react';
import { format } from 'date-fns';
import { ChevronDown } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Bar, CartesianGrid, ComposedChart, ReferenceLine, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { Skeleton } from '@/components/ui/skeleton';
import { cn } from '@/lib/utils';
import { formatNumber } from '@/utils/format-number';
import { CONTEXT_GROWTH_HIGHLIGHT, type ContextPoint } from '../data/context-growth-summary';
import type { ThreadContextGrowth } from '../data/context-growth';

function formatMultiple(value: number | null): string {
  return value === null ? '-' : `×${value.toFixed(1)}`;
}

function formatTokens(value: number | null): string {
  return value === null ? '-' : formatNumber(value);
}

function Stat({ label, value, highlight }: { label: string; value: string; highlight?: boolean }) {
  return (
    <div className='flex items-baseline justify-between gap-3'>
      <span className='text-muted-foreground text-xs'>{label}</span>
      <span className={cn('font-mono text-sm font-semibold', highlight && 'text-amber-600 dark:text-amber-400')}>{value}</span>
    </div>
  );
}

function PointTooltip({ point }: { point: ContextPoint }) {
  const { t } = useTranslation();
  return (
    <div className='bg-background space-y-1 rounded-md border p-2 text-xs shadow-md'>
      <div className='font-medium'>
        #{point.seq} · {format(new Date(point.createdAt), 'MM-dd HH:mm:ss')}
      </div>
      <div className='text-muted-foreground'>
        {point.modelID} · {t(`requests.status.${point.status}`, point.status)}
      </div>
      {point.known ? (
        <>
          <div>
            {t('threads.contextGrowth.input')}: <span className='font-mono'>{(point.input ?? 0).toLocaleString()}</span>
          </div>
          <div>
            {t('threads.contextGrowth.cached')}: <span className='font-mono'>{(point.cached ?? 0).toLocaleString()}</span>
          </div>
          <div>
            {t('threads.contextGrowth.output')}: <span className='font-mono'>{(point.output ?? 0).toLocaleString()}</span>
          </div>
        </>
      ) : (
        <div className='text-muted-foreground'>{t('threads.contextGrowth.unknownUsage')}</div>
      )}
      {point.drop && <div className='text-sky-600 dark:text-sky-400'>{t('threads.contextGrowth.dropHint')}</div>}
      {point.compaction && <div className='text-sky-600 dark:text-sky-400'>{t('threads.contextGrowth.compactionHint')}</div>}
    </div>
  );
}

interface ContextGrowthPanelProps {
  data: ThreadContextGrowth | undefined;
  isLoading: boolean;
}

export function ContextGrowthPanel({ data, isLoading }: ContextGrowthPanelProps) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(true);

  const highlight = (data?.multiple ?? 0) >= CONTEXT_GROWTH_HIGHLIGHT;

  return (
    <Collapsible open={open} onOpenChange={setOpen} className='border-b bg-background px-4 py-2 sm:px-6'>
      <div className='flex items-center justify-between gap-3'>
        <CollapsibleTrigger asChild>
          <Button variant='ghost' size='sm' className='-ml-2 h-8 gap-1.5 px-2'>
            <ChevronDown className={cn('h-4 w-4 transition-transform', !open && '-rotate-90')} />
            <span className='font-semibold'>{t('threads.contextGrowth.title')}</span>
          </Button>
        </CollapsibleTrigger>
        {!open && data && data.callCount > 0 && (
          <span className='text-muted-foreground font-mono text-xs'>
            {formatTokens(data.first)} → {formatTokens(data.last)}{' '}
            <span className={cn(highlight && 'text-amber-600 dark:text-amber-400')}>{formatMultiple(data.multiple)}</span>
          </span>
        )}
      </div>

      <CollapsibleContent className='pb-2 pt-1'>
        {isLoading ? (
          <Skeleton className='h-40 w-full' />
        ) : !data || data.callCount === 0 ? (
          <p className='text-muted-foreground py-6 text-center text-sm'>{t('threads.contextGrowth.empty')}</p>
        ) : (
          <div className='space-y-2'>
            <div className='grid grid-cols-1 gap-4 lg:grid-cols-[220px_1fr]'>
              <div className='space-y-1.5'>
                <Stat label={t('threads.contextGrowth.first')} value={formatTokens(data.first)} />
                <Stat
                  label={t('threads.contextGrowth.peak')}
                  value={data.peak === null ? '-' : `${formatNumber(data.peak)} (#${data.peakSeq})`}
                />
                <Stat label={t('threads.contextGrowth.last')} value={formatTokens(data.last)} />
                <Stat label={t('threads.contextGrowth.multiple')} value={formatMultiple(data.multiple)} highlight={highlight} />
                <Stat
                  label={t('threads.contextGrowth.cacheHitRate')}
                  value={data.cacheHitRate === null ? '-' : `${Math.round(data.cacheHitRate * 100)}%`}
                />
                <Stat label={t('threads.contextGrowth.calls')} value={String(data.callCount)} />
                <div className='flex flex-wrap gap-1 pt-1'>
                  {data.dropCount > 0 && (
                    <Badge variant='outline' className='text-xs'>{t('threads.contextGrowth.drops', { count: data.dropCount })}</Badge>
                  )}
                  {data.compactionCount > 0 && (
                    <Badge variant='outline' className='text-xs'>
                      {t('threads.contextGrowth.compactions', { count: data.compactionCount })}
                    </Badge>
                  )}
                  {data.unknownCount > 0 && (
                    <Badge variant='secondary' className='text-xs'>{t('threads.contextGrowth.unknown', { count: data.unknownCount })}</Badge>
                  )}
                  {data.auxiliaryCount > 0 && (
                    <Badge variant='secondary' className='text-xs'>
                      {t('threads.contextGrowth.auxiliaryExcluded', { count: data.auxiliaryCount })}
                    </Badge>
                  )}
                </div>
              </div>

              <div className='h-44 w-full'>
                <ResponsiveContainer width='100%' height='100%'>
                  <ComposedChart data={data.points} margin={{ top: 4, right: 8, bottom: 0, left: 0 }} barCategoryGap={1}>
                    <CartesianGrid strokeDasharray='3 3' vertical={false} className='stroke-muted' />
                    <XAxis dataKey='seq' fontSize={11} tickLine={false} minTickGap={16} />
                    <YAxis fontSize={11} tickLine={false} width={48} tickFormatter={(v) => formatNumber(v)} />
                    <Tooltip
                      cursor={{ fill: 'var(--muted)', opacity: 0.4 }}
                      content={({ active, payload }) => {
                        const point = payload?.[0]?.payload as ContextPoint | undefined;
                        return active && point ? <PointTooltip point={point} /> : null;
                      }}
                    />
                    {data.points
                      .filter((p) => p.turnStart)
                      .map((p) => (
                        <ReferenceLine key={`turn-${p.seq}`} x={p.seq} stroke='var(--muted-foreground)' strokeDasharray='2 3' strokeOpacity={0.5} />
                      ))}
                    <Bar dataKey='cached' name={t('threads.contextGrowth.cached')} stackId='input' fill='var(--chart-1)' isAnimationActive={false} />
                    <Bar dataKey='uncached' name={t('threads.contextGrowth.uncached')} stackId='input' fill='var(--chart-2)' isAnimationActive={false} />
                  </ComposedChart>
                </ResponsiveContainer>
              </div>
            </div>

            <p className='text-muted-foreground text-xs'>
              {t('threads.contextGrowth.note')}
              {data.truncated && ` ${t('threads.contextGrowth.truncated')}`}
            </p>
          </div>
        )}
      </CollapsibleContent>
    </Collapsible>
  );
}
