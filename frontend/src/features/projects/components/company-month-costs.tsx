// 职责: 在部门列表下方显示公司本月费用的构成与合计（只读）。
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
import { useTranslation } from 'react-i18next';
import { useCompanyMonthCosts } from '../data/company-month-costs';
import { costRows } from '../data/company-month-costs-rows';

export function CompanyMonthCosts({ enabled, formatCurrency }: { enabled: boolean; formatCurrency: (val: number) => string }) {
  const { t } = useTranslation();
  const { data } = useCompanyMonthCosts({ enabled });
  if (!enabled || !data) return null;
  return (
    <section
      className='mt-4 flex-shrink-0 rounded-2xl border border-[var(--table-border)] bg-[var(--table-background)] px-4 py-3'
      data-testid='company-month-costs'
    >
      <h3 className='text-sm font-semibold'>{t('projects.costs.title')}</h3>
      <dl className='mt-2 flex flex-wrap gap-x-8 gap-y-2'>
        {costRows(data).map((row, i) => (
          <div key={`${row.labelKey}:${i}`} data-cost-total={row.total || undefined}>
            <dt className='text-muted-foreground text-xs'>{t(row.labelKey)}</dt>
            <dd className={row.total ? 'font-semibold tabular-nums' : 'tabular-nums'}>{formatCurrency(row.cost)}</dd>
            {row.unpricedCount > 0 && (
              <dd className='text-muted-foreground text-xs'>{t('projects.budget.unpriced', { count: row.unpricedCount })}</dd>
            )}
          </div>
        ))}
      </dl>
    </section>
  );
}
