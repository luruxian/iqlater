// 职责: 单轮详情页：头部信息、总览条、调用时间线、右侧调用详情和工具统计。
// 关联文件:
//   frontend/src/features/round-insights/data/round-insights.ts
//   frontend/src/features/round-insights/components/call-timeline.tsx
//   frontend/src/features/round-insights/components/call-detail-panel.tsx
//   frontend/src/features/round-insights/components/tool-stats-table.tsx
//   frontend/src/locales/en/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   路由参数 traceId 是 Trace 的 GUID（RoundInsight.id），与 /project/traces/$traceId 一致。
//   除后端已给出的 firstUserQuery 外不展示任何消息内容。
//   “间隔不是工具耗时”的限制说明必须常驻；toolAttribution/toolsAvailable 为 false 时显示对应提示，不能当作“没有工具”。

import { useState } from 'react';
import { Link, useNavigate, useParams } from '@tanstack/react-router';
import { ArrowLeft, Info, RefreshCw, TriangleAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { extractNumberID } from '@/lib/utils';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent } from '@/components/ui/card';
import { Separator } from '@/components/ui/separator';
import { Skeleton } from '@/components/ui/skeleton';
import { Header } from '@/components/layout/header';
import { Main } from '@/components/layout/main';
import { formatDateTime, formatDurationMs, formatTokenCount, shortId } from '../data/format';
import type { RoundInsight } from '../data/schema';
import { useRoundInsight } from '../data/round-insights';
import { useFormatCost } from '../hooks/use-format-cost';
import { CallDetailPanel } from './call-detail-panel';
import { CallTimeline } from './call-timeline';
import { DurationBar, SegmentLegend } from './duration-bar';
import { FailureBadges } from './failure-badges';
import { ToolStatsTable } from './tool-stats-table';

function Stat({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className='min-w-0 space-y-1'>
      <div className='text-muted-foreground text-xs'>{label}</div>
      <div className='text-sm'>{children}</div>
    </div>
  );
}

function TotalsStrip({ round }: { round: RoundInsight }) {
  const { t } = useTranslation();
  const formatCost = useFormatCost();
  const allUnknown = round.callCount > 0 && round.unknownUsageCalls >= round.callCount;

  return (
    <Card className='py-4'>
      <CardContent className='space-y-3 px-4'>
        <div className='grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-5'>
          <Stat label={t('roundInsights.detail.totalDuration')}>
            <span className='text-2xl font-bold tracking-tight'>{formatDurationMs(round.durationMs)}</span>
          </Stat>
          <div className='lg:col-span-2'>
            <Stat label={t('roundInsights.detail.timeSplit')}>
              <DurationBar
                durationMs={round.durationMs}
                firstTokenMs={round.firstTokenMs}
                modelMs={round.modelMs}
                failedMs={round.failedMs}
                gapMs={round.gapMs}
                className='mt-1.5 h-3'
              />
              <div className='text-muted-foreground mt-1 font-mono text-xs'>
                {formatDurationMs(round.modelMs)} / {formatDurationMs(round.gapMs)} / {formatDurationMs(round.failedMs)}
              </div>
            </Stat>
          </div>
          <Stat label={t('roundInsights.detail.tokens')}>
            <span className='font-mono'>
              {allUnknown
                ? t('roundInsights.unknown')
                : `${formatTokenCount(round.inputTokens)} / ${formatTokenCount(round.cachedTokens)} / ${formatTokenCount(round.outputTokens)}`}
            </span>
            {round.totalCost != null && <div className='text-muted-foreground mt-1 text-xs'>{t('roundInsights.detail.cost')}: {formatCost(round.totalCost)}</div>}
          </Stat>
          <Stat label={t('roundInsights.detail.anomalies')}>
            <FailureBadges failures={round.failures} />
          </Stat>
        </div>
        <SegmentLegend />
        {round.unknownUsageCalls > 0 && (
          <p className='text-muted-foreground text-xs'>{t('roundInsights.detail.unknownUsageCalls', { count: round.unknownUsageCalls })}</p>
        )}
      </CardContent>
    </Card>
  );
}

export function RoundDetailPage() {
  const { traceId } = useParams({ from: '/_authenticated/project/round-insights/$traceId' });
  const navigate = useNavigate();
  const { t } = useTranslation();
  const { data, isLoading, isFetching, error, refetch } = useRoundInsight(traceId);
  const [selectedRequestId, setSelectedRequestId] = useState<string | null>(null);

  const handleBack = () => navigate({ to: '/project/round-insights' });
  const round = data?.round;
  const selectedCall = data?.calls.find((call) => call.requestID === selectedRequestId) ?? null;

  const backButton = (
    <Button variant='ghost' size='sm' onClick={handleBack} className='hover:bg-accent shrink-0'>
      <ArrowLeft className='mr-1 h-4 w-4' />
      <span className='hidden sm:inline'>{t('roundInsights.detail.back')}</span>
    </Button>
  );

  if (!isLoading && (!round || error)) {
    return (
      <div className='flex h-full flex-col'>
        <Header className='border-b'>{backButton}</Header>
        <Main className='flex-1'>
          <div className='flex h-full flex-col items-center justify-center gap-4'>
            <p className='text-muted-foreground text-lg'>{error ? t('roundInsights.errors.loadFailed') : t('roundInsights.detail.notFound')}</p>
            <Button onClick={handleBack}>
              <ArrowLeft className='mr-2 h-4 w-4' />
              {t('roundInsights.detail.back')}
            </Button>
          </div>
        </Main>
      </div>
    );
  }

  return (
    <div className='flex h-full flex-col'>
      <Header className='bg-background/95 supports-[backdrop-filter]:bg-background/60 w-full border-b backdrop-blur'>
        <div className='flex w-full items-center justify-between gap-2'>
          <div className='flex min-w-0 flex-1 items-center gap-2 sm:gap-4'>
            {backButton}
            <Separator orientation='vertical' className='hidden h-6 shrink-0 sm:block' />
            {round ? (
              <div className='min-w-0'>
                <h1 className='truncate text-sm leading-none font-semibold sm:text-lg'>
                  {t('roundInsights.detail.title', { id: extractNumberID(round.id) })}
                  <span className='text-muted-foreground ml-2 text-sm font-normal'>{round.models.join(', ')}</span>
                </h1>
                <p className='text-muted-foreground mt-1 truncate text-xs sm:text-sm' title={round.firstUserQuery ?? undefined}>
                  {round.firstUserQuery?.trim() || t('roundInsights.detail.noQuery')}
                </p>
                <p className='text-muted-foreground mt-0.5 truncate text-xs'>
                  {t('roundInsights.detail.traceId', { id: shortId(round.traceID, 24) })} ·{' '}
                  {t('roundInsights.detail.timeRange', { start: formatDateTime(round.startedAt), end: formatDateTime(round.endedAt) })} ·{' '}
                  {formatDurationMs(round.durationMs)}
                </p>
              </div>
            ) : (
              <Skeleton className='h-10 w-72' />
            )}
          </div>
          <div className='flex shrink-0 items-center gap-2'>
            {round && (
              <Button variant='outline' size='sm' asChild>
                <Link to='/project/traces/$traceId' params={{ traceId: round.id }}>
                  {t('roundInsights.detail.openTrace')}
                </Link>
              </Button>
            )}
            <Button variant='outline' size='sm' onClick={() => refetch()} disabled={isFetching}>
              <RefreshCw className={isFetching ? 'animate-spin' : undefined} />
              <span className='hidden sm:inline'>{t('roundInsights.detail.refresh')}</span>
            </Button>
          </div>
        </div>
      </Header>

      <Main className='flex-1 space-y-4 overflow-auto'>
        {isLoading || !data || !round ? (
          <div className='space-y-4'>
            <Skeleton className='h-28 w-full' />
            <Skeleton className='h-72 w-full' />
          </div>
        ) : (
          <>
            {!data.toolsAvailable && (
              <Alert>
                <TriangleAlert className='size-4' />
                <AlertDescription>{t('roundInsights.notice.toolsUnavailable')}</AlertDescription>
              </Alert>
            )}
            {data.toolsAvailable && !data.toolAttribution && (
              <Alert>
                <TriangleAlert className='size-4' />
                <AlertDescription>{t('roundInsights.notice.toolAttributionUnavailable')}</AlertDescription>
              </Alert>
            )}
            <TotalsStrip round={round} />
            <div className='grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,1fr)_26rem]'>
              <CallTimeline
                calls={data.calls}
                roundStartedAt={round.startedAt}
                roundDurationMs={round.durationMs}
                selectedRequestId={selectedRequestId}
                onSelect={setSelectedRequestId}
              />
              <CallDetailPanel call={selectedCall} />
            </div>
            <ToolStatsTable stats={data.toolStats} />
            <Alert>
              <Info className='size-4' />
              <AlertDescription>{t('roundInsights.limitation.note')}</AlertDescription>
            </Alert>
          </>
        )}
      </Main>
    </div>
  );
}
