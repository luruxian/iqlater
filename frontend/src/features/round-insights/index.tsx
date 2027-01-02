// 职责: 会话分析和全局排行入口，管理两者共享的筛选条件和导航状态。
// 关联文件:
//   frontend/src/features/round-insights/data/round-insights.ts
//   frontend/src/features/round-insights/components/rounds-table.tsx
//   frontend/src/features/round-insights/components/session-analysis.tsx
//   frontend/src/features/round-insights/components/model-filter.tsx
//   frontend/src/features/proejct-users/data/users.ts
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   项目级页面，数据请求带 X-Project-ID（见 data/round-insights.ts）。
//   时间窗口终点取整到分钟并存在 state 中，避免每次渲染 queryKey 都变化；刷新按钮才会重新取当前时间。
//   成员名单需要 read_users 权限，没有权限时不显示成员筛选和成员列，也不会触发会弹错误提示的请求。
//   当前时间窗口同时作为会话 Token 分析的默认范围（since/until），范围随筛选变化。
import { useMemo, useState } from 'react';
import { getRouteApi } from '@tanstack/react-router';
import { RefreshCw, TriangleAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useSelectedProjectId } from '@/stores/projectStore';
import { formatUserName } from '@/lib/utils';
import { useRequestPermissions } from '@/hooks/useRequestPermissions';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { Main } from '@/components/layout/main';
import { PageHeader } from '@/components/layout/page-header';
import { useUsers } from '@/features/proejct-users/data/users';
import { AnomalyCard } from './components/anomaly-card';
import { CoverageStrip } from './components/coverage-strip';
import { GapsCard } from './components/gaps-card';
import { ModelFilter } from './components/model-filter';
import { RoundsTable } from './components/rounds-table';
import { SessionAnalysis } from './components/session-analysis';
import { SummaryCards } from './components/summary-cards';
import { useRoundInsights } from './data/round-insights';
import { oversizedCount } from './data/sessions';

const route = getRouteApi('/_authenticated/project/round-insights/');

const HOUR_MS = 60 * 60 * 1000;
const RANGE_PRESETS = [
  { value: 'last24h', spanMs: 24 * HOUR_MS },
  { value: 'last7d', spanMs: 7 * 24 * HOUR_MS },
  { value: 'last30d', spanMs: 30 * 24 * HOUR_MS },
] as const;
type RangePreset = (typeof RANGE_PRESETS)[number]['value'];

const ALL_MEMBERS = 'all';
const CLIENTS = ['all', 'codex', 'harness', 'claude-code', 'opencode', 'other'] as const;
const ROUNDS_LIMIT = 50;

function nextMinute(): number {
  return Math.ceil(Date.now() / 60_000) * 60_000;
}

function RoundInsightsContent() {
  const { t } = useTranslation();
  const search = route.useSearch();
  const navigate = route.useNavigate();
  const {
    range: preset = 'last7d',
    member: memberId = ALL_MEMBERS,
    client = 'all',
    models: modelIDs = [],
    rankBy: sort = 'duration',
    ranking = false,
  } = search;
  function changeScope(patch: Partial<typeof search>) {
    navigate({ search: { ...search, models: undefined, session: undefined, ...patch }, replace: true });
  }
  const [windowEnd, setWindowEnd] = useState<number>(nextMinute);

  const { canViewUsers } = useRequestPermissions();
  const { data: usersData } = useUsers(undefined, { disableAutoFetch: !canViewUsers });
  const members = useMemo(
    () =>
      canViewUsers && usersData
        ? usersData.edges.map(({ node }) => ({ id: node.id, name: formatUserName(node.firstName, node.lastName) || node.email }))
        : null,
    [canViewUsers, usersData]
  );
  const memberNames = useMemo(() => (members ? new Map(members.map((member) => [member.id, member.name])) : null), [members]);

  const spanMs = RANGE_PRESETS.find((item) => item.value === preset)?.spanMs ?? RANGE_PRESETS[1].spanMs;
  const startTime = new Date(windowEnd - spanMs).toISOString();
  const endTime = new Date(windowEnd).toISOString();
  const { data, isLoading, isFetching, isPlaceholderData, error, refetch } = useRoundInsights({
    sessions: !ranking,
    sessionKey: ranking ? undefined : search.session,
    startTime,
    endTime,
    userID: canViewUsers && memberId !== ALL_MEMBERS ? memberId : undefined,
    client: client === 'all' ? undefined : client,
    modelIDs: modelIDs.length ? modelIDs : undefined,
    sort: ranking ? sort : 'duration',
    limit: ROUNDS_LIMIT,
  });

  const handleRefresh = () => {
    const next = nextMinute();
    if (next === windowEnd) {
      refetch();
    } else {
      setWindowEnd(next);
    }
  };

  const actions = (
    <div className='flex flex-wrap items-center gap-2'>
      <Select
        value={preset}
        onValueChange={(value) => {
          changeScope({ range: value as RangePreset });
        }}
      >
        <SelectTrigger className='w-[150px]' aria-label={t('roundInsights.filters.rangeLabel')}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {RANGE_PRESETS.map((item) => (
            <SelectItem key={item.value} value={item.value}>
              {t(`roundInsights.filters.range.${item.value}`)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {members && members.length > 0 && (
        <Select
          value={memberId}
          onValueChange={(value) => {
            changeScope({ member: value === ALL_MEMBERS ? undefined : value });
          }}
        >
          <SelectTrigger className='w-[160px]' aria-label={t('roundInsights.filters.member')}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL_MEMBERS}>{t('roundInsights.filters.allMembers')}</SelectItem>
            {members.map((member) => (
              <SelectItem key={member.id} value={member.id}>
                {member.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )}
      <Select
        value={client}
        onValueChange={(value) => {
          changeScope({ client: value === 'all' ? undefined : (value as typeof search.client) });
        }}
      >
        <SelectTrigger className='w-[180px]' aria-label={t('roundInsights.filters.client')}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {CLIENTS.map((value) => (
            <SelectItem key={value} value={value}>
              {t(`roundInsights.filters.clients.${value}`)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <ModelFilter
        options={data?.modelOptions ?? []}
        selected={modelIDs}
        onChange={(ids) => changeScope({ models: ids.length ? ids : undefined })}
        loading={isLoading}
      />
      <Button variant='outline' size='icon' onClick={handleRefresh} disabled={isFetching} aria-label={t('common.refresh')}>
        <RefreshCw className={isFetching ? 'animate-spin' : undefined} />
      </Button>
    </div>
  );

  return (
    <>
      <PageHeader title={t('roundInsights.title')} description={t('roundInsights.description')} actions={actions} />

      <Main fixed>
        <div className='flex-1 space-y-4 overflow-auto pb-4'>
          <Tabs
            value={ranking ? 'ranking' : 'sessions'}
            onValueChange={(value) => navigate({ search: { ...search, ranking: value === 'ranking' || undefined, session: undefined } })}
          >
            <TabsList>
              <TabsTrigger value='sessions'>{t('roundInsights.session.analysis')}</TabsTrigger>
              <TabsTrigger value='ranking'>{t('roundInsights.session.ranking')}</TabsTrigger>
            </TabsList>
          </Tabs>
          {error && (
            <Alert variant='destructive'>
              <AlertDescription>{t('roundInsights.errors.loadFailed')}</AlertDescription>
            </Alert>
          )}
          {oversizedCount(data) > 0 && (
            <Alert>
              <TriangleAlert className='size-4' />
              <AlertDescription>{t('roundInsights.coverage.oversized', { count: oversizedCount(data) })}</AlertDescription>
            </Alert>
          )}
          {/* Keep local search, sort and pagination alive across tab changes without putting search text in the URL. */}
          <SessionAnalysis
            data={ranking ? undefined : data}
            isLoading={!ranking && isLoading}
            loadingRounds={isPlaceholderData}
            memberNames={memberNames}
            selected={search.session}
            group={search.group ?? 'user'}
            range={{ since: startTime, until: endTime }}
            onGroup={(group) => navigate({ search: { ...search, group, session: undefined }, replace: true })}
            onSelect={(session) => navigate({ search: { ...search, session } })}
          />
          {ranking && (
            <>
              <CoverageStrip summary={data?.summary} isLoading={isLoading} />
              <SummaryCards summary={data?.summary} isLoading={isLoading} />
              <RoundsTable
                rounds={data?.rounds ?? []}
                isLoading={isLoading}
                sort={sort}
                onSortChange={(rankBy) => navigate({ search: { ...search, rankBy }, replace: true })}
                memberNames={memberNames}
                limit={ROUNDS_LIMIT}
              />
              <div className='grid grid-cols-1 gap-4 lg:grid-cols-2'>
                <GapsCard summary={data?.summary} isLoading={isLoading} />
                <AnomalyCard summary={data?.summary} isLoading={isLoading} />
              </div>
            </>
          )}
        </div>
      </Main>
    </>
  );
}

export default function RoundInsightsPage() {
  const projectID = useSelectedProjectId();
  return <RoundInsightsContent key={projectID} />;
}
