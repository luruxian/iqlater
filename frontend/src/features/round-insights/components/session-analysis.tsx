// 职责: 展示会话列表、累计指标、逐轮消耗趋势及可下钻的时间线。
// 关联文件:
//   frontend/src/features/round-insights/data/sessions.ts
//   frontend/src/features/round-insights/data/round-insights.ts
//   frontend/src/features/round-insights/components/rounds-table.tsx
//   frontend/src/features/round-insights/components/coverage-strip.tsx
//   frontend/src/features/round-insights/components/session-snapshots.tsx
//   frontend/src/features/round-insights/components/attribution-view.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
import { useMemo, useState } from 'react';
import { Link, useNavigate } from '@tanstack/react-router';
import { ArrowLeft, ChevronRight, Search } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Skeleton } from '@/components/ui/skeleton';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { formatDateTime, formatDurationMs, formatTokenCount, shortId } from '../data/format';
import { useRefreshSessionTitles } from '../data/round-insights';
import type { RoundInsight, RoundInsightsResult } from '../data/schema';
import {
  describeSession,
  findSessions,
  linkedTasks,
  pendingTitleIDs,
  sessionCoverage,
  sessionGroups,
  sessionSorts,
  type SessionGroup,
  type SessionRow,
  type SessionSort,
} from '../data/sessions';
import { SessionAttribution } from './attribution-view';
import { CoverageStrip } from './coverage-strip';
import { OutcomeSummary } from './round-outcomes';
import { RoundsTable } from './rounds-table';
import { SessionSnapshots } from './session-snapshots';

interface Props {
  data?: RoundInsightsResult;
  isLoading: boolean;
  loadingRounds?: boolean;
  memberNames: Map<string, string> | null;
  selected?: string;
  group: SessionGroup;
  onGroup: (group: SessionGroup) => void;
  onSelect: (key?: string) => void;
  /** The page's time filter, used as the default scope of the token analysis. */
  range?: { since: string; until: string };
}

const PAGE_SIZE = 25;

function Totals({ rows, detail = false }: { rows: SessionRow[]; detail?: boolean }) {
  const { t } = useTranslation();
  const sum = (field: 'duration' | 'tokens' | 'rounds' | 'anomalies') => rows.reduce((total, row) => total + Math.max(0, row[field]), 0);
  const cards = [
    [t('roundInsights.session.count'), rows.length],
    [t('roundInsights.kpi.rounds'), sum('rounds')],
    [t('roundInsights.table.calls'), rows.reduce((n, r) => n + r.session.summary.callCount, 0)],
    [t('roundInsights.session.elapsed'), formatDurationMs(sum('duration'))],
    [t('roundInsights.session.tokens'), rows.some((r) => r.tokens >= 0) ? formatTokenCount(sum('tokens')) : t('roundInsights.unknown')],
    [
      t(detail ? 'roundInsights.kpi.anomalies' : 'roundInsights.session.affected'),
      detail ? sum('anomalies') : rows.filter((r) => r.anomalies > 0).length,
    ],
  ];
  return (
    <div className={`grid grid-cols-2 gap-3 sm:grid-cols-3 ${detail ? 'xl:grid-cols-5' : 'xl:grid-cols-6'}`}>
      {cards.slice(detail ? 1 : 0).map(([label, value]) => (
        <Card key={label} className='gap-1 px-4 py-3'>
          <span className='text-muted-foreground text-xs'>{label}</span>
          <span className='text-xl font-semibold tabular-nums'>{value}</span>
        </Card>
      ))}
    </div>
  );
}

function Trend({ rounds }: { rounds: RoundInsight[] }) {
  const { t } = useTranslation();
  const [metric, setMetric] = useState<'duration' | 'tokens'>('tokens');
  const duration = metric === 'duration';
  const values = rounds.map((r) => (duration ? r.durationMs : r.unknownUsageCalls >= r.callCount ? null : r.inputTokens + r.outputTokens));
  const max = values.reduce<number>((v, n) => Math.max(v, n ?? 0), 0);
  const format = duration ? formatDurationMs : formatTokenCount;
  return (
    <Card className='gap-3 px-5 py-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='font-semibold'>{t('roundInsights.session.trend')}</h3>
        <div className='flex gap-1'>
          {(['tokens', 'duration'] as const).map((m) => (
            <Button
              key={m}
              size='sm'
              variant={metric === m ? 'secondary' : 'ghost'}
              aria-pressed={metric === m}
              onClick={() => setMetric(m)}
            >
              {t(m === 'duration' ? 'roundInsights.table.duration' : 'roundInsights.session.tokens')}
            </Button>
          ))}
        </div>
      </div>
      <div className='flex gap-3'>
        <div className='text-muted-foreground flex h-24 flex-col justify-between text-xs tabular-nums'>
          <span>{max ? format(max) : '—'}</span>
          <span>0</span>
        </div>
        <div className='min-w-0 flex-1 overflow-x-auto'>
          <div className='flex min-w-full gap-1' style={{ width: `${rounds.length * 30}px` }}>
            {values.map((value, i) => {
              const label = `#${i + 1} · ${value == null ? t('roundInsights.unknown') : format(value)}`;
              return (
                <div key={rounds[i].id} title={label} aria-label={label} className='text-muted-foreground flex-1 text-center text-xs'>
                  <div className='bg-muted/30 flex h-24 items-end justify-center border-b'>
                    {value == null ? (
                      <span>—</span>
                    ) : (
                      <div
                        className='bg-primary/80 hover:bg-primary w-full max-w-12 rounded-t-sm'
                        style={{ height: `${max ? (100 * value) / max : 0}%` }}
                      />
                    )}
                  </div>
                  <div className='pt-1'>{i + 1}</div>
                </div>
              );
            })}
          </div>
        </div>
      </div>
    </Card>
  );
}

export function SessionAnalysis({ data, isLoading, loadingRounds = false, memberNames, selected, onSelect, group, onGroup, range }: Props) {
  const { t } = useTranslation();
  const navigate = useNavigate({ from: '/project/round-insights/' });
  const [search, setSearch] = useState('');
  const [sort, setSort] = useState<SessionSort>('recent');
  const [page, setPage] = useState(0);
  const rows = useMemo(() => data?.sessions.map((s) => describeSession(s, memberNames)) ?? [], [data, memberNames]);
  const filtered = useMemo(
    () =>
      findSessions(
        rows.filter((r) => r.group === group),
        search,
        sort
      ),
    [rows, group, search, sort]
  );
  const active = rows.find((r) => r.session.key === selected);
  const parent = active?.session.parentKey ? rows.find((r) => r.session.key === active.session.parentKey) : undefined;
  const tasks = useMemo(() => linkedTasks(rows, active?.session), [rows, active]);
  const last = Math.max(0, Math.ceil(filtered.length / PAGE_SIZE) - 1);
  const current = Math.min(page, last);
  const visible = filtered.slice(current * PAGE_SIZE, (current + 1) * PAGE_SIZE);
  useRefreshSessionTitles(pendingTitleIDs(selected ? (active ? [active] : []) : visible));
  const title = (r: SessionRow) =>
    r.title ||
    (r.session.auxiliary ? t('roundInsights.session.agentTask') : t('roundInsights.table.noQuery', { id: shortId(r.session.key) }));
  const taskList = (items?: SessionRow[]) =>
    items?.length ? (
      <div className='mt-2 space-y-1 border-l-2 pl-2'>
        {items.map((task) => (
          <button
            type='button'
            key={task.session.key}
            onClick={(event) => {
              event.stopPropagation();
              onSelect(task.session.key);
            }}
            className='bg-muted/40 hover:bg-muted flex w-full max-w-[28rem] cursor-pointer items-center justify-between gap-2 rounded-md px-3 py-2 text-left'
          >
            <span className='min-w-0'>
              <span className='block truncate text-sm font-medium' title={title(task)}>
                {title(task)}
              </span>
              <span className='text-muted-foreground text-xs tabular-nums'>
                {t('roundInsights.session.taskStats', {
                  calls: task.session.summary.callCount,
                  duration: formatDurationMs(task.duration),
                  tokens: task.tokens < 0 ? t('roundInsights.unknown') : formatTokenCount(task.tokens),
                })}
              </span>
            </span>
            <ChevronRight className='size-4 shrink-0' />
          </button>
        ))}
      </div>
    ) : null;
  const client = (r: SessionRow) => t(`roundInsights.filters.clients.${r.session.client}`);
  if (isLoading) return <Skeleton className='h-72 w-full' />;
  if (!data) return null;
  if (selected)
    return (
      <>
        <div className='flex flex-wrap gap-2'>
          {parent && (
            <Button variant='outline' size='sm' onClick={() => onSelect(parent.session.key)} title={title(parent)}>
              <ArrowLeft />
              {t('roundInsights.session.parent')}
            </Button>
          )}
          <Button variant='ghost' size='sm' onClick={() => onSelect()}>
            <ArrowLeft />
            {t('roundInsights.session.back')}
          </Button>
        </div>
        {!active ? (
          <p className='text-muted-foreground'>{t('roundInsights.session.notFound')}</p>
        ) : (
          <>
            <div className='space-y-2'>
              <h2 className='line-clamp-2 text-lg font-semibold break-words' title={title(active)}>
                {title(active)}
              </h2>
              {active.question && active.question !== active.title && (
                <p className='text-muted-foreground line-clamp-2 text-sm break-words' title={active.question}>
                  {active.question}
                </p>
              )}
              <div className='text-muted-foreground flex flex-wrap items-center gap-3 text-sm'>
                <Badge variant='secondary'>{client(active)}</Badge>
                <Badge variant='outline'>{t(`roundInsights.session.group.${active.group}`)}</Badge>
                {active.session.auxiliary && !parent && (
                  <span>{t(active.session.parentKey ? 'roundInsights.session.parentFiltered' : 'roundInsights.session.unlinked')}</span>
                )}
                {active.member && <span>{active.member}</span>}
                <span>
                  {formatDateTime(active.session.startedAt)} – {formatDateTime(active.latest)}
                </span>
              </div>
            </div>
            <CoverageStrip summary={active.session.summary} isLoading={false} />
            {active.group === 'user' && <p className='text-muted-foreground text-sm'>{t('roundInsights.session.mainNote')}</p>}
            <Totals rows={[active]} detail />
            <OutcomeSummary summaries={[active.session.summary]} />
            {!loadingRounds && active.session.rounds.length > 0 && (
              <SessionAttribution
                key={active.session.key}
                roundID={active.session.rounds.at(-1)!.id}
                range={range}
                windowStats={{ rounds: active.session.summary.roundCount, calls: active.session.summary.callCount }}
                onLocate={(row) =>
                  navigate({
                    to: '/project/round-insights/$traceId',
                    params: { traceId: row.roundID },
                    // A round ranking row has no step: open the round and let the detail page choose its default step.
                    search: (prev) => ({
                      ...prev,
                      evidenceStep: row.step > 0 ? row.step : undefined,
                      evidencePosition: row.step > 0 && row.position > 0 ? row.position : undefined,
                    }),
                  })
                }
              />
            )}
            {!loadingRounds && active.session.rounds.length > 0 && (
              <SessionSnapshots
                key={`snapshot:${active.session.key}`}
                anchor={active.session.rounds.at(-1)!.id}
                openDetail={(id) => (
                  <Button asChild variant='ghost' size='sm'>
                    <Link to='/project/round-insights/$traceId' search={true} params={{ traceId: id }}>
                      {t('roundInsights.snapshot.open')} <ChevronRight />
                    </Link>
                  </Button>
                )}
              />
            )}
            {active.session.rounds.length > 1 && <Trend rounds={active.session.rounds} />}
            <RoundsTable
              chronological
              auxiliary={active.session.auxiliary}
              taskName={active.session.auxiliary ? title(active) : undefined}
              renderTasks={(id) => taskList(tasks.byRound.get(id))}
              rounds={active.session.rounds}
              isLoading={loadingRounds}
              memberNames={null}
            />
            {!loadingRounds && tasks.unplaced.length > 0 && (
              <section>
                <h3 className='font-semibold'>{t('roundInsights.session.unplaced')}</h3>
                {taskList(tasks.unplaced)}
              </section>
            )}
          </>
        )}
      </>
    );
  return (
    <>
      <Tabs
        value={group}
        onValueChange={(value) => {
          setSearch('');
          setPage(0);
          onGroup(value as SessionGroup);
        }}
      >
        <TabsList className='flex h-auto w-fit max-w-full flex-wrap'>
          {sessionGroups.map((g) => (
            <TabsTrigger key={g} value={g}>
              {t(`roundInsights.session.group.${g}`)} <span className='ml-1 tabular-nums'>{rows.filter((r) => r.group === g).length}</span>
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      <CoverageStrip summary={{ ...data.summary, coverage: sessionCoverage(filtered) }} isLoading={false} />
      {data.sessionsTruncated && (
        <p role='status' className='rounded-lg border border-amber-500/50 p-3 text-sm'>
          {t('roundInsights.session.truncated')}
        </p>
      )}
      <Totals rows={filtered} />
      <OutcomeSummary summaries={filtered.map((row) => row.session.summary)} />
      {group === 'user' && <p className='text-muted-foreground text-sm'>{t('roundInsights.session.mainNote')}</p>}
      <Card>
        <CardContent className='space-y-4'>
          <div className='flex flex-wrap items-center gap-2'>
            <h2 className='mr-auto font-semibold'>{t('roundInsights.session.list')}</h2>
            <div className='relative'>
              <Search className='text-muted-foreground absolute top-2.5 left-3 size-4' />
              <Input
                type='search'
                className='w-64 pl-9'
                value={search}
                onChange={(e) => {
                  setSearch(e.target.value);
                  setPage(0);
                }}
                placeholder={t('roundInsights.session.search')}
                aria-label={t('roundInsights.session.search')}
              />
            </div>
            <Select
              value={sort}
              onValueChange={(v) => {
                setSort(v as SessionSort);
                setPage(0);
              }}
            >
              <SelectTrigger aria-label={t('roundInsights.session.sortLabel')} className='w-44'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {sessionSorts.map((k) => (
                  <SelectItem key={k} value={k}>
                    {t(`roundInsights.session.sort.${k}`)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t(group === 'agent' ? 'roundInsights.session.agentTask' : 'roundInsights.session.name')}</TableHead>
                <TableHead>{t('roundInsights.filters.client')}</TableHead>
                {memberNames && <TableHead>{t('roundInsights.table.member')}</TableHead>}
                <TableHead className='text-right'>{t('roundInsights.kpi.rounds')}</TableHead>
                <TableHead className='text-right'>{t('roundInsights.table.calls')}</TableHead>
                <TableHead className='text-right'>{t('roundInsights.session.elapsed')}</TableHead>
                <TableHead className='text-right'>{t('roundInsights.session.tokens')}</TableHead>
                <TableHead className='text-right'>{t('roundInsights.kpi.anomalies')}</TableHead>
                <TableHead className='text-right'>{t('roundInsights.outcome.failed')}</TableHead>
                <TableHead className='text-right'>{t('roundInsights.outcome.canceled')}</TableHead>
                <TableHead>{t('roundInsights.session.active')}</TableHead>
                <TableHead />
              </TableRow>
            </TableHeader>
            <TableBody>
              {!filtered.length && (
                <TableRow>
                  <TableCell className='text-muted-foreground h-24 text-center' colSpan={memberNames ? 12 : 11}>
                    {t('roundInsights.session.empty')}
                  </TableCell>
                </TableRow>
              )}
              {visible.map((row) => (
                <TableRow key={row.session.key} className='cursor-pointer tabular-nums' onClick={() => onSelect(row.session.key)}>
                  <TableCell>
                    <button
                      type='button'
                      className='block max-w-[min(28rem,55vw)] cursor-pointer truncate text-left font-medium hover:underline'
                      title={row.question || title(row)}
                    >
                      {title(row)}
                    </button>
                    {row.session.auxiliary && (
                      <Badge className='mt-1' variant='outline'>
                        {t(row.session.parentKey ? 'roundInsights.session.linked' : 'roundInsights.session.unlinked')}
                      </Badge>
                    )}
                  </TableCell>
                  <TableCell>
                    <Badge variant='secondary'>{client(row)}</Badge>
                  </TableCell>
                  {memberNames && <TableCell>{row.member || '—'}</TableCell>}
                  <TableCell className='text-right'>{row.rounds}</TableCell>
                  <TableCell className='text-right'>{row.session.summary.callCount}</TableCell>
                  <TableCell className='text-right'>{formatDurationMs(row.duration)}</TableCell>
                  <TableCell className='text-right'>{row.tokens < 0 ? t('roundInsights.unknown') : formatTokenCount(row.tokens)}</TableCell>
                  <TableCell className='text-right'>{row.anomalies}</TableCell>
                  <TableCell className='text-right'>
                    {row.session.summary.failedRounds ? <Badge variant='destructive'>{row.session.summary.failedRounds}</Badge> : '0'}
                  </TableCell>
                  <TableCell className='text-muted-foreground text-right'>{row.session.summary.canceledRounds}</TableCell>
                  <TableCell className='text-muted-foreground'>{formatDateTime(row.latest)}</TableCell>
                  <TableCell>
                    <ChevronRight className='size-4' />
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
          <div className='text-muted-foreground flex flex-wrap items-center gap-2 text-xs'>
            <p className='mr-auto'>{t('roundInsights.session.note')}</p>
            {last > 0 && (
              <>
                <Button size='sm' variant='outline' disabled={!current} onClick={() => setPage(current - 1)}>
                  {t('roundInsights.session.prev')}
                </Button>
                {current + 1} / {last + 1}
                <Button size='sm' variant='outline' disabled={current === last} onClick={() => setPage(current + 1)}>
                  {t('roundInsights.session.next')}
                </Button>
              </>
            )}
          </div>
        </CardContent>
      </Card>
    </>
  );
}
