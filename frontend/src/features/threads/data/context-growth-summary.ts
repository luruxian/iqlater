// 职责: 把会话内逐次调用的上下文大小整理成增长摘要、逐轮增长和图表点。
// 关联文件:
//   frontend/src/features/threads/data/context-growth.ts
//   frontend/src/features/threads/components/context-growth-panel.tsx
//   frontend/src/features/threads/components/trace-card.tsx
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   纯函数且不得 import 任何模块，测试直接转译并执行本文件。
//   没有用量的调用是“未知”，不能当 0 参与首次、峰值、倍数和缓存命中率。
//   辅助调用（生成标题、压缩、子 agent）不进入主序列，只单独计数。
//   这里只给出数字，不判断是否浪费：多轮对话里上下文变大本身是正常现象。

export interface ContextCallInput {
  requestID: string;
  traceID: string | null;
  traceKind: 'user' | 'auxiliary' | null;
  createdAt: string;
  modelID: string;
  format: string;
  status: string;
  inputTokens: number | null;
  cachedTokens: number | null;
  cacheWriteTokens: number | null;
  outputTokens: number | null;
}

export interface ContextPoint {
  seq: number;
  requestID: string;
  traceID: string | null;
  createdAt: string;
  modelID: string;
  status: string;
  known: boolean;
  input: number | null;
  cached: number | null;
  uncached: number | null;
  output: number | null;
  turnStart: boolean;
  drop: boolean;
  compaction: boolean;
}

export interface TraceGrowth {
  callCount: number;
  unknownCount: number;
  first: number | null;
  last: number | null;
  multiple: number | null;
}

export interface ContextGrowthSummary {
  points: ContextPoint[];
  callCount: number;
  unknownCount: number;
  auxiliaryCount: number;
  first: number | null;
  peak: number | null;
  peakSeq: number | null;
  last: number | null;
  multiple: number | null;
  cacheHitRate: number | null;
  dropCount: number;
  compactionCount: number;
  byTrace: Record<string, TraceGrowth>;
}

// 下一次已知输入低于上一次的一半，视为上下文明显回落（压缩、清空或换了对话）。
export const CONTEXT_DROP_RATIO = 0.5;
// 达到这个倍数时界面用醒目颜色提示，只是提醒查看，不是结论。
export const CONTEXT_GROWTH_HIGHLIGHT = 3;

const COMPACT_FORMAT = 'openai/responses_compact';

function multipleOf(first: number | null, last: number | null): number | null {
  if (first === null || last === null || first <= 0) return null;
  return last / first;
}

export function summarizeContextGrowth(calls: ContextCallInput[]): ContextGrowthSummary {
  const points: ContextPoint[] = [];
  const byTrace: Record<string, TraceGrowth> = {};
  let auxiliaryCount = 0;
  let unknownCount = 0;
  let first: number | null = null;
  let last: number | null = null;
  let peak: number | null = null;
  let peakSeq: number | null = null;
  let inputSum = 0;
  let cachedSum = 0;
  let dropCount = 0;
  let compactionCount = 0;
  let prevTraceID: string | null | undefined;

  for (const call of calls) {
    if (call.traceKind === 'auxiliary') {
      auxiliaryCount++;
      continue;
    }

    const known = call.inputTokens !== null;
    const input = call.inputTokens;
    const cached = known ? (call.cachedTokens ?? 0) : null;
    const seq = points.length + 1;
    const compaction = call.format === COMPACT_FORMAT;
    const drop = known && last !== null && last > 0 && (input as number) < last * CONTEXT_DROP_RATIO;

    points.push({
      seq,
      requestID: call.requestID,
      traceID: call.traceID,
      createdAt: call.createdAt,
      modelID: call.modelID,
      status: call.status,
      known,
      input,
      cached,
      uncached: known ? Math.max(0, (input as number) - (cached as number)) : null,
      output: call.outputTokens,
      turnStart: prevTraceID !== undefined && call.traceID !== prevTraceID,
      drop,
      compaction,
    });
    prevTraceID = call.traceID;

    if (compaction) compactionCount++;
    if (drop) dropCount++;

    if (call.traceID !== null) {
      const tg = byTrace[call.traceID] ?? { callCount: 0, unknownCount: 0, first: null, last: null, multiple: null };
      tg.callCount++;
      if (known) {
        if (tg.first === null) tg.first = input;
        tg.last = input;
      } else {
        tg.unknownCount++;
      }
      byTrace[call.traceID] = tg;
    }

    if (!known) {
      unknownCount++;
      continue;
    }

    const value = input as number;
    if (first === null) first = value;
    last = value;
    if (peak === null || value > peak) {
      peak = value;
      peakSeq = seq;
    }
    inputSum += value;
    cachedSum += cached as number;
  }

  for (const tg of Object.values(byTrace)) {
    tg.multiple = multipleOf(tg.first, tg.last);
  }

  return {
    points,
    callCount: points.length,
    unknownCount,
    auxiliaryCount,
    first,
    peak,
    peakSeq,
    last,
    multiple: multipleOf(first, last),
    cacheHitRate: inputSum > 0 ? cachedSum / inputSum : null,
    dropCount,
    compactionCount,
    byTrace,
  };
}
