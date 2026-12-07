// 职责: 当前用户本月在本部门超出个人预算时，在 API Key 页顶部提示个人 Key 与在线调试已暂停调用。
// 关联文件:
//   frontend/src/features/usage-statistics/data/member-budgets.ts
//   frontend/src/features/system/data/system.ts
//   frontend/src/features/apikeys/index.tsx
//   frontend/src/locales/en/apikeys.json
//   frontend/src/locales/zh-CN/apikeys.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   未设个人预算时查询返回 null，不渲染；部门负责人设了预算同样会被拦截；只有超额（等于预算不算）才显示。

import { useTranslation } from 'react-i18next';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { useGeneralSettings } from '@/features/system/data/system';
import { useMyMemberBudget } from '@/features/usage-statistics/data/member-budgets';

export function MyBudgetBanner() {
  const { t, i18n } = useTranslation();
  const { data: budget } = useMyMemberBudget();
  const { data: generalSettings } = useGeneralSettings();

  if (!budget?.overBudget) return null;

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

  return (
    <Alert variant='destructive' className='mb-4 flex-shrink-0'>
      <AlertDescription>
        {t('apikeys.myBudget.over', {
          spent: formatCurrency(budget.monthSpent),
          budget: formatCurrency(budget.monthlyBudget),
        })}
      </AlertDescription>
    </Alert>
  );
}
