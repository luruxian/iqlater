// 职责: 汇总各请求的估算与实测输入，生成分布条、矩形、混合方格和增量趋势的图形数据。
// 关联文件:
//   frontend/src/features/round-insights/components/context-window.tsx
//   frontend/src/features/round-insights/components/context-window-chart.tsx
//   frontend/src/features/round-insights/components/context-window-layout.test.mjs
//   frontend/src/features/round-insights/data/attribution.ts
// 注意事项: 原始估算供图例和百分比使用；校准贡献供图形、累计及检查器使用，缺失请求之间不做增量对比。
import { calibrateBlocks, contextGroup, contextGroups, rawTokens } from '../data/attribution';
import type { ContextBlock, ContextData } from '../data/context';
import type { RoundCall } from '../data/schema';

export function windowAnalysis(data: ContextData, calls: RoundCall[]) {
  const blocks = new Map(data.blocks.map((b) => [b.id, b]));
  const estimates = new Map(data.blocks.map((b) => [b.id, rawTokens(b)]));
  const byRequest = new Map(calls.map((r) => [r.requestID, r]));
  const totals = new Map<string, number>();
  const observed = new Map<string, number>();
  let last = new Set<string>();
  const rows = data.steps.map((s, i) => {
    const call = byRequest.get(s.requestID);
    const items = s.available ? s.blockIDs.flatMap((id) => blocks.get(id) ?? []) : [];
    const total = items.reduce((n, b) => n + b.bytes, 0);
    const usage = call?.inputTokens;
    const input = usage != null && Number.isFinite(usage) && usage >= 0 ? usage : null;
    const complete = s.available && items.length === s.blockIDs.length && items.length > 0;
    const comparable = complete && (i === 0 || last.size > 0);
    const groups = new Map<string, number>();
    const added = new Set<string>();
    const now = new Set<string>();
    const raw = items.map((b) => (complete ? (estimates.get(b.id) ?? null) : null));
    const rawTotal = raw.reduce<number | null>((sum, n) => (n == null ? sum : (sum ?? 0) + n), null);
    const allocation = calibrateBlocks(input, items, raw);
    const unknown = raw.filter((n) => n == null).length;
    const entries = items.map((b, pos) => {
      const share = input == null ? null : allocation[pos];
      if (share != null) {
        totals.set(b.id, (totals.get(b.id) ?? 0) + share);
        observed.set(b.id, (observed.get(b.id) ?? 0) + 1);
      }
      if (comparable && !last.has(b.id)) added.add(b.id);
      now.add(b.id);
      groups.set(b.kind, (groups.get(b.kind) ?? 0) + b.bytes);
      return { b, pos, share, raw: raw[pos], group: contextGroup(b) };
    });
    const removed = comparable ? [...last].filter((id) => !now.has(id)) : [];
    last = complete ? now : new Set<string>();
    return { step: s, call, total, input, complete, comparable, entries, groups, rawTotal, unknown, added, removed };
  });
  const peak = rows.reduce<number | null>((max, row) => (row.input == null ? max : Math.max(max ?? 0, row.input)), null);
  return { rows, totals, observed, blocks, peak };
}

export type WindowRow = ReturnType<typeof windowAnalysis>['rows'][number];
export type WindowUnit = { kind: string; raw: number | null; value: number; block?: ContextBlock; pos?: number };
export const isMediaKind = (kind: string) => ['image', 'file', 'audio', 'video'].includes(kind);
export const isAttachment = (b: ContextBlock) => isMediaKind(b.kind);

export function detailKind(b: ContextBlock) {
  if (!isAttachment(b) || contextGroup(b) === 'user') return b.kind;
  return `${b.action}:${b.kind}`;
}

export function detailFilter(kind: string) {
  return isMediaKind(kind) ? `detail:${kind}` : kind;
}

export function matchesSource(b: ContextBlock, filter: string) {
  return !filter || filter === b.kind || filter === detailFilter(detailKind(b)) || filter === `group:${contextGroup(b)}`;
}

export function windowParts(row: WindowRow, bytes: boolean, detailed: boolean, ordered: boolean) {
  const groups = new Map<string, WindowUnit>();
  const sequence: WindowUnit[] = [];
  for (const { b, group, pos, raw, share } of row.entries) {
    const kind = detailed ? detailKind(b) : group;
    if (!kind) continue;
    const estimate = bytes ? b.bytes : raw;
    const value = bytes ? b.bytes : (share ?? raw ?? 0);
    const part = groups.get(kind) ?? { kind, value: 0, raw: null };
    if (estimate != null) part.raw = (part.raw ?? 0) + estimate;
    part.value += value;
    groups.set(kind, part);
    if (ordered) sequence.push({ kind, value, raw: estimate, block: b, pos });
  }
  const legend = detailed
    ? [...groups.values()].sort((a, b) => (b.raw ?? -1) - (a.raw ?? -1))
    : contextGroups.flatMap((k) => groups.get(k) ?? []);
  return { legend, units: ordered ? sequence : legend };
}

export function windowTrend(rows: WindowRow[], bytes: boolean, addedOnly: boolean, detailed = bytes) {
  return rows.map((r) => {
    const bands = new Map<string, number>();
    const estimated = !bytes && r.input == null && r.rawTotal != null;
    const available = addedOnly ? r.comparable : r.complete;
    if (!available || (!addedOnly && !bytes && !r.rawTotal)) {
      const sum = addedOnly || bytes ? null : (r.input ?? r.rawTotal);
      if (sum != null && sum > 0) bands.set('pending', sum);
      return { sum, bands, partial: true, estimated };
    }
    let partial = false,
      sum = 0;
    for (const { b, share, raw, group } of r.entries) {
      if (addedOnly && !r.added.has(b.id)) continue;
      const n = bytes ? b.bytes : (share ?? raw);
      if (n == null) {
        partial = true;
        continue;
      }
      const kind = detailed ? detailKind(b) : (group ?? 'pending');
      sum += n;
      bands.set(kind, (bands.get(kind) ?? 0) + n);
    }
    return { bands, sum: partial && !bands.size ? null : sum, partial, estimated };
  });
}

export const showTileLabel = (width: number, height: number) => width >= 116 && height >= 56;

export const cellCount = 400;
export interface Weighted {
  value: number;
}
export interface Tile<T> {
  item: T | null;
  x: number;
  y: number;
  width: number;
  height: number;
}

export function windowRatio(used: number | null | undefined, capacity: number | null | undefined) {
  return used == null || used < 0 || !Number.isFinite(used) || !capacity || capacity < 0 || !Number.isFinite(capacity)
    ? null
    : used / capacity;
}

export function rects<T extends Weighted>(items: T[], fraction: number, ordered: boolean) {
  const visible = items.filter((t) => t.value > 0);
  const total = visible.reduce((s, t) => s + t.value, 0);
  const tiles: Tile<T>[] = [];
  const width = Math.min(1, Math.max(0, fraction));
  if (width < 1) tiles.push({ item: null, x: width, y: 0, width: 1 - width, height: 1 });
  if (!width || !total) return tiles;
  if (ordered) {
    let x = 0;
    for (const item of visible) {
      const w = (width * item.value) / total;
      tiles.push({ item, x, y: 0, width: w, height: 1 });
      x += w;
    }
  } else {
    const divide = (parts: T[], x: number, y: number, w: number, h: number, sum: number) => {
      if (parts.length === 1) {
        tiles.push({ item: parts[0], x, y, width: w, height: h });
        return;
      }
      let mid = 1,
        left = parts[0].value;
      while (mid < parts.length - 1 && Math.abs(left + parts[mid].value - sum / 2) < Math.abs(left - sum / 2)) {
        left += parts[mid++].value;
      }
      const ratio = left / sum;
      if (w * 4 > h) {
        divide(parts.slice(0, mid), x, y, w * ratio, h, left);
        divide(parts.slice(mid), x + w * ratio, y, w * (1 - ratio), h, sum - left);
      } else {
        divide(parts.slice(0, mid), x, y, w, h * ratio, left);
        divide(parts.slice(mid), x, y + h * ratio, w, h * (1 - ratio), sum - left);
      }
    };
    divide(visible, 0, 0, width, 1, total);
  }
  return tiles;
}

// Cell fractions, not rounded block counts. A 558/1M input occupies 22.32% of the first cell.
export function cells<T extends Weighted>(items: T[], fraction: number) {
  const result = Array.from({ length: cellCount }, () => [] as { item: T | null; from: number; to: number }[]);
  for (const { item, x, width } of rects(items, fraction, true)) {
    const start = x * cellCount,
      end = Math.min(cellCount, (x + width) * cellCount);
    for (let n = Math.floor(start); n < end; n++) {
      const from = Math.max(0, start - n),
        to = Math.min(1, end - n);
      if (to - from > 1e-10) result[n].push({ item, from, to });
    }
  }
  return result.map((parts) => parts.sort((a, b) => a.from - b.from));
}
