// 职责: 轮次诊断各组件共用的配色常量：时长分段颜色、异常分层颜色和“推测”斜纹填充。
// 关联文件:
//   frontend/src/features/round-insights/components/duration-bar.tsx
//   frontend/src/features/round-insights/components/failure-badges.tsx
//   frontend/src/features/round-insights/components/call-timeline.tsx
//   frontend/src/features/round-insights/components/anomaly-card.tsx
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
// 注意事项:
//   颜色约定：首字等待=蓝，生成=靛，调用间隔=琥珀，失败重试=红；异常层 上游=红，输出=蓝，工具=琥珀。
//   推测必须有颜色之外的可见差异（虚线边框、斜纹），不能只靠深浅。

export const SEGMENT_COLORS = {
  firstToken: 'bg-sky-400',
  generation: 'bg-indigo-600',
  gap: 'bg-amber-500',
  failed: 'bg-red-500',
} as const;

// 斜纹填充，颜色取自元素的 text 颜色（currentColor），实心条用 bg-current。
export const STRIPED_BACKGROUND = 'repeating-linear-gradient(45deg, currentColor 0 4px, transparent 4px 8px)';

export interface LayerStyle {
  badge: string;
  // 条形图使用 text-* 颜色，配合 bg-current / STRIPED_BACKGROUND。
  bar: string;
}

const LAYER_STYLES: Record<string, LayerStyle> = {
  upstream: {
    badge: 'border-red-300 bg-red-50 text-red-700 dark:border-red-800 dark:bg-red-950/50 dark:text-red-300',
    bar: 'text-red-500',
  },
  output: {
    badge: 'border-blue-300 bg-blue-50 text-blue-700 dark:border-blue-800 dark:bg-blue-950/50 dark:text-blue-300',
    bar: 'text-blue-500',
  },
  tool: {
    badge: 'border-amber-300 bg-amber-50 text-amber-700 dark:border-amber-800 dark:bg-amber-950/50 dark:text-amber-300',
    bar: 'text-amber-500',
  },
};

const FALLBACK_LAYER_STYLE: LayerStyle = {
  badge: 'border-border bg-muted text-muted-foreground',
  bar: 'text-muted-foreground',
};

export function layerStyle(layer: string): LayerStyle {
  return LAYER_STYLES[layer] ?? FALLBACK_LAYER_STYLE;
}
