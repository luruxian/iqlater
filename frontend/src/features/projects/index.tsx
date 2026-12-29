'use client';

import React, { useCallback, useState, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { useDebounce } from '@/hooks/use-debounce';
import { usePaginationSearch } from '@/hooks/use-pagination-search';
import { usePermissions } from '@/hooks/usePermissions';
import { Main } from '@/components/layout/main';
import { PageHeader } from '@/components/layout/page-header';
import { CompanyMonthCosts } from './components/company-month-costs';
import { ProjectsDialogs } from './components/projects-action-dialog';
import { createColumns } from './components/projects-columns';
import { ProjectsPrimaryButtons } from './components/projects-primary-buttons';
import { ProjectsTable } from './components/projects-table';
import ProjectsProvider from './context/projects-context';
import { useAuthStore } from '@/stores/authStore';
import { useForeignCompanyId } from '@/stores/companyStore';
import { useGeneralSettings } from '@/features/system/data/system';
import { useProjectBudgets } from './data/project-budgets';
import { useProjects } from './data/projects';

function ProjectsContent() {
  const { t, i18n } = useTranslation();
  const isOwner = useAuthStore((state) => !!state.auth.user?.isOwner);
  const foreignCompanyId = useForeignCompanyId();
  const { data: generalSettings } = useGeneralSettings();
  const { projectPermissions } = usePermissions();
  const { pageSize, setCursors, setPageSize, resetCursor, paginationArgs } = usePaginationSearch({
    defaultPageSize: 20,
    pageSizeStorageKey: 'projects-table-page-size',
  });

  // Filter states - combined search for name or slug
  const [searchFilter, setSearchFilter] = useState<string>('');

  const debouncedSearchFilter = useDebounce(searchFilter, 300);

  // Memoize columns to prevent infinite re-renders
  const currencyCode = generalSettings?.currencyCode || 'USD';
  const locale = i18n.language.startsWith('zh') ? 'zh-CN' : 'en-US';
  const formatCurrency = useCallback(
    (val: number) =>
      t('currencies.format', {
        val,
        currency: currencyCode,
        locale,
        minimumFractionDigits: 2,
        maximumFractionDigits: 2,
      }),
    [t, currencyCode, locale]
  );
  const budgetOptions = useMemo(() => (isOwner ? { formatCurrency } : undefined), [isOwner, formatCurrency]);
  const columns = useMemo(
    () => createColumns(t, projectPermissions.canWrite, budgetOptions),
    [t, projectPermissions.canWrite, budgetOptions]
  );
  const { data: budgets } = useProjectBudgets({ enabled: isOwner });

  // Build where clause for API filtering with OR logic
  const whereClause = (() => {
    if (!debouncedSearchFilter) {
      return undefined;
    }

    // Use OR logic to search in both name and slug fields
    return {
      or: [{ nameContainsFold: debouncedSearchFilter }],
    };
  })();

  const {
    data,
    isLoading,
    error: _error,
  } = useProjects({
    ...paginationArgs,
    where: whereClause,
  });

  const rows = useMemo(() => {
    const nodes = data?.edges?.map((edge) => edge.node) || [];
    if (!isOwner || !budgets) return nodes;
    const byId = new Map(budgets.map((b) => [b.projectID, b]));
    return nodes.map((node) => ({ ...node, budget: byId.get(node.id) }));
  }, [data, budgets, isOwner]);

  // Reset cursor when filters change
  React.useEffect(() => {
    resetCursor();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [debouncedSearchFilter]);

  const handleNextPage = () => {
    if (data?.pageInfo?.hasNextPage && data?.pageInfo?.endCursor) {
      setCursors(data.pageInfo.startCursor ?? undefined, data.pageInfo.endCursor ?? undefined, 'after');
    }
  };

  const handlePreviousPage = () => {
    if (data?.pageInfo?.hasPreviousPage) {
      setCursors(data.pageInfo.startCursor ?? undefined, data.pageInfo.endCursor ?? undefined, 'before');
    }
  };

  const handlePageSizeChange = (newPageSize: number) => {
    setPageSize(newPageSize);
  };

  return (
    <div className='flex flex-1 flex-col overflow-hidden'>
      <ProjectsTable
        columns={columns}
        data={rows}
        loading={isLoading}
        pageInfo={data?.pageInfo}
        pageSize={pageSize}
        totalCount={data?.totalCount}
        onNextPage={handleNextPage}
        onPreviousPage={handlePreviousPage}
        onPageSizeChange={handlePageSizeChange}
        searchFilter={searchFilter}
        onSearchFilterChange={setSearchFilter}
      />
      <CompanyMonthCosts enabled={isOwner || !!foreignCompanyId} formatCurrency={formatCurrency} />
    </div>
  );
}

export default function ProjectsPage() {
  const { t } = useTranslation();

  return (
    <ProjectsProvider>
      <PageHeader title={t('projects.title')} description={t('projects.description')} actions={<ProjectsPrimaryButtons />} />

      <Main fixed>
        <ProjectsContent />
      </Main>
      <ProjectsDialogs />
    </ProjectsProvider>
  );
}
