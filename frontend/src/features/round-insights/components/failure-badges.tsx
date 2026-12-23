// 职责: 展示上游和输出异常徽章；工具统计单独展示，取消不算异常。
// 关联文件:
//   frontend/src/features/round-insights/data/failures.ts
//   frontend/src/features/round-insights/components/segment-styles.ts
//   frontend/src/features/round-insights/components/rounds-table.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   推测必须始终有可见差异（虚线边框 + “推测”文字），不能只靠颜色深浅。
//   没有异常显示“无异常”，不是 0 个徽章；未知不画成失败。

import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { Badge } from '@/components/ui/badge';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import {
  failureClassLabelKey,
  failureLayerLabelKey,
  groupFailuresByLayer,
  type FailureCountInput,
  type FailureLayerGroup,
} from '../data/failures';
import { layerStyle } from './segment-styles';

function LayerBadge({ group, inferred }: { group: FailureLayerGroup; inferred: boolean }) {
  const { t } = useTranslation();
  const count = inferred ? group.inferred : group.certain;
  const layerLabel = t(failureLayerLabelKey(group.layer));
  const items = group.items.filter((item) => item.inferred === inferred);

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Badge
          variant='outline'
          className={cn('font-normal', layerStyle(group.layer).badge, inferred && 'border-dashed bg-transparent dark:bg-transparent')}
        >
          {t(inferred ? 'roundInsights.failure.badgeInferred' : 'roundInsights.failure.badgeCertain', { layer: layerLabel, count })}
        </Badge>
      </TooltipTrigger>
      <TooltipContent>
        <div className='space-y-0.5'>
          {items.map((item) => (
            <div key={`${item.class}-${item.inferred}`}>
              {t('roundInsights.failure.tipItem', {
                label: t(failureClassLabelKey(item.layer, item.class)),
                count: item.count,
                confidence: t(inferred ? 'roundInsights.failure.inferred' : 'roundInsights.failure.certain'),
              })}
            </div>
          ))}
        </div>
      </TooltipContent>
    </Tooltip>
  );
}

export function FailureBadges({ failures }: { failures: readonly FailureCountInput[] }) {
  const { t } = useTranslation();
  const groups = groupFailuresByLayer(failures.filter((f) => f.layer !== 'tool' && f.class !== 'canceled'));

  if (groups.length === 0) {
    return <span className='text-muted-foreground text-xs'>{t('roundInsights.table.noAnomaly')}</span>;
  }

  return (
    <div className='flex flex-wrap gap-1'>
      {groups.map((group) => (
        <span key={group.layer} className='contents'>
          {group.certain > 0 && <LayerBadge group={group} inferred={false} />}
          {group.inferred > 0 && <LayerBadge group={group} inferred />}
        </span>
      ))}
    </div>
  );
}
