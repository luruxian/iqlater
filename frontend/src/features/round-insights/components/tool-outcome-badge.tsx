// 职责: 展示工具调用结果徽章：成功、运行中、未知，以及确定/推测两种失败。
// 关联文件:
//   frontend/src/features/round-insights/data/failures.ts
//   frontend/src/features/round-insights/components/call-timeline.tsx
//   frontend/src/features/round-insights/components/call-detail-panel.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   确定的失败是实心琥珀色，推测的失败是虚线描边加“推测”文字；unknown 只是灰色“未知”，不算失败。

import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Badge } from '@/components/ui/badge';
import type { ToolOutcomeTone } from '../data/failures';

const TONE_STYLES: Record<ToolOutcomeTone, string> = {
  success: 'border-emerald-300 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/50 dark:text-emerald-300',
  'failure-certain': 'border-amber-400 bg-amber-100 text-amber-800 dark:border-amber-700 dark:bg-amber-900/50 dark:text-amber-200',
  'failure-inferred': 'border-dashed border-amber-400 bg-transparent text-amber-700 dark:border-amber-600 dark:text-amber-300',
  running: 'border-sky-300 bg-sky-50 text-sky-700 dark:border-sky-800 dark:bg-sky-950/50 dark:text-sky-300',
  unknown: 'border-dashed bg-transparent text-muted-foreground',
};

const TONE_LABEL_KEYS: Record<ToolOutcomeTone, string> = {
  success: 'roundInsights.tools.outcome.success',
  'failure-certain': 'roundInsights.tools.failureCertain',
  'failure-inferred': 'roundInsights.tools.failureInferred',
  running: 'roundInsights.tools.outcome.running',
  unknown: 'roundInsights.tools.outcome.unknown',
};

export function ToolOutcomeBadge({ tone, count, className }: { tone: ToolOutcomeTone; count?: number; className?: string }) {
  const { t } = useTranslation();

  return (
    <Badge variant='outline' className={cn('font-normal', TONE_STYLES[tone], className)}>
      {t(TONE_LABEL_KEYS[tone])}
      {count != null && count > 1 ? ` ×${count}` : ''}
    </Badge>
  );
}
