// 职责: 会话列表里的高消耗标记，悬停显示本会话每轮消耗和本部门阈值。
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
//   规则查询未返回或 enabled=false 时只显示标记本身，不显示阈值信息，也不阻塞列表。

import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { effectiveThreshold, exceededDimensions } from '../data/consumption';
import type { Thread, ThreadConsumptionRule } from '../data/schema';
import { useFormatMoney } from './use-format-money';

interface ThreadConsumptionBadgeProps {
  thread: Pick<Thread, 'highConsumption' | 'costPerTurn' | 'tokensPerTurn'>;
  rule?: ThreadConsumptionRule;
}

export function ThreadConsumptionBadge({ thread, rule }: ThreadConsumptionBadgeProps) {
  const { t } = useTranslation();
  const formatMoney = useFormatMoney();

  const dimensions = exceededDimensions(thread.highConsumption);
  if (dimensions.length === 0) return null;

  const label = t(`threads.consumption.badge.${thread.highConsumption}`);
  const activeRule = rule?.enabled ? rule : undefined;

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Badge variant='destructive' className='text-xs whitespace-nowrap'>
          {label}
        </Badge>
      </TooltipTrigger>
      <TooltipContent className='space-y-1 text-xs'>
        <div>{t('threads.consumption.tooltip.costPerTurn', { value: formatMoney(thread.costPerTurn) })}</div>
        <div>{t('threads.consumption.tooltip.tokensPerTurn', { value: Math.round(thread.tokensPerTurn).toLocaleString() })}</div>
        {activeRule &&
          (activeRule.thresholdsReady ? (
            <>
              <div>
                {t('threads.consumption.tooltip.costThreshold', {
                  value: formatMoney(effectiveThreshold(activeRule.costPerTurnThreshold, activeRule.minCostPerTurn)),
                })}
              </div>
              <div>
                {t('threads.consumption.tooltip.tokensThreshold', {
                  value: Math.round(effectiveThreshold(activeRule.tokensPerTurnThreshold, activeRule.minTokensPerTurn)).toLocaleString(),
                })}
              </div>
              {activeRule.insufficientSample && <div>{t('threads.consumption.insufficientSample')}</div>}
            </>
          ) : (
            <div>{t('threads.consumption.thresholdsPending')}</div>
          ))}
      </TooltipContent>
    </Tooltip>
  );
}
