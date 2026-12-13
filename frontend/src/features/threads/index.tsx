import { useState, useCallback, useEffect, useMemo } from 'react';
import type { SortingState } from '@tanstack/react-table';
import { useTranslation } from 'react-i18next';
import { useSelectedProjectId } from '@/stores/projectStore';
import { buildDateRangeWhereClause, type DateTimeRangeValue } from '@/utils/date-range';
import { useAutoRefreshInterval } from '@/hooks/use-auto-refresh-interval';
import { useDebounce } from '@/hooks/use-debounce';
import { usePaginationSearch } from '@/hooks/use-pagination-search';
import useInterval from '@/hooks/useInterval';
import { Main } from '@/components/layout/main';
import { PageHeader } from '@/components/layout/page-header';
import { CodexImportDialog } from './components/codex-import-dialog';
import { ThreadsTable } from './components/threads-table';
import { highConsumptionWhere, sortingToThreadOrder } from './data/consumption';
import type { Thread } from './data/schema';
import { useCurrentThreadConsumptionRule, useThreads } from './data/threads';

function ThreadsContent() {
  const { startCursor, endCursor, pageSize, setCursors, setPageSize, resetCursor, paginationArgs, cursorHistory } = usePaginationSearch({
    defaultPageSize: 20,
    pageSizeStorageKey: 'threads-table-page-size',
  });
  const [dateRange, setDateRange] = useState<DateTimeRangeValue | undefined>();
  const [threadIdFilter, setThreadIdFilter] = useState<string>('');
  const [statusFilter, setStatusFilter] = useState<string[]>([]);
  const [sorting, setSorting] = useState<SortingState>([]);
  const [sortingCursorResetPending, setSortingCursorResetPending] = useState(false);
  const [onlyHighConsumption, setOnlyHighConsumption] = useState(false);
  const { data: consumptionRule } = useCurrentThreadConsumptionRule();
  const [autoRefreshInterval, setAutoRefreshInterval] = useAutoRefreshInterval('threads-auto-refresh-interval-ms');
  const debouncedThreadIdFilter = useDebounce(threadIdFilter, 300);

  const hasPaginationCursor = Boolean(startCursor || endCursor || cursorHistory.length > 0);

  // 换排序后旧游标对新顺序无效；resetCursor 生效前先按第一页取数，写法同 traces。
  useEffect(() => {
    if (sortingCursorResetPending && !hasPaginationCursor) {
      setSortingCursorResetPending(false);
    }
  }, [hasPaginationCursor, sortingCursorResetPending]);

  const whereClause = (() => {
    const where: { [key: string]: any } = {
      ...buildDateRangeWhereClause(dateRange),
    };

    if (debouncedThreadIdFilter.trim()) {
      where.threadIDContains = debouncedThreadIdFilter.trim();
    }

    // Status filter: if specific statuses selected, use statusIn; otherwise default to non-archived
    if (statusFilter.length > 0) {
      where.statusIn = statusFilter;
    } else {
      where.statusNEQ = 'archived';
    }

    // 规则未启用时开关隐藏，也不能带着旧的开关值过滤。
    Object.assign(where, highConsumptionWhere(onlyHighConsumption && consumptionRule?.enabled === true));

    return where;
  })();

  const orderBy = useMemo(() => sortingToThreadOrder(sorting), [sorting]);

  const { data, isLoading, refetch } = useThreads({
    ...(sortingCursorResetPending ? { first: pageSize } : paginationArgs),
    where: whereClause,
    orderBy,
  });

  const threads: Thread[] = data ? data.edges.map(({ node }) => node) : [];
  const pageInfo = data?.pageInfo;
  const isFirstPage = !paginationArgs.after && cursorHistory.length === 0;

  const autoRefreshResumeKey = useInterval(
    () => {
      refetch();
    },
    isFirstPage ? autoRefreshInterval : null,
    { refreshOnResume: true }
  );

  const handleNextPage = () => {
    if (pageInfo?.hasNextPage && pageInfo.endCursor) {
      setCursors(pageInfo.startCursor ?? undefined, pageInfo.endCursor ?? undefined, 'after');
    }
  };

  const handlePreviousPage = () => {
    if (pageInfo?.hasPreviousPage) {
      setCursors(pageInfo.startCursor ?? undefined, pageInfo.endCursor ?? undefined, 'before');
    }
  };

  const handlePageSizeChange = (newPageSize: number) => {
    setPageSize(newPageSize);
    resetCursor();
  };

  const handleDateRangeChange = useCallback(
    (range: DateTimeRangeValue | undefined) => {
      setDateRange(range);
      resetCursor();
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    []
  );

  const handleThreadIdFilterChange = useCallback(
    (threadId: string) => {
      setThreadIdFilter(threadId);
      resetCursor();
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    []
  );

  const handleStatusFilterChange = useCallback(
    (statuses: string[]) => {
      setStatusFilter(statuses);
      resetCursor();
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    []
  );

  const handleSortingChange = useCallback(
    (updater: SortingState | ((previous: SortingState) => SortingState)) => {
      if (hasPaginationCursor) {
        setSortingCursorResetPending(true);
      }
      setSorting((previous) => (typeof updater === 'function' ? updater(previous) : updater));
      resetCursor();
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [hasPaginationCursor]
  );

  const handleOnlyHighConsumptionChange = useCallback(
    (value: boolean) => {
      setOnlyHighConsumption(value);
      resetCursor();
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    []
  );

  return (
    <div className='flex flex-1 flex-col overflow-hidden'>
      <ThreadsTable
        data={threads}
        loading={isLoading}
        pageInfo={pageInfo}
        pageSize={pageSize}
        totalCount={data?.totalCount}
        dateRange={dateRange}
        threadIdFilter={threadIdFilter}
        statusFilter={statusFilter}
        onNextPage={handleNextPage}
        onPreviousPage={handlePreviousPage}
        onPageSizeChange={handlePageSizeChange}
        onDateRangeChange={handleDateRangeChange}
        onThreadIdFilterChange={handleThreadIdFilterChange}
        onStatusFilterChange={handleStatusFilterChange}
        onRefresh={refetch}
        showRefresh={isFirstPage}
        autoRefreshInterval={autoRefreshInterval}
        autoRefreshResumeKey={autoRefreshResumeKey}
        onAutoRefreshIntervalChange={setAutoRefreshInterval}
        sorting={sorting}
        onSortingChange={handleSortingChange}
        rule={consumptionRule}
        onlyHighConsumption={onlyHighConsumption}
        onOnlyHighConsumptionChange={handleOnlyHighConsumptionChange}
      />
    </div>
  );
}

export default function ThreadsManagement() {
  const { t } = useTranslation();
  const selectedProjectId = useSelectedProjectId();

  return (
    <>
      <PageHeader
        title={t('threads.title')}
        description={t('threads.description')}
        actions={<CodexImportDialog key={selectedProjectId} />}
      />

      <Main fixed>
        <ThreadsContent key={selectedProjectId} />
      </Main>
    </>
  );
}
