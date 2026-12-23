// 职责: 统一上下文一级来源、原始 Token 估算与按请求输入校准的贡献。
// 关联文件:
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/features/round-insights/components/context-window-layout.ts
//   frontend/src/features/round-insights/components/context-inspector-utils.ts
//   frontend/src/features/round-insights/data/consumption-model.ts
// 注意事项: 不从传输字节推算 Token；null 是缺失，0 是已知值。文本估算已含协议开销，图片另计块开销。
import type { ContextBlock } from './context';

export const contextGroups = ['system', 'tool_definition', 'user', 'inject', 'skill', 'assistant', 'tool_result'] as const;
export type ContextGroup = (typeof contextGroups)[number];

export function contextGroup(b: ContextBlock): ContextGroup | null {
  switch (b.action) {
    case 'tool_attachment':
      return 'tool_result';
    case 'inject_attachment':
      return 'inject';
    case 'skill_attachment':
      return 'skill';
    case 'system_attachment':
      return 'system';
    case 'assistant_attachment':
      return 'assistant';
  }
  switch (b.kind) {
    case 'system':
      return 'system';
    case 'tool_definition':
    case 'mcp_definition':
      return 'tool_definition';
    case 'user':
    case 'image':
    case 'file':
    case 'audio':
    case 'video':
      return 'user';
    case 'inject':
    case 'summary':
      return 'inject';
    case 'skill':
    case 'skill_catalog':
      return 'skill';
    case 'assistant':
    case 'tool_call':
    case 'mcp_call':
      return 'assistant';
    case 'tool_result':
    case 'mcp_result':
      return 'tool_result';
    default:
      return null;
  }
}

const patch = 14;
const cell = patch * 3;
const minPixels = 544 * 544;
const imageBudget = 1024;
const blockOverhead = 4;
const gridTokens = (w: number, h: number) => Math.ceil(h / cell) * (Math.ceil(w / cell) + 1) + 2;

// DSH imageTokens: pad to patches, then solve the aspect-constrained grid if over budget.
function resizeImage(w: number, h: number): [number, number] {
  if (w * h < minPixels) {
    const scale = Math.sqrt(minPixels / (w * h));
    w = Math.trunc(w * scale);
    h = Math.trunc(h * scale);
  }
  const paddedWidth = Math.ceil(w / patch) * patch;
  const paddedHeight = Math.ceil(h / patch) * patch;
  if (gridTokens(paddedWidth, paddedHeight) <= imageBudget) return [paddedWidth, paddedHeight];
  const aspect = h / w;
  const columns = Math.sqrt((imageBudget - 2) / aspect + 0.25) - 0.5;
  const rows = columns * aspect;
  if (columns < 1) return [cell, cell * Math.floor((imageBudget - 2) / 2)];
  if (rows < 1) return [cell * (imageBudget - 3), cell];
  const scale = Math.min((Math.trunc(columns) * cell) / w, (Math.trunc(rows) * cell) / h);
  return [Math.trunc((w * scale) / patch) * patch, Math.trunc((h * scale) / patch) * patch];
}

export function estimateImageTokens(width?: number, height?: number): number | null {
  if (!width || !height || !Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width < 0 || height < 0) return null;
  let [w, h] = resizeImage(width, height);
  for (let i = 1; i < 10; i++) {
    const tokens = gridTokens(w, h);
    if (tokens > imageBudget) return null;
    const [nextW, nextH] = resizeImage(w, h);
    if (nextW === w && nextH === h) return tokens;
    w = nextW;
    h = nextH;
  }
  return null;
}

export function rawTokens(b: ContextBlock): number | null {
  if (b.kind === 'image') {
    const tokens = estimateImageTokens(b.width, b.height);
    return tokens == null ? null : tokens + blockOverhead;
  }
  if (['file', 'audio', 'video', 'opaque', 'other'].includes(b.kind) || !contextGroup(b)) return null;
  const n = b.textEstimate;
  return n != null && Number.isFinite(n) && n >= 0 ? n : null;
}

// Round cumulative boundaries rather than individual slices so the graph always sums to its anchor.
export function anchorTokens(raw: (number | null)[], target: number | null): (number | null)[] {
  if (target == null || !Number.isFinite(target) || target < 0) return raw;
  const total = raw.reduce<number>((sum, n) => sum + (n ?? 0), 0);
  if (!total || target === total) return raw;
  let seen = 0;
  let previous = 0;
  return raw.map((n) => {
    if (n == null) return null;
    seen += n;
    const end = Math.round((seen / total) * target);
    const part = end - previous;
    previous = end;
    return part;
  });
}

export function estimateBlocks(input: number | null, blocks: ContextBlock[]): (number | null)[] {
  if (input == null || !Number.isFinite(input) || input < 0) return blocks.map(() => null);
  return calibrateBlocks(input, blocks, blocks.map(rawTokens));
}

// Anchor categories first. Otherwise hundreds of interleaved calls and responses
// can accumulate a systematic rounding error even when the grand total balances.
export function calibrateBlocks(input: number | null, blocks: ContextBlock[], raw: (number | null)[]) {
  if (input == null) return raw;
  const buckets = new Map<ContextGroup, { positions: number[]; total: number }>();
  for (const [i, block] of blocks.entries()) {
    const kind = contextGroup(block);
    const weight = raw[i];
    if (!kind || weight == null) continue;
    const bucket = buckets.get(kind) ?? { positions: [], total: 0 };
    bucket.total += weight;
    bucket.positions.push(i);
    buckets.set(kind, bucket);
  }
  const targets = anchorTokens(
    contextGroups.map((kind) => buckets.get(kind)?.total ?? null),
    input
  );
  const result = raw.slice();
  for (const [j, kind] of contextGroups.entries()) {
    const bucket = buckets.get(kind);
    if (!bucket) continue;
    const values = anchorTokens(
      bucket.positions.map((i) => raw[i]),
      targets[j]
    );
    bucket.positions.forEach((i, k) => {
      result[i] = values[k];
    });
  }
  return result;
}
