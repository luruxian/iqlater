'use client';

import { format } from 'date-fns';
import { ColumnDef, Row, Table } from '@tanstack/react-table';
import { useTranslation } from 'react-i18next';
import { BudgetRatioBar } from '@/components/budget-ratio-bar';
import { Badge } from '@/components/ui/badge';
import { Checkbox } from '@/components/ui/checkbox';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { budgetRatio } from '../data/project-budget-display';
import { ProjectRow as Project } from '../data/schema';
import { ProjectBudgetCell } from './project-budget-cell';
import { DataTableRowActions } from './data-table-row-actions';

export const createColumns = (t: ReturnType<typeof useTranslation>['t'], canWrite: boolean = false,
  budgetOptions?: { formatCurrency: (val: number) => string }): ColumnDef<Project>[] => {
  const columns: ColumnDef<Project>[] = [
    {
      id: 'search',
      header: () => null,
      cell: () => null,
      enableSorting: false,
      enableHiding: false,
      enableColumnFilter: true,
      enableGlobalFilter: false,
      getUniqueValues: () => [],
    },
  ];

  // Only show select column if user has write permissions
  if (canWrite) {
    columns.push({
      id: 'select',
      header: ({ table }: { table: Table<Project> }) => (
        <Checkbox
          checked={table.getIsAllPageRowsSelected() || (table.getIsSomePageRowsSelected() && 'indeterminate')}
          onCheckedChange={(value) => table.toggleAllPageRowsSelected(!!value)}
          aria-label={t('common.columns.selectAll')}
          className='translate-y-[2px]'
        />
      ),
      cell: ({ row }: { row: Row<Project> }) => (
        <Checkbox
          checked={row.getIsSelected()}
          onCheckedChange={(value) => row.toggleSelected(!!value)}
          aria-label={t('common.columns.selectRow')}
          className='translate-y-[2px]'
        />
      ),
      enableSorting: false,
      enableHiding: false,
    });
  }

  // Add other columns
  columns.push(
    {
      accessorKey: 'name',
      header: t('common.columns.name'),
      cell: ({ row }) => {
        const name = row.getValue('name') as string;
        return <div className='font-medium'>{name}</div>;
      },
    },
    {
      accessorKey: 'description',
      header: t('common.columns.description'),
      cell: ({ row }) => {
        const description = row.getValue('description') as string;
        return <div className='text-muted-foreground max-w-[300px] truncate'>{description || '-'}</div>;
      },
    },
    {
      accessorKey: 'status',
      header: t('common.columns.status'),
      cell: ({ row }) => {
        const status = row.getValue('status') as string;
        const budget = row.original.budget;
        return (
          <div className='flex flex-wrap items-center gap-1'>
            <Badge variant={status === 'active' ? 'default' : 'secondary'}>{t(`projects.status.${status}`)}</Badge>
            {budget?.suspended && <Badge variant='destructive'>{t('projects.budget.suspended')}</Badge>}
            {budget && budget.level === 'warning' && (
              <Badge variant='outline' className='border-yellow-500 text-yellow-600'>
                {t('projects.budget.level.warning')}
              </Badge>
            )}
            {budget && budget.level === 'exceeded' && (
              <Badge variant='destructive'>{t('projects.budget.level.exceeded')}</Badge>
            )}
          </div>
        );
      },
    },
    ...(budgetOptions ? createBudgetColumns(t, budgetOptions) : []),
    {
          accessorKey: 'createdAt',
          header: t('common.columns.createdAt'),
          cell: ({ row }) => {
            const date = row.getValue('createdAt') as Date;
            return <div className='text-muted-foreground'>{format(date, 'yyyy-MM-dd HH:mm')}</div>;
          },
        },
        {
          accessorKey: 'updatedAt',
          header: t('common.columns.updatedAt'),
          cell: ({ row }) => {
            const date = row.getValue('updatedAt') as Date;
            return <div className='text-muted-foreground'>{format(date, 'yyyy-MM-dd HH:mm')}</div>;
          },
        },
        {
          id: 'actions',
          header: t('common.columns.actions'),
          cell: ({ row }) => <DataTableRowActions row={row} />,
        }
  );

  return columns;
};

// px-4 gives the header the same right edge as the cells.
const AMOUNT_CLASS = 'px-4 text-right tabular-nums';

function createBudgetColumns(
  t: ReturnType<typeof useTranslation>['t'],
  { formatCurrency }: { formatCurrency: (val: number) => string }
): ColumnDef<Project>[] {
  return [
    {
      id: 'budget',
      header: t('projects.budget.budget'),
      meta: { className: AMOUNT_CLASS },
      cell: ({ row }) => {
        const budget = row.original.budget;
        return budget ? <ProjectBudgetCell budget={budget} formatCurrency={formatCurrency} /> : null;
      },
    },
    {
      id: 'monthSpent',
      header: () => (
        <Tooltip>
          <TooltipTrigger asChild>
            <span className='cursor-help underline decoration-dotted underline-offset-4'>{t('projects.budget.monthSpent')}</span>
          </TooltipTrigger>
          <TooltipContent className='max-w-64 text-left normal-case tracking-normal'>{t('projects.budget.monthSpentHint')}</TooltipContent>
        </Tooltip>
      ),
      meta: { className: AMOUNT_CLASS },
      cell: ({ row }) => {
        const budget = row.original.budget;
        if (!budget) return null;
        return (
          <div>
            <div>{formatCurrency(budget.monthSpent)}</div>
            {budget.monthUnpricedCount > 0 && (
              <div className='text-muted-foreground text-xs'>
                {t('projects.budget.unpriced', { count: budget.monthUnpricedCount })}
              </div>
            )}
          </div>
        );
      },
    },
    {
      id: 'budgetRatio',
      header: t('projects.budget.ratio'),
      cell: ({ row }) => {
        const budget = row.original.budget;
        if (!budget) return null;
        if (budget.monthlyBudget === null) {
          return <span className='text-muted-foreground'>{t('projects.budget.unset')}</span>;
        }
        return (
          <BudgetRatioBar
            ratio={budgetRatio(budget.monthSpent, budget.monthlyBudget)}
            over={budget.level === 'exceeded'}
            fallbackLabel={t('projects.budget.level.exceeded')}
          />
        );
      },
    },
  ];
}
