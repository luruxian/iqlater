// 职责: 在线程主表展示实时线程和独立分页的个人 Codex 导入会话。
// 关联文件:
//   frontend/src/features/threads/components/codex-import-dialog.tsx
//   frontend/src/features/threads/components/threads-columns.tsx
//   frontend/src/locales/en/codexArchive.json
//   frontend/src/locales/zh-CN/codexArchive.json
// 注意事项: 导入行不调用线程操作接口；不伪造调用统计，与实时线程分别分页和筛选。
import { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import {
  ColumnFiltersState,
  RowData,
  SortingState,
  VisibilityState,
  flexRender,
  getCoreRowModel,
  getFacetedRowModel,
  getFacetedUniqueValues,
  getFilteredRowModel,
  useReactTable,
} from '@tanstack/react-table';
import { motion, AnimatePresence } from 'framer-motion';
import { useTranslation } from 'react-i18next';
import { useSelectedProjectId } from '@/stores/projectStore';
import { apiRequest } from '@/lib/api-client';
import type { DateTimeRangeValue } from '@/utils/date-range';
import type { AutoRefreshInterval } from '@/hooks/use-auto-refresh-interval';
import { useAnimatedList } from '@/hooks/useAnimatedList';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { TableSkeleton } from '@/components/ui/table-skeleton';
import { ServerSidePagination } from '@/components/server-side-pagination';
import { Thread, ThreadConnection, ThreadConsumptionRule } from '../data/schema';
import { CodexImportDialog } from './codex-import-dialog';
import { ThreadsTableToolbar } from './data-table-toolbar';
import { useThreadsColumns } from './threads-columns';

const MotionTableRow = motion(TableRow);

declare module '@tanstack/react-table' {
  // eslint-disable-next-line @typescript-eslint/no-unused-vars
  interface ColumnMeta<TData extends RowData, TValue> {
    className: string;
  }
}

interface ThreadsTableProps {
  data: Thread[];
  loading?: boolean;
  pageInfo?: ThreadConnection['pageInfo'];
  pageSize: number;
  totalCount?: number;
  dateRange?: DateTimeRangeValue;
  threadIdFilter: string;
  statusFilter?: string[];
  onNextPage: () => void;
  onPreviousPage: () => void;
  onPageSizeChange: (pageSize: number) => void;
  onDateRangeChange: (range: DateTimeRangeValue | undefined) => void;
  onThreadIdFilterChange: (threadId: string) => void;
  onStatusFilterChange?: (statuses: string[]) => void;
  onRefresh: () => void;
  showRefresh: boolean;
  autoRefreshInterval?: AutoRefreshInterval;
  autoRefreshResumeKey?: number;
  onAutoRefreshIntervalChange?: (interval: AutoRefreshInterval) => void;
  sorting: SortingState;
  onSortingChange: (updater: SortingState | ((previous: SortingState) => SortingState)) => void;
  rule?: ThreadConsumptionRule;
  onlyHighConsumption: boolean;
  onOnlyHighConsumptionChange: (value: boolean) => void;
}

export function ThreadsTable({
  data,
  loading,
  pageInfo,
  totalCount,
  pageSize,
  dateRange,
  threadIdFilter,
  statusFilter = [],
  onNextPage,
  onPreviousPage,
  onPageSizeChange,
  onDateRangeChange,
  onThreadIdFilterChange,
  onStatusFilterChange,
  onRefresh,
  showRefresh,
  autoRefreshInterval = null,
  autoRefreshResumeKey = 0,
  onAutoRefreshIntervalChange,
  sorting,
  onSortingChange,
  rule,
  onlyHighConsumption,
  onOnlyHighConsumptionChange,
}: ThreadsTableProps) {
  const { t } = useTranslation();
  const projectId = useSelectedProjectId();
  const [archiveOffset, setArchiveOffset] = useState(0);
  const [archiveCategory, setArchiveCategory] = useState('all');
  const [includeTests, setIncludeTests] = useState(false);
  const archives = useQuery({
    queryKey: ['codex-imports', projectId, archiveOffset, archiveCategory, includeTests],
    enabled: !!projectId,
    queryFn: () =>
      apiRequest<{
        items: { id: string; title?: string; message_count: number; created_at: string; metadata?: { provider?: string; session_id?: string; session_category?: string; test_data?: boolean } }[];
      }>(`/admin/codex/imported-sessions?offset=${archiveOffset}&category=${archiveCategory}&include_tests=${includeTests}`, { requireAuth: true, headers: { 'X-Project-ID': projectId || '' } }),
  });
  const threadsColumns = useThreadsColumns(rule);
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([]);
  const [columnVisibility, setColumnVisibility] = useState<VisibilityState>({});
  const [rowSelection, setRowSelection] = useState({});

  const animationResetKey = useMemo(
    () => JSON.stringify({ dateRange, threadIdFilter, statusFilter, autoRefreshResumeKey, sorting, onlyHighConsumption }),
    [dateRange, threadIdFilter, statusFilter, autoRefreshResumeKey, sorting, onlyHighConsumption]
  );
  const displayedData = useAnimatedList(data, showRefresh && autoRefreshInterval !== null, pageSize, animationResetKey);

  const table = useReactTable({
    data: displayedData,
    getRowId: (row) => row.id,
    columns: threadsColumns,
    state: {
      sorting,
      columnFilters,
      columnVisibility,
      rowSelection,
    },
    enableRowSelection: true,
    onRowSelectionChange: setRowSelection,
    onSortingChange,
    onColumnFiltersChange: setColumnFilters,
    onColumnVisibilityChange: setColumnVisibility,
    getCoreRowModel: getCoreRowModel(),
    getFilteredRowModel: getFilteredRowModel(),
    getFacetedRowModel: getFacetedRowModel(),
    getFacetedUniqueValues: getFacetedUniqueValues(),
    manualPagination: true,
    manualFiltering: true,
    manualSorting: true,
  });

  return (
    <div className='flex flex-1 flex-col overflow-hidden'>
      <ThreadsTableToolbar
        table={table}
        dateRange={dateRange}
        onDateRangeChange={onDateRangeChange}
        threadIdFilter={threadIdFilter}
        onThreadIdFilterChange={onThreadIdFilterChange}
        statusFilter={statusFilter}
        onStatusFilterChange={onStatusFilterChange}
        onRefresh={() => {
          onRefresh();
          void archives.refetch();
        }}
        showRefresh={showRefresh}
        autoRefreshInterval={autoRefreshInterval}
        onAutoRefreshIntervalChange={onAutoRefreshIntervalChange}
        onlyHighConsumption={onlyHighConsumption}
        onOnlyHighConsumptionChange={rule?.enabled ? onOnlyHighConsumptionChange : undefined}
      />
      <div className='mt-3 flex flex-wrap items-center gap-2 text-xs' role='status'>
        <span className='text-muted-foreground'>{t('codexArchive.listNote')}</span>
        <Select value={archiveCategory} onValueChange={(value) => { setArchiveCategory(value); setArchiveOffset(0); }}>
          <SelectTrigger className='w-44' aria-label={t('codexArchive.archiveFilter')}><SelectValue /></SelectTrigger>
          <SelectContent>{['all', 'desktop', 'interactive', 'exec', 'other', 'unknown'].map((c) => <SelectItem key={c} value={c}>{t(`codexArchive.category_${c}`)}</SelectItem>)}</SelectContent>
        </Select>
        <label className='flex items-center gap-1'><Checkbox checked={includeTests} onCheckedChange={(value) => { setIncludeTests(value === true); setArchiveOffset(0); }} />{t('codexArchive.includeTests')}</label>
        {archives.isLoading && <span>{t('codexArchive.loading')}</span>}
        {archives.error && <span className='text-destructive'>{archives.error.message}</span>}
        <Button
          variant='outline'
          size='sm'
          disabled={archiveOffset === 0 || archives.isFetching}
          onClick={() => setArchiveOffset(Math.max(0, archiveOffset - 50))}
        >
          {t('codexArchive.previous')}
        </Button>
        <Button
          variant='outline'
          size='sm'
          disabled={archives.data?.items.length !== 50 || archives.isFetching}
          onClick={() => setArchiveOffset(archiveOffset + 50)}
        >
          {t('codexArchive.next')}
        </Button>
      </div>
      <div className='shadow-soft relative mt-4 flex-1 overflow-auto rounded-2xl border border-[var(--table-border)]'>
        <Table data-testid='threads-table' className='border-separate border-spacing-0 rounded-2xl bg-[var(--table-background)]'>
          <TableHeader className='sticky top-0 z-20 bg-[var(--table-header)] shadow-sm'>
            {table.getHeaderGroups().map((headerGroup) => (
              <TableRow key={headerGroup.id} className='group/row border-0'>
                {headerGroup.headers.map((header) => (
                  <TableHead
                    key={header.id}
                    colSpan={header.colSpan}
                    className={`${header.column.columnDef.meta?.className ?? ''} text-muted-foreground border-0 text-xs font-semibold tracking-wider uppercase`}
                  >
                    {header.isPlaceholder ? null : flexRender(header.column.columnDef.header, header.getContext())}
                  </TableHead>
                ))}
              </TableRow>
            ))}
          </TableHeader>
          <TableBody className='space-y-1 !bg-[var(--table-background)] p-2'>
            {archives.data?.items.map((archive) => (
              <TableRow key={`codex-${archive.id}`} data-testid='codex-import-row'>
                {table.getVisibleLeafColumns().map((column) => (
                  <TableCell key={column.id} className='border-b border-[var(--table-border)] py-3 text-xs'>
                    {column.id === 'id' ? (
                      <span title={archive.id} className='font-mono'>
                        {archive.metadata?.provider === 'claude_code' ? 'Claude Code' : 'Codex'} · {archive.id.slice(-8)}
                      </span>
                    ) : column.id === 'threadID' ? (
                      <div className='max-w-64 space-y-1'>
                        <Badge variant='secondary'>{archive.metadata?.provider === 'claude_code' ? 'Claude Code' : 'Codex'} · {t('codexArchive.source')} · {t(`codexArchive.category_${archive.metadata?.session_category || 'unknown'}`)}</Badge>
                        {archive.metadata?.test_data && <Badge variant='outline'>{t('codexArchive.testData')}</Badge>}
                        <div className='truncate font-mono' title={archive.metadata?.session_id || archive.id}>
                          {archive.metadata?.session_id || archive.id}
                        </div>
                      </div>
                    ) : column.id === 'firstUserQuery' ? (
                      <div className='max-w-96 truncate' title={archive.title}>
                        {archive.title || archive.id}
                        <div className='text-muted-foreground'>{t('codexArchive.messageCount', { count: archive.message_count })}</div>
                      </div>
                    ) : column.id === 'createdAt' ? (
                      new Date(archive.created_at).toLocaleString()
                    ) : column.id === 'details' ? (
                      <CodexImportDialog initialConversationId={archive.id} />
                    ) : (
                      <span title={t('codexArchive.noUsage')}>—</span>
                    )}
                  </TableCell>
                ))}
              </TableRow>
            ))}
            {loading ? (
              <TableSkeleton rows={pageSize} columns={threadsColumns.length} />
            ) : table.getRowModel().rows?.length ? (
              <AnimatePresence initial={false} mode='popLayout'>
                {table.getRowModel().rows.map((row) => (
                  <MotionTableRow
                    key={row.id}
                    data-state={row.getIsSelected() && 'selected'}
                    initial={{ opacity: 0, y: -20, height: 0 }}
                    animate={{ opacity: 1, y: 0, height: 'auto' }}
                    exit={{ opacity: 0, height: 0 }}
                    transition={{
                      type: 'spring',
                      stiffness: 500,
                      damping: 30,
                      mass: 1,
                      opacity: { duration: 0.2 },
                    }}
                    layout
                    className='group/row hover:bg-muted/50 data-[state=selected]:bg-muted'
                  >
                    {row.getVisibleCells().map((cell) => (
                      <TableCell
                        key={cell.id}
                        className={`${cell.column.columnDef.meta?.className ?? ''} border-b border-[var(--table-border)] py-3 group-last/row:border-0`}
                      >
                        {flexRender(cell.column.columnDef.cell, cell.getContext())}
                      </TableCell>
                    ))}
                  </MotionTableRow>
                ))}
              </AnimatePresence>
            ) : archives.data?.items.length ? null : (
              <TableRow className='!bg-[var(--table-background)]'>
                <TableCell colSpan={threadsColumns.length} className='h-24 !bg-[var(--table-background)] text-center'>
                  {t('common.noData')}
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>
      </div>
      <div className='text-muted-foreground mt-2 flex-shrink-0 text-xs'>
        {rule?.enabled ? t('threads.consumption.footer', { days: rule.windowDays }) : t('threads.consumption.footerNoDays')}
      </div>
      <div className='mt-2 flex-shrink-0'>
        <ServerSidePagination
          pageInfo={pageInfo}
          pageSize={pageSize}
          dataLength={data.length}
          totalCount={totalCount}
          selectedRows={table.getFilteredSelectedRowModel().rows.length}
          onNextPage={onNextPage}
          onPreviousPage={onPreviousPage}
          onPageSizeChange={onPageSizeChange}
        />
      </div>
    </div>
  );
}
