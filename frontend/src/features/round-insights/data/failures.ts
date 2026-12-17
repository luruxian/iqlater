// 职责: 把异常计数按层（上游/输出/工具）分组并区分“确定”与“推测”，给出 i18n 标签键和工具结果的展示分类。
// 关联文件:
//   frontend/src/features/round-insights/data/failures.test.mjs
//   frontend/src/features/round-insights/components/failure-badges.tsx
//   frontend/src/features/round-insights/components/anomaly-card.tsx
//   frontend/src/locales/en/roundInsights.json
//   frontend/src/locales/zh-CN/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   纯函数且不得 import 任何模块，测试直接转译并执行本文件。
//   confidence 只有恰好等于 'certain' 才算确定；其他值（含 'inferred' 和未知值）一律按“推测”展示，避免把没把握的判断画成确定。
//   count<=0 或非有限数的条目直接丢弃，未知不会被计成失败。

export const FAILURE_LAYERS = ['upstream', 'output', 'tool'] as const;
export type FailureLayer = (typeof FAILURE_LAYERS)[number];

export interface FailureCountInput {
  layer: string;
  class: string;
  confidence: string;
  count: number;
}

export interface FailureItem {
  layer: string;
  class: string;
  inferred: boolean;
  count: number;
}

export interface FailureLayerGroup {
  layer: string;
  certain: number;
  inferred: number;
  total: number;
  // 按 count 从大到小排序，同层同类同确定性的条目已合并。
  items: FailureItem[];
}

export const KNOWN_FAILURE_CLASSES: Record<FailureLayer, readonly string[]> = {
  upstream: ['auth', 'rate_limit', 'unavailable', 'timeout', 'canceled', 'context_length', 'invalid_request', 'other'],
  output: ['incomplete'],
  tool: ['exit_code', 'error_flag', 'error_text'],
};

function layerOrder(layer: string): number {
  const index = (FAILURE_LAYERS as readonly string[]).indexOf(layer);
  return index === -1 ? FAILURE_LAYERS.length : index;
}

// 只返回有计数的层，顺序固定为 upstream、output、tool，未知层排在最后。
export function groupFailuresByLayer(failures: readonly FailureCountInput[] | null | undefined): FailureLayerGroup[] {
  const merged = new Map<string, FailureItem>();
  for (const failure of failures ?? []) {
    if (typeof failure.count !== 'number' || !Number.isFinite(failure.count) || failure.count <= 0) continue;
    const inferred = failure.confidence !== 'certain';
    const key = `${failure.layer}\u0000${failure.class}\u0000${inferred ? 'i' : 'c'}`;
    const existing = merged.get(key);
    if (existing) {
      existing.count += failure.count;
    } else {
      merged.set(key, { layer: failure.layer, class: failure.class, inferred, count: failure.count });
    }
  }

  const groups = new Map<string, FailureLayerGroup>();
  for (const item of merged.values()) {
    let group = groups.get(item.layer);
    if (!group) {
      group = { layer: item.layer, certain: 0, inferred: 0, total: 0, items: [] };
      groups.set(item.layer, group);
    }
    if (item.inferred) group.inferred += item.count;
    else group.certain += item.count;
    group.total += item.count;
    group.items.push(item);
  }

  const result = [...groups.values()];
  for (const group of result) {
    group.items.sort((a, b) => b.count - a.count || Number(a.inferred) - Number(b.inferred) || a.class.localeCompare(b.class));
  }
  result.sort((a, b) => layerOrder(a.layer) - layerOrder(b.layer));
  return result;
}

// 展开成按计数降序的扁平列表，供“异常分布”逐行画条。
export function flattenFailureItems(failures: readonly FailureCountInput[] | null | undefined): FailureItem[] {
  return groupFailuresByLayer(failures)
    .flatMap((group) => group.items)
    .sort((a, b) => b.count - a.count || layerOrder(a.layer) - layerOrder(b.layer) || a.class.localeCompare(b.class));
}

export function isKnownFailureClass(layer: string, failureClass: string): boolean {
  const classes = KNOWN_FAILURE_CLASSES[layer as FailureLayer];
  return classes ? classes.includes(failureClass) : false;
}

export function failureLayerLabelKey(layer: string): string {
  return (FAILURE_LAYERS as readonly string[]).includes(layer) ? `roundInsights.failure.layer.${layer}` : 'roundInsights.failure.layer.unknown';
}

// 已知 layer+class 返回具体标签键，否则回退到“其他/未知”标签键，不会拼出不存在的键。
export function failureClassLabelKey(layer: string, failureClass: string | null | undefined): string {
  if (failureClass && isKnownFailureClass(layer, failureClass)) {
    return `roundInsights.failure.class.${layer}.${failureClass}`;
  }
  return 'roundInsights.failure.class.unknown';
}

export type ToolOutcomeTone = 'success' | 'failure-certain' | 'failure-inferred' | 'running' | 'unknown';

// outcome: success | failure | running | unknown；confidence: certain | inferred | none。
// 只有 outcome 明确是 failure 才算失败；unknown 永远不是失败。
export function toolOutcomeTone(outcome: string | null | undefined, confidence: string | null | undefined): ToolOutcomeTone {
  if (outcome === 'success') return 'success';
  if (outcome === 'running') return 'running';
  if (outcome === 'failure') return confidence === 'certain' ? 'failure-certain' : 'failure-inferred';
  return 'unknown';
}
