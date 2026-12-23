// 职责: 生成轮次的互斥时间分段、上下文用量分摊、资源与请求明细。
// 关联文件:
//   frontend/src/features/round-insights/data/context.ts
//   frontend/src/features/round-insights/components/consumption-analysis.tsx
//   frontend/src/features/round-insights/data/consumption-model.test.mjs
//   frontend/src/features/round-insights/data/attribution.ts
// 注意事项: 附件字节不能按普通文本分摊；并行调用先到者优先，工具回传仅在首次出现时归入相邻间隔。
import { contextGroup, contextGroups, estimateBlocks, rawTokens } from './attribution';
import type { ContextBlock, ContextData } from './context';
import type { RoundInsightDetail } from './schema';

export const timeKeys = ['first', 'generation', 'model', 'sleep', 'execution', 'unknown'] as const;
export type TimeKey = (typeof timeKeys)[number];
export type Part = { kind: TimeKey; ms: number; step: number };
export type Source = { block: ContextBlock; tokens: number; steps: number; first: number; peak: number };
export type ToolGroup = {
  name: string;
  count: number;
  measured: number;
  reported: number;
  attributed: number;
  size: number;
  tokens: number;
  known: number;
  steps: number[];
  input: number | null;
  cached: number | null;
  first: ContextBlock;
};
const isResult = (block: ContextBlock) =>
  block.kind === 'tool_result' || block.kind === 'mcp_result' || (block.kind === 'skill' && block.evidence === 'skill_result');
export const isWait = (name: string) => /^(?:functions\.)?sleep$/i.test(name.trim());
export function sumKnown<T>(rows: readonly T[], value: (row: T) => number | null | undefined) {
  let total: number | null = null;
  for (const row of rows) {
    const n = value(row);
    if (n != null && Number.isFinite(n)) total = (total ?? 0) + n;
  }
  return total;
}

export function apportion(input: number | null, blocks: ContextBlock[]) {
  const values = estimateBlocks(input, blocks);
  return blocks.map((block, i) => ({ block, tokens: values[i] }));
}

export function consumption(detail: RoundInsightDetail, data: ContextData) {
  const { round, calls } = detail;
  const total = Math.max(0, round.durationMs);
  const base = Date.parse(round.startedAt);
  const blockMap = new Map(data.blocks.map((b) => [b.id, b]));
  const sources = new Map<string, Source>();
  const kinds = new Map<string, { value: number; raw: number }>();
  const groups = new Map<string, ToolGroup>();
  const timeline: Part[] = [];
  const times: Record<TimeKey, number> = { first: 0, generation: 0, model: 0, sleep: 0, execution: 0, unknown: 0 };
  let cursor = 0,
    overlapped = 0,
    mapped = 0,
    baselineUnknown = 0;
  function segment(step: number, kind: TimeKey, ms: number) {
    if (ms <= 0) return;
    times[kind] += ms;
    timeline.push({ step, kind, ms });
  }
  const rows = calls.map((call, i) => {
    const start = Math.max(0, Math.min(total, Date.parse(call.startedAt) - base));
    const end = Math.max(start, Math.min(total, Date.parse(call.endedAt) - base));
    const gap = Math.max(0, start - cursor);
    const arrival = Math.max(cursor, start);
    overlapped += Math.max(0, Math.min(end, cursor) - start);
    const input = call.inputTokens,
      cached = call.cachedTokens;
    const uncached = input != null && cached != null && input >= cached ? input - cached : null;
    const prior = calls[i - 1]?.inputTokens;
    const growth = input != null && prior != null ? input - prior : null;
    const snapshot = data.steps[i];
    const blocks =
      snapshot?.available && snapshot.requestID === call.requestID
        ? snapshot.blockIDs.map((id) => blockMap.get(id)).filter((b): b is ContextBlock => !!b)
        : [];
    const complete = blocks.length > 0 && blocks.length === snapshot?.blockIDs.length;
    const allocations = apportion(complete ? input : null, blocks);
    const unallocated = input == null ? null : Math.max(0, input - allocations.reduce((n, a) => n + (a.tokens ?? 0), 0));
    const results = allocations.filter(({ block: b }) => isResult(b) && b.steps[0] === i && i > 0);
    if (i === 0) baselineUnknown = blocks.filter(isResult).length;
    if (allocations.some((a) => a.tokens != null)) mapped++;
    for (const { block, tokens } of allocations) {
      if (tokens == null) continue;
      const src = sources.get(block.id) ?? { block, tokens: 0, steps: 0, first: i, peak: 0 };
      src.tokens += tokens;
      src.steps++;
      src.peak = Math.max(src.peak, tokens);
      sources.set(block.id, src);
      const kind = contextGroup(block);
      if (kind) {
        const bucket = kinds.get(kind) ?? { value: 0, raw: 0 };
        bucket.value += tokens;
        bucket.raw += rawTokens(block) ?? 0;
        kinds.set(kind, bucket);
      }
    }
    // Multiple results in a request have no reliable relative timestamps. Use
    // only the longest reported duration and never spill outside this gap.
    const longest = results.reduce<ContextBlock | null>(
      (best, { block }) => (block.wallMs != null && block.wallMs > (best?.wallMs ?? 0) ? block : best),
      null
    );
    const used = data.steps[i - 1]?.available ? Math.min(gap, longest?.wallMs ?? 0) : 0;
    const nameOf = (b: ContextBlock) => b.name || b.kind;
    for (const { block, tokens } of results) {
      const name = nameOf(block);
      const g: ToolGroup = groups.get(name) ?? {
        name,
        count: 0,
        measured: 0,
        reported: 0,
        attributed: 0,
        size: 0,
        tokens: 0,
        known: 0,
        steps: [],
        input: null,
        cached: null,
        first: block,
      };
      g.count++;
      g.size += block.bytes;
      if (tokens != null) {
        g.tokens += tokens;
        g.known++;
      }
      if (block.wallMs != null) {
        g.measured++;
        g.reported += block.wallMs;
      }
      if (block === longest) g.attributed += used;
      if (g.steps.at(-1) !== i) {
        g.steps.push(i);
        if (input != null) g.input = (g.input ?? 0) + input;
        if (cached != null) g.cached = (g.cached ?? 0) + cached;
      }
      groups.set(name, g);
    }
    segment(i, 'unknown', gap - used);
    if (longest) segment(i, isWait(longest.name) ? 'sleep' : 'execution', used);
    const span = Math.max(0, end - arrival);
    const measured = Math.min(span, Math.max(0, (call.durationMs ?? 0) - (arrival - start)));
    if (call.firstTokenMs == null) segment(i, 'model', measured);
    else {
      const first = Math.min(measured, Math.max(0, call.firstTokenMs - (arrival - start)));
      segment(i, 'first', first);
      segment(i, 'generation', measured - first);
    }
    segment(i, 'unknown', span - measured);
    cursor = Math.max(end, cursor);
    return {
      i,
      call,
      gap,
      used,
      span,
      uncached,
      growth,
      results,
      waiting: results.some((x) => isWait(x.block.name)),
      working: results.some((x) => !isWait(x.block.name)),
      wall: longest?.wallMs ?? (results.some((x) => x.block.wallMs === 0) ? 0 : null),
      size: sumKnown(results, (x) => x.block.bytes),
      names: [...new Set(results.map((x) => nameOf(x.block)))],
      allocations,
      unallocated,
    };
  });
  segment(Math.max(0, calls.length - 1), 'unknown', total - cursor);
  const input = sumKnown(calls, (c) => c.inputTokens),
    output = sumKnown(calls, (c) => c.outputTokens),
    cached = sumKnown(calls, (c) => c.cachedTokens);
  const allCache = rows.every((r) => r.call.inputTokens == null || r.uncached != null);
  const uncache = allCache ? sumKnown(rows, (r) => r.uncached) : null;
  const waits = rows.filter((r) => r.waiting);
  const growthPeak = rows.reduce<(typeof rows)[number] | null>((top, r) => ((r.growth ?? 0) > (top?.growth ?? 0) ? r : top), null);
  const ranking = [...sources.values()].sort((a, b) => b.tokens - a.tokens);
  const attributed = sumKnown(ranking, (x) => x.tokens);
  const unallocated = input == null ? null : Math.max(0, input - (attributed ?? 0));
  const opaque = data.blocks.filter((b) => ['image', 'file', 'audio', 'video', 'opaque', 'other'].includes(b.kind));
  const share = contextGroups.flatMap((kind) => {
    const item = kinds.get(kind);
    return item && item.raw > 0 ? [{ kind, ...item }] : [];
  });
  return {
    unallocated,
    opaque,
    total,
    rows,
    waits,
    ranking,
    share,
    times,
    timeline,
    mapped,
    baselineUnknown,
    overlapped,
    groups: [...groups.values()].sort((a, b) => b.attributed - a.attributed),
    growthPeak,
    input,
    output,
    cached,
    uncache,
    usageCount: calls.filter((c) => c.inputTokens != null).length,
    costCount: calls.filter((c) => c.cost != null).length,
    peak: rows.reduce<number | null>((n, r) => (r.call.inputTokens == null ? n : Math.max(n ?? 0, r.call.inputTokens)), null),
  };
}
export type Consumption = ReturnType<typeof consumption>;
export type Row = Consumption['rows'][number];
export type SortKey =
  'seq' | 'gap' | 'wall' | 'size' | 'durationMs' | 'firstTokenMs' | 'inputTokens' | 'outputTokens' | 'uncached' | 'cost' | 'growth';
export function sortedRows(rows: Row[], key: SortKey) {
  const val = (r: Row) =>
    key === 'seq'
      ? -r.i
      : key === 'gap' || key === 'wall' || key === 'size' || key === 'uncached' || key === 'growth'
        ? r[key]
        : r.call[key];
  return [...rows].sort((a, b) => (val(b) ?? -Infinity) - (val(a) ?? -Infinity) || a.i - b.i);
}
export function requestCsv(rows: Row[], labels: string[]) {
  const clean = (val: string | number | null) => {
    const text = String(val ?? '');
    const prefix = typeof val === 'string' && /^\s*[=+@\-]/.test(text) ? "'" : '';
    return `"${prefix}${text.replaceAll('"', '""').replace(/[\r\n\t]/g, ' ')}"`;
  };
  const values = rows.map(({ call: c, i, names, gap, wall, used, size, uncached }) => [
    i + 1,
    c.requestID,
    c.modelID,
    c.startedAt,
    c.endedAt,
    c.status,
    names.join(' / '),
    gap,
    wall,
    used,
    size,
    c.durationMs,
    c.firstTokenMs,
    c.inputTokens,
    c.cachedTokens,
    uncached,
    c.outputTokens,
    c.reasoningTokens,
    c.cost,
  ]);
  return '\ufeff' + [labels, ...values].map((row) => row.map(clean).join(',')).join('\r\n');
}
