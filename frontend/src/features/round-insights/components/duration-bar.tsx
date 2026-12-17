// 职责: 绘制轮次时长堆叠条（首字等待、生成、调用间隔、失败重试）及其图例。
// 关联文件:
//   frontend/src/features/round-insights/data/bars.ts
//   frontend/src/features/round-insights/data/format.ts
//   frontend/src/features/round-insights/components/segment-styles.ts
//   frontend/src/features/round-insights/components/rounds-table.tsx
//   frontend/src/locales/en/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   各段相对该行自己的 durationMs，段宽已在 computeRoundBar 中限制为非负且总和不超过 100%。
//   颜色约定见 segment-styles.ts：首字等待=蓝，生成=靛，调用间隔=琥珀，失败重试=红。

import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { computeRoundBar, type RoundBarInput } from '../data/bars';
import { formatDurationMs } from '../data/format';
import { SEGMENT_COLORS } from './segment-styles';

export function DurationBar({ className, ...input }: RoundBarInput & { className?: string }) {
  const { t } = useTranslation();
  const bar = computeRoundBar(input);
  const generationMs = Math.max((input.modelMs ?? 0) - (input.firstTokenMs ?? 0) - (input.failedMs ?? 0), 0);

  const segments = [
    { key: 'firstToken', pct: bar.firstTokenPct, color: SEGMENT_COLORS.firstToken },
    { key: 'generation', pct: bar.generationPct, color: SEGMENT_COLORS.generation },
    { key: 'gap', pct: bar.gapPct, color: SEGMENT_COLORS.gap },
    { key: 'failed', pct: bar.failedPct, color: SEGMENT_COLORS.failed },
  ];

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <div className={cn('bg-muted flex h-2.5 w-full min-w-32 overflow-hidden rounded-full', className)}>
          {segments.map((segment) =>
            segment.pct > 0 ? <div key={segment.key} className={segment.color} style={{ width: `${segment.pct}%` }} /> : null
          )}
        </div>
      </TooltipTrigger>
      <TooltipContent>
        <div className='space-y-0.5'>
          <div>
            {t('roundInsights.table.durationTip', {
              firstToken: formatDurationMs(input.firstTokenMs),
              generation: formatDurationMs(generationMs),
              failed: formatDurationMs(input.failedMs),
              gap: formatDurationMs(input.gapMs),
            })}
          </div>
          {bar.compressed && <div>{t('roundInsights.table.durationTipCompressed')}</div>}
        </div>
      </TooltipContent>
    </Tooltip>
  );
}

export function SegmentLegend({ className }: { className?: string }) {
  const { t } = useTranslation();
  const items = [
    { key: 'firstToken', label: t('roundInsights.legend.firstToken'), color: SEGMENT_COLORS.firstToken },
    { key: 'generation', label: t('roundInsights.legend.generation'), color: SEGMENT_COLORS.generation },
    { key: 'gap', label: t('roundInsights.legend.gap'), color: SEGMENT_COLORS.gap },
    { key: 'failed', label: t('roundInsights.legend.failed'), color: SEGMENT_COLORS.failed },
  ];

  return (
    <div className={cn('text-muted-foreground flex flex-wrap items-center gap-x-4 gap-y-1 text-xs', className)}>
      {items.map((item) => (
        <span key={item.key} className='inline-flex items-center gap-1.5'>
          <span className={cn('size-2.5 rounded-sm', item.color)} />
          {item.label}
        </span>
      ))}
    </div>
  );
}
