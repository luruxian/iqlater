// 职责: 按系统币种和当前语言格式化费用，未知费用显示 '-'。
// 关联文件:
//   frontend/src/features/system/data/system.ts
//   frontend/src/features/round-insights/components/round-detail-page.tsx
//   frontend/src/features/round-insights/components/call-detail-panel.tsx
//   frontend/src/locales/en/currencies.json
// 遵循的 Rules:
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   cost 为 null 表示该调用没有计费记录，不能显示成 0。

import { useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import { useGeneralSettings } from '@/features/system/data/system';

export function useFormatCost() {
  const { t, i18n } = useTranslation();
  const { data: settings } = useGeneralSettings();
  const currency = settings?.currencyCode ?? 'USD';
  const locale = i18n.language === 'zh' ? 'zh-CN' : 'en-US';

  return useCallback(
    (value: number | null | undefined) =>
      value == null ? '-' : t('currencies.format', { val: value, currency, locale, minimumFractionDigits: 6 }),
    [t, currency, locale]
  );
}
