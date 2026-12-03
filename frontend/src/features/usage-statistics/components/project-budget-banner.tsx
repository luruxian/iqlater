// 职责: 在用量统计页顶部展示本部门月预算横幅（普通、预警、超额、已暂停），只读。
// 关联文件:
//   frontend/src/features/projects/data/project-budgets.ts
//   frontend/src/features/projects/data/project-budget-display.ts
//   frontend/src/features/system/data/system.ts
//   frontend/src/locales/en/projects.json
//   frontend/src/locales/zh-CN/projects.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
// 注意事项:
//   非部门负责人 / 公司管理员时查询返回 null，此时不渲染横幅。
//   预算比例不可算（预算为空或 0）时百分比显示为“—”。

import { useTranslation } from 'react-i18next';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { useGeneralSettings } from '@/features/system/data/system';
import { useCurrentProjectBudget } from '@/features/projects/data/project-budgets';
import { bannerKind, budgetRatio } from '@/features/projects/data/project-budget-display';

export function ProjectBudgetBanner() {
  const { t, i18n } = useTranslation();
  const { data: budget } = useCurrentProjectBudget();
  const { data: generalSettings } = useGeneralSettings();

  if (!budget) return null;
  const kind = bannerKind({ suspended: budget.suspended, level: budget.level });
  if (kind === 'hidden') return null;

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

  const ratio = budgetRatio(budget.monthSpent, budget.monthlyBudget);
  const params = {
    budget: formatCurrency(budget.monthlyBudget ?? 0),
    spent: formatCurrency(budget.monthSpent),
    percent: ratio === null ? '—' : `${Math.round(ratio * 100)}%`,
    warn: budget.warnPercent,
  };

  const destructive = kind === 'danger' || kind === 'suspended';
  return (
    <Alert
      variant={destructive ? 'destructive' : 'default'}
      className={
        kind === 'warning'
          ? 'mb-4 flex-shrink-0 border-yellow-500/50 bg-yellow-50 text-yellow-900 dark:bg-yellow-950/30 dark:text-yellow-200'
          : 'mb-4 flex-shrink-0'
      }
    >
      <AlertDescription className={kind === 'warning' ? 'text-yellow-900 dark:text-yellow-200' : undefined}>
        {t(`projects.budget.banner.${kind}`, params)}
        {kind !== 'suspended' && budget.monthUnpricedCount > 0
          ? ` · ${t('projects.budget.unpriced', { count: budget.monthUnpricedCount })}`
          : ''}
      </AlertDescription>
    </Alert>
  );
}
