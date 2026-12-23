// 职责: 调用时间线（甘特图）：横轴是距轮次开始的时间，每行一次调用，含首字等待、生成、调用前间隔线和失败标记。
// 关联文件:
//   frontend/src/features/round-insights/data/bars.ts
//   frontend/src/features/round-insights/components/duration-bar.tsx
//   frontend/src/features/round-insights/components/tool-outcome-badge.tsx
//   frontend/src/features/round-insights/components/round-detail-page.tsx
//   frontend/src/locales/en/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   位置百分比全部来自 computeCallSegments/computeAxisTicks，已限制在 0..100%。
//   首字等待未知时整条按“生成”画；时间无法解析的调用不画条，只显示提示。
//   间隔线只是上一次调用结束到本次开始的时间，包含工具执行、排队和用户确认，不代表工具耗时。

import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { computeAxisTicks, computeCallSegments } from '../data/bars';
import { failureClassLabelKey, toolOutcomeTone } from '../data/failures';
import { formatDurationMs } from '../data/format';
import type { RoundCall } from '../data/schema';
import { failedExecution } from '../data/outcomes';
import { SegmentLegend } from './duration-bar';
import { SEGMENT_COLORS, STRIPED_BACKGROUND } from './segment-styles';
import { ToolOutcomeBadge } from './tool-outcome-badge';

const VISIBLE_TOOL_NAMES = 2;

interface CallTimelineProps {
  calls: RoundCall[];
  roundStartedAt: string;
  roundDurationMs: number;
  selectedRequestId: string | null;
  onSelect: (requestId: string) => void;
}

function CallLabel({ call }: { call: RoundCall }) {
  const { t } = useTranslation();
  const names = call.tools.map((tool) => tool.name);
  const certainFailures = call.tools.filter((tool) => toolOutcomeTone(tool.outcome, tool.confidence) === 'failure-certain').length;
  const inferredFailures = call.tools.filter((tool) => toolOutcomeTone(tool.outcome, tool.confidence) === 'failure-inferred').length;

  return (
    <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
      <span className='text-muted-foreground font-mono text-xs'>#{call.seq}</span>
      <span className='max-w-[9rem] truncate text-xs font-medium'>{call.modelID}</span>
      {['pending','processing','canceled'].includes(call.status) && <Badge variant='secondary'>{t(`roundInsights.status.${call.status}`)}</Badge>}
      {failedExecution(call) && call.failure && (
        <Badge variant='outline' className='border-red-300 bg-red-50 font-normal text-red-700 dark:border-red-800 dark:bg-red-950/50 dark:text-red-300'>
          {t('roundInsights.timeline.callFailed')} · {t(failureClassLabelKey(call.failure.layer, call.failure.class))}
        </Badge>
      )}
      {names.slice(0, VISIBLE_TOOL_NAMES).map((name, index) => (
        <Badge key={`${name}-${index}`} variant='outline' className='max-w-[8rem] truncate font-mono font-normal'>
          {name}
        </Badge>
      ))}
      {names.length > VISIBLE_TOOL_NAMES && (
        <Tooltip>
          <TooltipTrigger asChild>
            <Badge variant='outline' className='font-normal'>
              {t('roundInsights.timeline.moreTools', { count: names.length - VISIBLE_TOOL_NAMES })}
            </Badge>
          </TooltipTrigger>
          <TooltipContent>{names.join(', ')}</TooltipContent>
        </Tooltip>
      )}
      {certainFailures > 0 && <ToolOutcomeBadge tone='failure-certain' count={certainFailures} />}
      {inferredFailures > 0 && <ToolOutcomeBadge tone='failure-inferred' count={inferredFailures} />}
    </div>
  );
}

function CallTrack({
  call,
  prevEndedAt,
  roundStartedAt,
  roundDurationMs,
}: {
  call: RoundCall;
  prevEndedAt: string | null;
  roundStartedAt: string;
  roundDurationMs: number;
}) {
  const { t } = useTranslation();
  const segments = computeCallSegments(call, prevEndedAt, roundStartedAt, roundDurationMs);

  if (!segments) {
    return <span className='text-muted-foreground text-xs'>{t('roundInsights.timeline.timeUnavailable')}</span>;
  }

  const failed = failedExecution(call);

  return (
    <>
      {segments.gapWidthPct > 0 && (
        <Tooltip>
          <TooltipTrigger asChild>
            <div
              className={cn('absolute top-1/2 h-0.5 -translate-y-1/2', SEGMENT_COLORS.gap)}
              style={{ left: `${segments.gapLeftPct}%`, width: `${segments.gapWidthPct}%` }}
            />
          </TooltipTrigger>
          <TooltipContent>{t('roundInsights.timeline.gapTip', { gap: formatDurationMs(call.gapBeforeMs) })}</TooltipContent>
        </Tooltip>
      )}
      <Tooltip>
        <TooltipTrigger asChild>
          <div
            className={cn('absolute top-1/2 flex h-4 -translate-y-1/2 overflow-hidden rounded-sm', failed && 'text-red-500 ring-1 ring-red-500')}
            style={{ left: `${segments.leftPct}%`, width: `${segments.widthPct}%` }}
          >
            {failed ? (
              <div className='h-full w-full' style={{ backgroundImage: STRIPED_BACKGROUND }} />
            ) : (
              <>
                {segments.firstTokenPct > 0 && (
                  <div className={cn('h-full', SEGMENT_COLORS.firstToken)} style={{ width: `${(segments.firstTokenPct / segments.widthPct) * 100}%` }} />
                )}
                <div className={cn('h-full flex-1', SEGMENT_COLORS.generation)} />
              </>
            )}
          </div>
        </TooltipTrigger>
        <TooltipContent>
          {t('roundInsights.timeline.barTip', {
            seq: call.seq,
            model: call.modelID,
            duration: formatDurationMs(call.durationMs),
            firstToken: formatDurationMs(call.firstTokenMs),
          })}
        </TooltipContent>
      </Tooltip>
    </>
  );
}

export function CallTimeline({ calls, roundStartedAt, roundDurationMs, selectedRequestId, onSelect }: CallTimelineProps) {
  const { t } = useTranslation();
  const ticks = computeAxisTicks(roundDurationMs);

  return (
    <Card>
      <CardHeader>
        <CardTitle className='text-base'>{t('roundInsights.timeline.title')}</CardTitle>
        <CardDescription>{t('roundInsights.timeline.subtitle')}</CardDescription>
      </CardHeader>
      <CardContent className='space-y-3'>
        <SegmentLegend />
        {calls.length === 0 ? (
          <p className='text-muted-foreground py-6 text-center text-sm'>{t('roundInsights.timeline.empty')}</p>
        ) : (
          <div className='overflow-x-auto'>
            <Table className='min-w-[44rem] table-fixed'>
              <TableHeader>
                <TableRow className='hover:bg-transparent'>
                  <TableHead className='w-[19rem]' />
                  <TableHead>
                    <div className='relative h-5'>
                      {ticks.map((tick, index) => (
                        <span
                          key={tick.ms}
                          className='text-muted-foreground absolute top-0 text-xs font-normal'
                          style={index === 0 ? { left: 0 } : { left: `${tick.leftPct}%`, transform: 'translateX(-50%)' }}
                        >
                          {formatDurationMs(tick.ms)}
                        </span>
                      ))}
                    </div>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {calls.map((call, index) => (
                  <TableRow
                    key={call.requestID}
                    data-state={call.requestID === selectedRequestId ? 'selected' : undefined}
                    className='cursor-pointer'
                    onClick={() => onSelect(call.requestID)}
                  >
                    <TableCell className='whitespace-normal'>
                      <CallLabel call={call} />
                    </TableCell>
                    <TableCell>
                      <div className='relative h-8'>
                        {ticks.map((tick) => (
                          <div key={tick.ms} className='bg-border absolute top-0 h-full w-px' style={{ left: `${tick.leftPct}%` }} />
                        ))}
                        <CallTrack
                          call={call}
                          prevEndedAt={index > 0 ? calls[index - 1].endedAt : null}
                          roundStartedAt={roundStartedAt}
                          roundDurationMs={roundDurationMs}
                        />
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
