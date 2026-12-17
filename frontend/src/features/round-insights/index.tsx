// 职责: 轮次诊断概览页：筛选条件、数据覆盖度、KPI、轮次表格、间隔与异常分布。
// 关联文件:
//   frontend/src/features/round-insights/data/round-insights.ts
//   frontend/src/features/round-insights/components/rounds-table.tsx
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

import { useMemo, useState } from 'react';
import { RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { formatUserName } from '@/lib/utils';
import { useDebounce } from '@/hooks/use-debounce';
import { useRequestPermissions } from '@/hooks/useRequestPermissions';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Main } from '@/components/layout/main';
import { PageHeader } from '@/components/layout/page-header';
import { useUsers } from '@/features/proejct-users/data/users';
import { AnomalyCard } from './components/anomaly-card';
import { CoverageStrip } from './components/coverage-strip';
import { GapsCard } from './components/gaps-card';
import { RoundsTable } from './components/rounds-table';
import { SummaryCards } from './components/summary-cards';
import { useRoundInsights } from './data/round-insights';
import type { RoundInsightsSort } from './data/schema';

const HOUR_MS = 60 * 60 * 1000;
const RANGE_PRESETS = [
  { value: 'last24h', spanMs: 24 * HOUR_MS },
  { value: 'last7d', spanMs: 7 * 24 * HOUR_MS },
  { value: 'last30d', spanMs: 30 * 24 * HOUR_MS },
] as const;
type RangePreset = (typeof RANGE_PRESETS)[number]['value'];

const ALL_MEMBERS = 'all';
const ROUNDS_LIMIT = 50;

function nextMinute(): number {
  return Math.ceil(Date.now() / 60_000) * 60_000;
}

function RoundInsightsContent() {
  const { t } = useTranslation();
  const [preset, setPreset] = useState<RangePreset>('last7d');
  const [windowEnd, setWindowEnd] = useState<number>(nextMinute);
  const [memberId, setMemberId] = useState<string>(ALL_MEMBERS);
  const [modelFilter, setModelFilter] = useState('');
  const [sort, setSort] = useState<RoundInsightsSort>('duration');
  const debouncedModel = useDebounce(modelFilter.trim(), 300);

  const { canViewUsers } = useRequestPermissions();
  const { data: usersData } = useUsers(undefined, { disableAutoFetch: !canViewUsers });
  const members = useMemo(
    () => (canViewUsers && usersData ? usersData.edges.map(({ node }) => ({ id: node.id, name: formatUserName(node.firstName, node.lastName) || node.email })) : null),
    [canViewUsers, usersData]
  );
  const memberNames = useMemo(() => (members ? new Map(members.map((member) => [member.id, member.name])) : null), [members]);

  const spanMs = RANGE_PRESETS.find((item) => item.value === preset)?.spanMs ?? RANGE_PRESETS[1].spanMs;
  const { data, isLoading, isFetching, error, refetch } = useRoundInsights({
    startTime: new Date(windowEnd - spanMs).toISOString(),
    endTime: new Date(windowEnd).toISOString(),
    userID: memberId === ALL_MEMBERS ? undefined : memberId,
    modelID: debouncedModel || undefined,
    sort,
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
      <Select value={preset} onValueChange={(value) => setPreset(value as RangePreset)}>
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
        <Select value={memberId} onValueChange={setMemberId}>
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
      <Input
        className='w-[200px]'
        value={modelFilter}
        onChange={(event) => setModelFilter(event.target.value)}
        placeholder={t('roundInsights.filters.modelPlaceholder')}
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
          {error && (
            <Alert variant='destructive'>
              <AlertDescription>{t('roundInsights.errors.loadFailed')}</AlertDescription>
            </Alert>
          )}
          <CoverageStrip summary={data?.summary} isLoading={isLoading} />
          <SummaryCards summary={data?.summary} isLoading={isLoading} />
          <RoundsTable
            rounds={data?.rounds ?? []}
            isLoading={isLoading}
            sort={sort}
            onSortChange={setSort}
            memberNames={memberNames}
            limit={ROUNDS_LIMIT}
          />
          <div className='grid grid-cols-1 gap-4 lg:grid-cols-2'>
            <GapsCard summary={data?.summary} isLoading={isLoading} />
            <AnomalyCard summary={data?.summary} isLoading={isLoading} />
          </div>
        </div>
      </Main>
    </>
  );
}

export default function RoundInsightsPage() {
  return <RoundInsightsContent />;
}
