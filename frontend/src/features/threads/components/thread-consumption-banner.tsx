// 职责: 会话详情页的高消耗标记条，写明超标维度、本会话每轮数值、本部门阈值和采用的规则。
// 关联文件:
//   frontend/src/features/threads/data/consumption.ts
//   frontend/src/features/threads/data/schema.ts
//   frontend/src/features/threads/components/use-format-money.ts
//   frontend/src/locales/en/threads.json
//   frontend/src/locales/zh-CN/threads.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   规则查询未返回时不显示阈值与规则行，也不猜窗口天数。

import { AlertTriangle } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { exceededDimensions } from '../data/consumption';
import type { Thread, ThreadConsumptionRule } from '../data/schema';
import { useFormatMoney } from './use-format-money';

interface ThreadConsumptionBannerProps {
  thread: Pick<Thread, 'highConsumption' | 'costPerTurn' | 'tokensPerTurn'>;
  rule?: ThreadConsumptionRule;
}

export function ThreadConsumptionBanner({ thread, rule }: ThreadConsumptionBannerProps) {
  const { t } = useTranslation();
  const formatMoney = useFormatMoney();

  const dimensions = exceededDimensions(thread.highConsumption);
  if (dimensions.length === 0) return null;

  const formatTokens = (value: number) => Math.round(value).toLocaleString();
  const sessionValues = { cost: formatMoney(thread.costPerTurn), tokens: formatTokens(thread.tokensPerTurn) };
  const activeRule = rule?.enabled ? rule : undefined;

  return (
    <div className='border-b px-4 py-3 sm:px-6'>
      <Alert variant='destructive'>
        <AlertTriangle />
        <AlertTitle>{t('threads.consumption.banner.title')}</AlertTitle>
        <AlertDescription className='space-y-0.5'>
          <p>
            {t('threads.consumption.banner.exceeded', {
              dimensions: dimensions.map((dimension) => t(`threads.consumption.banner.dimension.${dimension}`)).join(' / '),
            })}
          </p>
          <p>
            {rule
              ? t('threads.consumption.banner.session', { days: rule.windowDays, ...sessionValues })
              : t('threads.consumption.banner.sessionNoDays', sessionValues)}
          </p>
          {activeRule &&
            (activeRule.thresholdsReady ? (
              <>
                {activeRule.costPerTurnThreshold != null && activeRule.tokensPerTurnThreshold != null && (
                  <p>
                    {t('threads.consumption.banner.threshold', {
                      cost: formatMoney(activeRule.costPerTurnThreshold),
                      tokens: formatTokens(activeRule.tokensPerTurnThreshold),
                    })}
                  </p>
                )}
                <p>
                  {activeRule.insufficientSample
                    ? t('threads.consumption.banner.ruleMinOnly')
                    : t('threads.consumption.banner.ruleTop', { percent: activeRule.topPercent })}
                </p>
              </>
            ) : (
              <p>{t('threads.consumption.thresholdsPending')}</p>
            ))}
        </AlertDescription>
      </Alert>
    </div>
  );
}
