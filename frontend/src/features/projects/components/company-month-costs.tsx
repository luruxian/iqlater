// 职责: 在部门列表下方用表格显示公司本月费用的构成与合计（只读）。
// 关联文件:
//   frontend/src/features/projects/data/company-month-costs.ts
//   frontend/src/features/projects/data/company-month-costs-rows.ts
//   frontend/src/features/projects/index.tsx
//   frontend/src/locales/en/projects.json
//   frontend/src/locales/zh-CN/projects.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   加载中或查询失败时不显示，不能影响上方的部门列表。
import { useId } from 'react';
import { useTranslation } from 'react-i18next';
import { Table, TableBody, TableCell, TableFooter, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useCompanyMonthCosts } from '../data/company-month-costs';
import { costRows, type CompanyMonthCosts as CostsData, type CostRow } from '../data/company-month-costs-rows';

type FormatCurrency = (val: number) => string;

export function CompanyMonthCosts({ enabled, formatCurrency }: { enabled: boolean; formatCurrency: FormatCurrency }) {
  const { data } = useCompanyMonthCosts({ enabled });
  if (!enabled || !data) return null;
  return <CompanyMonthCostsTable data={data} formatCurrency={formatCurrency} />;
}

export function CompanyMonthCostsTable({ data, formatCurrency }: { data: CostsData; formatCurrency: FormatCurrency }) {
  const { t } = useTranslation();
  const titleId = useId();
  const rows = costRows(data);
  // Same look as the department list above (projects-table.tsx).
  const headClass = 'text-muted-foreground border-0 px-4 text-xs font-semibold tracking-wider uppercase';
  const renderRow = (row: CostRow, i: number) => {
    const cellClass = row.total ? 'border-t border-[var(--table-border)] px-4 py-3 font-semibold' : 'border-0 px-4 py-3';
    return (
      <TableRow
        key={`${row.labelKey}:${i}`}
        className='table-row-hover border-0 !bg-[var(--table-background)] transition-all duration-200 ease-in-out'
        data-cost-total={row.total || undefined}
      >
        <TableCell className={row.total ? cellClass : `${cellClass} font-medium`}>{t(row.labelKey)}</TableCell>
        <TableCell className={`${cellClass} text-right tabular-nums`}>{formatCurrency(row.cost)}</TableCell>
        <TableCell className={`${cellClass} tabular-nums`}>{row.unpricedCount}</TableCell>
      </TableRow>
    );
  };
  return (
    <section className='mt-4 w-full max-w-2xl flex-shrink-0' data-testid='company-month-costs'>
      <h3 id={titleId} className='px-2 text-sm font-semibold'>
        {t('projects.costs.title')}
      </h3>
      <p className='text-muted-foreground mt-1 px-2 text-xs'>{t('projects.budget.monthSpentHint')}</p>
      {/* The height limit keeps the department list above usable on short screens. */}
      <div className='shadow-soft mt-2 max-h-[40vh] overflow-auto rounded-2xl border border-[var(--table-border)]'>
        <Table aria-labelledby={titleId} className='table-fixed border-separate border-spacing-0 bg-[var(--table-background)]'>
          <TableHeader className='sticky top-0 z-10 bg-[var(--table-header)] shadow-sm'>
            <TableRow className='border-0'>
              <TableHead className={headClass}>{t('projects.costs.columns.item')}</TableHead>
              <TableHead className={`${headClass} text-right`}>{t('projects.costs.columns.amount')}</TableHead>
              <TableHead className={headClass}>{t('projects.costs.columns.unpriced')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>{rows.filter((row) => !row.total).map(renderRow)}</TableBody>
          <TableFooter className='border-0 bg-transparent'>{rows.filter((row) => row.total).map(renderRow)}</TableFooter>
        </Table>
      </div>
    </section>
  );
}
