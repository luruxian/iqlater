// 职责: 按系统币种与当前语言格式化金额，供会话消耗的列表、标记和详情页共用。
// 关联文件:
//   frontend/src/features/system/data/system.ts
//   frontend/src/locales/en/currencies.json
//   frontend/src/locales/zh-CN/currencies.json
// 遵循的 Rules:
//   .agents/rules/frontend-i18n.md

import { useCallback } from 'react';
import { useTranslation } from 'react-i18next';
import { useGeneralSettings } from '@/features/system/data/system';

export function useFormatMoney() {
  const { t, i18n } = useTranslation();
  const { data: settings } = useGeneralSettings();
  const currency = settings?.currencyCode ?? 'USD';
  const locale = i18n.language === 'zh' ? 'zh-CN' : 'en-US';

  return useCallback(
    (value: number) => t('currencies.format', { val: value, currency, locale, minimumFractionDigits: 4 }),
    [t, currency, locale]
  );
}
