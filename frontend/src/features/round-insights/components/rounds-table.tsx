// 职责: 概览页的轮次表格：最慢/Token 最多/异常最多三个排序页签、时长构成条、Token、异常徽章，点击行进入详情。
// 关联文件:
//   frontend/src/features/round-insights/data/format.ts
//   frontend/src/features/round-insights/components/duration-bar.tsx
//   frontend/src/features/round-insights/components/failure-badges.tsx
//   frontend/src/features/round-insights/index.tsx
//   frontend/src/locales/en/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   排序由服务端完成（sort 参数），表格不再二次排序。
//   firstUserQuery 为 null 时显示短 trace ID；成员列只在能查到成员名单时显示。
//   unknownUsageCalls>0 的轮次 Token 只含有记录的调用，并用徽章标出未知数量，全部未知时显示“未知”而不是 0。

import { Link, useNavigate } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent } from '@/components/ui/card';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { TableSkeleton } from '@/components/ui/table-skeleton';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { formatDurationMs, formatTokenCount, shortId } from '../data/format';
import type { RoundInsight, RoundInsightsSort } from '../data/schema';
import { DurationBar, SegmentLegend } from './duration-bar';
import { FailureBadges } from './failure-badges';

const SORT_TABS: Array<{ value: RoundInsightsSort; labelKey: string }> = [
  { value: 'duration', labelKey: 'roundInsights.tabs.slowest' },
  { value: 'tokens', labelKey: 'roundInsights.tabs.tokens' },
  { value: 'anomalies', labelKey: 'roundInsights.tabs.anomalies' },
];

const QUERY_TOOLTIP_MAX_CHARS = 500;

interface RoundsTableProps {
  rounds: RoundInsight[];
  isLoading: boolean;
  sort: RoundInsightsSort;
  onSortChange: (sort: RoundInsightsSort) => void;
  // userID -> 显示名；null 表示没有权限或无法查询成员名单，此时隐藏成员列。
  memberNames: Map<string, string> | null;
  limit: number;
}

function QueryCell({ round }: { round: RoundInsight }) {
  const { t } = useTranslation();
  const query = round.firstUserQuery?.trim();
  const label = query || t('roundInsights.table.noQuery', { id: shortId(round.traceID) });

  const link = (
    <Link
      to='/project/round-insights/$traceId'
      params={{ traceId: round.id }}
      className='block max-w-[28rem] truncate font-medium hover:underline'
      onClick={(event) => event.stopPropagation()}
    >
      {label}
    </Link>
  );

  if (!query) return link;

  return (
    <Tooltip>
      <TooltipTrigger asChild>{link}</TooltipTrigger>
      <TooltipContent className='max-w-md break-words whitespace-pre-wrap'>
        {query.length > QUERY_TOOLTIP_MAX_CHARS ? `${query.slice(0, QUERY_TOOLTIP_MAX_CHARS)}…` : query}
      </TooltipContent>
    </Tooltip>
  );
}

function TokensCell({ round }: { round: RoundInsight }) {
  const { t } = useTranslation();
  const allUnknown = round.callCount > 0 && round.unknownUsageCalls >= round.callCount;

  if (allUnknown) {
    return <span className='text-muted-foreground'>{t('roundInsights.table.tokensUnknown')}</span>;
  }

  return (
    <span className='inline-flex items-center gap-1.5'>
      <span className='font-mono text-xs'>
        {formatTokenCount(round.inputTokens)} / {formatTokenCount(round.outputTokens)}
      </span>
      {round.unknownUsageCalls > 0 && (
        <Tooltip>
          <TooltipTrigger asChild>
            <Badge variant='outline' className='text-muted-foreground border-dashed font-normal'>
              {t('roundInsights.table.unknownCalls', { count: round.unknownUsageCalls })}
            </Badge>
          </TooltipTrigger>
          <TooltipContent>{t('roundInsights.table.unknownCallsTip', { count: round.unknownUsageCalls })}</TooltipContent>
        </Tooltip>
      )}
    </span>
  );
}

export function RoundsTable({ rounds, isLoading, sort, onSortChange, memberNames, limit }: RoundsTableProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const showMember = memberNames !== null;
  const columnCount = showMember ? 8 : 7;

  return (
    <Card>
      <CardContent className='space-y-3'>
        <Tabs value={sort} onValueChange={(value) => onSortChange(value as RoundInsightsSort)}>
          <TabsList>
            {SORT_TABS.map((tab) => (
              <TabsTrigger key={tab.value} value={tab.value}>
                {t(tab.labelKey)}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>

        <SegmentLegend />

        <div className='overflow-x-auto'>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className='w-10'>{t('roundInsights.table.index')}</TableHead>
                <TableHead>{t('roundInsights.table.query')}</TableHead>
                {showMember && <TableHead>{t('roundInsights.table.member')}</TableHead>}
                <TableHead className='min-w-48'>{t('roundInsights.table.composition')}</TableHead>
                <TableHead className='text-right'>{t('roundInsights.table.duration')}</TableHead>
                <TableHead className='text-right'>{t('roundInsights.table.calls')}</TableHead>
                <TableHead>{t('roundInsights.table.tokens')}</TableHead>
                <TableHead>{t('roundInsights.table.anomalies')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {isLoading ? (
                <TableSkeleton rows={5} columns={columnCount} />
              ) : rounds.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={columnCount} className='text-muted-foreground h-24 text-center'>
                    {t('roundInsights.table.empty')}
                  </TableCell>
                </TableRow>
              ) : (
                rounds.map((round, index) => (
                  <TableRow
                    key={round.id}
                    className='cursor-pointer'
                    onClick={() => navigate({ to: '/project/round-insights/$traceId', params: { traceId: round.id } })}
                  >
                    <TableCell className='text-muted-foreground'>{index + 1}</TableCell>
                    <TableCell>
                      <QueryCell round={round} />
                    </TableCell>
                    {showMember && (
                      <TableCell>
                        {round.userID ? (memberNames.get(round.userID) ?? shortId(round.userID)) : <span className='text-muted-foreground'>-</span>}
                      </TableCell>
                    )}
                    <TableCell>
                      <DurationBar
                        durationMs={round.durationMs}
                        firstTokenMs={round.firstTokenMs}
                        modelMs={round.modelMs}
                        failedMs={round.failedMs}
                        gapMs={round.gapMs}
                      />
                    </TableCell>
                    <TableCell className='text-right font-mono text-xs'>{formatDurationMs(round.durationMs)}</TableCell>
                    <TableCell className='text-right'>{round.callCount}</TableCell>
                    <TableCell>
                      <TokensCell round={round} />
                    </TableCell>
                    <TableCell>
                      <FailureBadges failures={round.failures} />
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </div>
        <p className='text-muted-foreground text-xs'>{t('roundInsights.table.limitNote', { count: limit })}</p>
        <p className='text-muted-foreground rounded-md border border-dashed p-3 text-xs'>{t('roundInsights.failure.legend')}</p>
      </CardContent>
    </Card>
  );
}
