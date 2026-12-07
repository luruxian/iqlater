// 职责: 项目用量统计页，按成员展示所选时间范围的用量、失败与重试次数，并内联本月预算、超额（成员超额即暂停调用）标记与部门内停用操作。
// 关联文件:
//   frontend/src/features/usage-statistics/data/member-budget-rows.ts
//   frontend/src/features/usage-statistics/components/budget-cell.tsx
//   frontend/src/features/usage-statistics/components/member-status-action.tsx
//   frontend/src/features/usage-statistics/components/project-budget-banner.tsx
//   frontend/src/locales/en/base.json
//   frontend/src/locales/zh-CN/base.json
//   frontend/src/locales/en/projects.json
//   frontend/src/locales/zh-CN/projects.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   用量、失败、重试列跟随日期范围，预算相关列始终是当前自然月。
//   失败和重试来自请求记录，请求数来自用量记录；只有失败请求的成员请求数为 0。

import { useState, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Search, Loader2 } from 'lucide-react';
import { Skeleton } from '@/components/ui/skeleton';
import { Main } from '@/components/layout/main';
import { PageHeader } from '@/components/layout/page-header';
import { Button } from '@/components/ui/button';
import { DateRangePicker, type DateTimeRangeValue } from '@/components/date-range-picker';
import { buildDateRangeWhereClause } from '@/utils/date-range';
import { formatNumber } from '@/utils/format-number';
import { useGeneralSettings } from '@/features/system/data/system';
import { useUsageStatsByUser } from './data/usage-stats';
import { useProjectMemberBudgets } from './data/member-budgets';
import { budgetStatus, mergeMemberUsageRows } from './data/member-budget-rows';
import { BudgetCell } from './components/budget-cell';
import { MemberStatusAction } from './components/member-status-action';
import { ProjectBudgetBanner } from './components/project-budget-banner';
import { useAuthStore } from '@/stores/authStore';
import { Badge } from '@/components/ui/badge';
import { Progress } from '@/components/ui/progress';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Input } from '@/components/ui/input';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';

// 部门负责人不受个人预算拦截，所以超额时只有普通成员显示“已暂停调用”。
function CountHead({ label, hint }: { label: string; hint: string }) {
  return (
    <TableHead className='text-right text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase'>
      <Tooltip>
        <TooltipTrigger asChild>
          <span className='cursor-help underline decoration-dotted underline-offset-4'>{label}</span>
        </TooltipTrigger>
        <TooltipContent className='max-w-64 normal-case tracking-normal'>{hint}</TooltipContent>
      </Tooltip>
    </TableHead>
  );
}

function CountCell({ value, tone }: { value: number; tone: 'destructive' | 'warning' }) {
  const toneClass = tone === 'destructive' ? 'text-destructive' : 'text-amber-600 dark:text-amber-400';
  return (
    <TableCell className={`text-right font-mono text-sm border-0 bg-inherit px-4 py-3 ${value > 0 ? toneClass : 'text-muted-foreground'}`}>
      {formatNumber(value)}
    </TableCell>
  );
}

function RatioCell({ status, isOwner }: { status: ReturnType<typeof budgetStatus>; isOwner: boolean }) {
  const { t } = useTranslation();
  if (status.kind === 'unset') {
    return <span className='text-muted-foreground'>{t('usageStats.budget.unset')}</span>;
  }
  const percent = status.ratio === null ? null : `${Math.round(status.ratio * 100)}%`;
  const over = status.kind === 'over';
  // 超额时进度条填满并改用 destructive 色；比例本身可能超过 100%，只在文字里体现。
  const barValue = over ? 100 : Math.min(100, (status.ratio ?? 0) * 100);
  return (
    <div className='flex items-center justify-end gap-2'>
      <Progress
        value={barValue}
        aria-label={percent ?? t('usageStats.budget.over')}
        className={over ? 'bg-destructive/20 w-24 [&_[data-slot=progress-indicator]]:bg-destructive' : 'w-24'}
      />
      {percent && <span className={over ? 'text-destructive w-12 text-right' : 'w-12 text-right'}>{percent}</span>}
      {over && (
        <Badge variant='destructive'>{t(isOwner ? 'usageStats.budget.over' : 'usageStats.budget.overBlocked')}</Badge>
      )}
    </div>
  );
}

export default function UsageStatisticsPage() {
  const { t, i18n } = useTranslation();
  const [dateRange, setDateRange] = useState<DateTimeRangeValue | undefined>();
  const [searchTerm, setSearchTerm] = useState('');

  const timeWindowParam = useMemo(() => {
    if (!dateRange) return undefined;
    const where = buildDateRangeWhereClause(dateRange);
    if (!where.createdAtGTE && !where.createdAtLTE) return undefined;
    const fromStr = where.createdAtGTE || new Date(0).toISOString();
    const toStr = where.createdAtLTE || new Date().toISOString();
    return `custom:${fromStr},${toStr}`;
  }, [dateRange]);

  const { data, isLoading, isFetching, error } = useUsageStatsByUser(timeWindowParam);
  const { data: budgets, isLoading: isBudgetsLoading, error: budgetsError } = useProjectMemberBudgets();
  const currentUserId = useAuthStore((state) => state.auth.user?.id);
  const { data: generalSettings, isLoading: isSettingsLoading } = useGeneralSettings();

  const currencyCode = generalSettings?.currencyCode || 'USD';
  const locale = i18n.language.startsWith('zh') ? 'zh-CN' : 'en-US';

  const formatCurrency = (val: number) =>
    t('currencies.format', {
      val,
      currency: currencyCode,
      locale,
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
    });

  const allData = useMemo(() => {
    return mergeMemberUsageRows(data ?? [], budgets ?? []);
  }, [data, budgets]);

  const filteredData = useMemo(() => {
    if (!allData) return [];
    if (!searchTerm) return allData;
    return allData.filter((item) =>
      item.userName.toLowerCase().includes(searchTerm.toLowerCase())
    );
  }, [allData, searchTerm]);

  if (isLoading || isSettingsLoading || isBudgetsLoading) {
    return (
      <div className='flex-1 space-y-4 p-8 pt-6'>
        <Skeleton className='h-8 w-[200px]' />
        <Skeleton className='h-[400px] w-full' />
      </div>
    );
  }

  if (error) {
    return (
      <div className='flex-1 space-y-4 p-8 pt-6'>
        <div className='text-red-500'>{t('common.loadError')} {error.message}</div>
      </div>
    );
  }

  return (
    <>
      <PageHeader title={t('sidebar.items.usageStats')} description={t('usageStats.description')} />

      <Main fixed className='flex flex-col'>
        <ProjectBudgetBanner />

        <div className='flex items-center justify-between gap-4 mb-4 flex-shrink-0'>
          <div className='flex items-center gap-2'>
            <div className='relative w-72'>
              <Search className='absolute left-2.5 top-2.5 h-4 w-4 text-muted-foreground' />
              <Input
                type='search'
                placeholder={t('search.placeholder')}
                className='h-8 pl-8'
                value={searchTerm}
                onChange={(e) => setSearchTerm(e.target.value)}
              />
            </div>
            <DateRangePicker value={dateRange} onChange={setDateRange} />
            {dateRange && (dateRange.from || dateRange.to) && (
              <Button
                variant='ghost'
                onClick={() => setDateRange(undefined)}
                className='h-8 px-2'
                size='sm'
              >
                {t('common.filters.reset')}
              </Button>
            )}
          </div>
        </div>

        {budgetsError && (
          <Alert>
            <AlertDescription>{t('usageStats.budget.loadError')}</AlertDescription>
          </Alert>
        )}

        <div className='shadow-soft relative flex-1 overflow-auto overflow-x-hidden rounded-2xl border border-[var(--table-border)]'>
          {filteredData.length === 0 ? (
            <div className='flex h-[200px] items-center justify-center bg-[var(--table-background)] rounded-2xl'>
              <div className='text-muted-foreground text-sm'>
                {searchTerm ? t('common.noResults') : t('dashboard.charts.noUserData')}
              </div>
            </div>
          ) : (
            <Table className='border-separate border-spacing-0 rounded-2xl bg-[var(--table-background)]'>
              <TableHeader className='sticky top-0 z-20 bg-[var(--table-header)] shadow-sm'>
                <TableRow className='group/row border-0'>
                  <TableHead className='w-12 text-center text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase'>#</TableHead>
                  <TableHead className='text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase'>{t('dashboard.stats.user')}</TableHead>
                  <TableHead className='text-right text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase'>{t('dashboard.stats.requestCount')}</TableHead>
                  <TableHead className='text-right text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase'>{t('dashboard.stats.tokenCount')}</TableHead>
                  <TableHead className='text-right text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase'>{t('dashboard.stats.userCost')}</TableHead>
                  <CountHead label={t('usageStats.outcomes.failed')} hint={t('usageStats.outcomes.failedHint')} />
                  <CountHead label={t('usageStats.outcomes.retries')} hint={t('usageStats.outcomes.retriesHint')} />
                  <TableHead className='text-right text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase'>{t('usageStats.budget.budget')}</TableHead>
                  <TableHead className='text-right text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase'>{t('usageStats.budget.monthSpent')}</TableHead>
                  <TableHead className='text-right text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase'>{t('usageStats.budget.ratio')}</TableHead>
                  <TableHead className='text-right text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase'>{t('usageStats.budget.actions')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody className='space-y-1 !bg-[var(--table-background)] p-2'>
                {filteredData.map((item, index) => (
                  <TableRow
                    key={item.userId}
                    className='group/row table-row-hover rounded-xl border-0 !bg-[var(--table-background)] transition-all duration-200 ease-in-out'
                  >
                    <TableCell className='text-muted-foreground text-center text-xs border-0 bg-inherit px-4 py-3'>{index + 1}</TableCell>
                    <TableCell className='font-medium border-0 bg-inherit px-4 py-3'>
                      {item.userName}
                      {item.budget?.suspended && (
                        <Badge variant='secondary' className='ml-2'>{t('usageStats.budget.suspended')}</Badge>
                      )}
                    </TableCell>
                    <TableCell className='text-right font-mono text-sm border-0 bg-inherit px-4 py-3'>{formatNumber(item.requestCount)}</TableCell>
                    <TableCell className='text-right font-mono text-sm border-0 bg-inherit px-4 py-3'>{formatNumber(item.totalTokens)}</TableCell>
                    <TableCell className='text-right font-mono text-sm border-0 bg-inherit px-4 py-3'>{formatCurrency(item.totalCost)}</TableCell>
                    <CountCell value={item.failedCount} tone='destructive' />
                    <CountCell value={item.retryCount} tone='warning' />
                    <TableCell className='text-right font-mono text-sm border-0 bg-inherit px-4 py-3'>
                      <BudgetCell
                        userId={item.userId}
                        monthlyBudget={item.budget?.monthlyBudget ?? null}
                        editable={item.budget !== null}
                        formatCurrency={formatCurrency}
                      />
                    </TableCell>
                    <TableCell className='text-right font-mono text-sm border-0 bg-inherit px-4 py-3'>
                      {item.budget && (
                        <>
                          {formatCurrency(item.budget.monthSpent)}
                          {item.budget.monthUnpricedCount > 0 && (
                            <span className='text-muted-foreground ml-1 text-xs'>
                              {t('usageStats.budget.unpriced', { count: item.budget.monthUnpricedCount })}
                            </span>
                          )}
                        </>
                      )}
                    </TableCell>
                    <TableCell className='text-right font-mono text-sm border-0 bg-inherit px-4 py-3'>
                      {item.budget && <RatioCell status={budgetStatus(item.budget.monthSpent, item.budget.monthlyBudget)} isOwner={item.budget.isOwner} />}
                    </TableCell>
                    <TableCell className='text-right border-0 bg-inherit px-4 py-3'>
                      {item.budget && (
                        <MemberStatusAction
                          userId={item.userId}
                          userName={item.userName}
                          suspended={item.budget.suspended}
                          isOwner={item.budget.isOwner}
                          isSelf={item.userId === currentUserId}
                        />
                      )}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
          {isFetching && (
            <div className='absolute inset-0 flex items-center justify-center bg-background/50 rounded-2xl z-30'>
              <Loader2 className='h-6 w-6 animate-spin text-muted-foreground' />
            </div>
          )}
        </div>
      </Main>
    </>
  );
}

