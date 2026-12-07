// 职责: 预算用量比例的进度条 + 百分比展示，超额时填满并改用 destructive 色。
// 关联文件:
//   frontend/src/features/usage-statistics/index.tsx
//   frontend/src/features/projects/components/projects-columns.tsx
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
// 注意事项:
//   比例可能超过 100%，进度条封顶 100，只在文字里体现真实比例。
//   ratio 为 null（预算为 0 且已有花费）时不显示百分比，aria-label 由调用方传入兜底文案。

import type { ReactNode } from 'react';
import { Progress } from '@/components/ui/progress';

interface BudgetRatioBarProps {
  ratio: number | null;
  over: boolean;
  fallbackLabel: string;
  children?: ReactNode;
}

export function BudgetRatioBar({ ratio, over, fallbackLabel, children }: BudgetRatioBarProps) {
  const percent = ratio === null ? null : `${Math.round(ratio * 100)}%`;
  const barValue = over ? 100 : Math.min(100, (ratio ?? 0) * 100);
  return (
    <div className='flex items-center justify-end gap-2'>
      <Progress
        value={barValue}
        aria-label={percent ?? fallbackLabel}
        className={over ? 'bg-destructive/20 w-24 [&_[data-slot=progress-indicator]]:bg-destructive' : 'w-24'}
      />
      {percent && <span className={over ? 'text-destructive w-12 text-right' : 'w-12 text-right'}>{percent}</span>}
      {children}
    </div>
  );
}
