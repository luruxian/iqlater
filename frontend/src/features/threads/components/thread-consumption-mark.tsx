// 职责: 会话列表里单个维度（费用或 token）的高消耗标记：超标时给数值加背景色，悬停显示该维度的本部门阈值。
// 关联文件:
//   frontend/src/features/threads/data/consumption.ts
//   frontend/src/features/threads/data/schema.ts
//   frontend/src/features/threads/components/threads-columns.tsx
//   frontend/src/features/threads/components/use-format-money.ts
//   frontend/src/locales/en/threads.json
//   frontend/src/locales/zh-CN/threads.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   该维度未超标时原样渲染数值，不加任何标记。
//   规则查询未返回或 enabled=false 时只加背景色，不显示阈值信息，也不阻塞列表。

import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { effectiveThreshold, exceededDimensions } from '../data/consumption';
import type { Thread, ThreadConsumptionRule } from '../data/schema';
import { useFormatMoney } from './use-format-money';

interface ThreadConsumptionMarkProps {
  thread: Pick<Thread, 'highConsumption'>;
  dimension: 'cost' | 'tokens';
  rule?: ThreadConsumptionRule;
  children: ReactNode;
}

export function ThreadConsumptionMark({ thread, dimension, rule, children }: ThreadConsumptionMarkProps) {
  const { t } = useTranslation();
  const formatMoney = useFormatMoney();

  if (!exceededDimensions(thread.highConsumption).includes(dimension)) return <span>{children}</span>;

  const marked = <span className='bg-destructive/15 text-destructive rounded px-1.5 py-0.5 font-medium'>{children}</span>;
  const activeRule = rule?.enabled ? rule : undefined;
  if (!activeRule) return marked;

  const threshold =
    dimension === 'cost'
      ? formatMoney(effectiveThreshold(activeRule.costPerTurnThreshold, activeRule.minCostPerTurn))
      : Math.round(effectiveThreshold(activeRule.tokensPerTurnThreshold, activeRule.minTokensPerTurn)).toLocaleString();

  return (
    <Tooltip>
      <TooltipTrigger asChild>{marked}</TooltipTrigger>
      <TooltipContent className='space-y-1 text-xs'>
        {activeRule.thresholdsReady ? (
          <>
            <div>
              {t(dimension === 'cost' ? 'threads.consumption.tooltip.costThreshold' : 'threads.consumption.tooltip.tokensThreshold', {
                value: threshold,
              })}
            </div>
            {activeRule.insufficientSample && <div>{t('threads.consumption.insufficientSample')}</div>}
          </>
        ) : (
          <div>{t('threads.consumption.thresholdsPending')}</div>
        )}
      </TooltipContent>
    </Tooltip>
  );
}
