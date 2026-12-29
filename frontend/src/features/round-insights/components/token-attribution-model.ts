// 职责: 为输入归因排行选择分母、计算贡献占比并筛选可定位的统计证据。
// 关联文件:
//   frontend/src/features/round-insights/data/token-attribution.ts
//   frontend/src/features/round-insights/components/token-attribution.tsx
//   frontend/src/features/round-insights/components/token-attribution-model.test.mjs
// 注意事项: 同一内容可同时属于工具、服务和文件，各维度不得累加；未知费用不能按零排名。
import type { TokenAttribution, TokenAttributionRow } from '../data/token-attribution';

export const metrics = ['total', 'first', 'repeated', 'cost'] as const;
export const dimensions = ['category', 'detail', 'tool', 'mcp', 'skill', 'file'] as const;
export type Metric = (typeof metrics)[number];
export type Dimension = (typeof dimensions)[number];

export function toolSource(row: TokenAttributionRow) {
  if (row.dimension !== 'tool') return null;
  const parts = /^mcp__(.+?)__(.+)$/.exec(row.name);
  if (parts || row.kind === 'mcp_tool') return { label: 'mcp', server: parts?.[1] ?? '', tool: parts?.[2] ?? row.name };
  const label = ['skill_loader', 'agent_tool', 'harness_tool', 'codex_tool'].includes(row.kind) ? row.kind : 'tool';
  return { label, server: '', tool: row.name };
}

export function mcpStatus(data: TokenAttribution) {
  const services = data.rows.filter((r) => r.dimension === 'mcp');
  const tools = data.rows.filter((r) => r.dimension === 'tool' && r.name);
  const partial = data.processed < data.total || data.truncated;
  const calls = services.reduce((sum, r) => sum + r.calls, 0);
  function status() {
    if (!services.length) return partial ? 'pending' : 'none';
    if (services.some((r) => !r.name)) return 'unknown';
    if (calls > 0) return 'active';
    if (services.some((r) => r.results > 0)) return 'results';
    if (partial) return 'pending';
    return services.every((r) => r.kind === 'mcp_deferred') ? 'deferred' : 'loaded';
  }
  return {
    state: status(),
    services: services.filter((r) => r.name).length,
    calls,
    tools: tools.length,
    used: tools.filter((r) => r.calls > 0).length,
  };
}

export function metricBase(data: TokenAttribution, metric: Metric) {
  if (!data.covered) return null;
  if (metric === 'cost') return data.priced ? data.inputCost : null;
  return metric === 'total' ? data.coveredInput : data[metric];
}

export function metricValue(row: TokenAttributionRow, metric: Metric) {
  if (metric !== 'cost' && !row.raw && !row.first && !row.repeated) return null;
  if (metric === 'total') return row.first + row.repeated;
  return row[metric];
}

export function isUnused(data: TokenAttribution, row: TokenAttributionRow) {
  return (
    data.covered > 0 &&
    data.processed === data.total &&
    data.covered === data.measured &&
    !data.truncated &&
    (row.dimension === 'tool' || row.dimension === 'mcp') &&
    row.name !== '' &&
    row.unused &&
    row.calls === 0 &&
    row.definitions > 0
  );
}

export function rankSources(data: TokenAttribution, dimension: Dimension, metric: Metric) {
  const base = metricBase(data, metric);
  if (base == null || (dimension === 'file' && !data.canInspect)) return [];
  return data.rows
    .filter((row) => row.dimension === dimension)
    .map((row) => {
      const value = metricValue(row, metric);
      return { row, value, share: value != null && base > 0 ? value / base : null, unused: isUnused(data, row) };
    })
    .sort((a, b) => (b.value ?? -Infinity) - (a.value ?? -Infinity) || b.row.raw - a.row.raw);
}

type InputPart = { row: TokenAttributionRow | null; tokens: number; basisPoints: number };

/** The global truncation flag also covers unrelated rankings (such as 200+ files).
 * Validate detail against both calibrated totals rather than discarding a complete partition. */
export function inputComposition(data: TokenAttribution): InputPart[] {
  const total = data.coveredInput;
  if (!data.covered || !data.total || data.processed !== data.total || !Number.isSafeInteger(total) || total <= 0) return [];
  const groups = new Map<string, InputPart>();
  let first = 0;
  let repeated = 0;
  for (const row of data.rows) {
    if (row.dimension !== 'detail') continue;
    if (!Number.isSafeInteger(row.first) || !Number.isSafeInteger(row.repeated) || row.first < 0 || row.repeated < 0) return [];
    first += row.first;
    repeated += row.repeated;
    const tokens = row.first + row.repeated;
    if (!tokens) continue;
    const group = groups.get(row.kind);
    if (group) group.tokens += tokens;
    else groups.set(row.kind, { row, tokens, basisPoints: 0 });
  }
  if (first !== data.first || repeated !== data.repeated || first + repeated !== total) return [];
  const parts = [...groups.values()].sort((a, b) => b.tokens - a.tokens).slice(0, 3);
  const rest = total - parts.reduce((sum, part) => sum + part.tokens, 0);
  if (rest) parts.push({ row: null, tokens: rest, basisPoints: 0 });

  // Largest remainder in integer hundredths of a percent, with ties in display order.
  const base = BigInt(total);
  let left = 10_000;
  const remainders = parts.map((part) => {
    const scaled = BigInt(part.tokens) * 10_000n;
    part.basisPoints = Number(scaled / base);
    left -= part.basisPoints;
    return { part, remainder: Number(scaled % base) };
  });
  remainders.sort((a, b) => b.remainder - a.remainder);
  for (let i = 0; i < left; i++) remainders[i].part.basisPoints++;
  return parts;
}

export type Finding = { type: 'main' | 'repeat' | 'results' | 'unused'; row: TokenAttributionRow; value: number; items?: number };

// Compare evidence within a single dimension and never combine a tool with its MCP parent.
export function attributionFindings(data: TokenAttribution): Finding[] {
  if (data.facts || !data.covered || !data.coveredInput) return [];
  const findings: Finding[] = [];
  const top = (type: Finding['type'], valueOf: (row: TokenAttributionRow) => number) => {
    let best: Finding | undefined;
    for (const row of data.rows) {
      const value = valueOf(row);
      if (value > (best?.value ?? 0)) best = { type, row, value };
    }
    if (best) findings.push(best);
  };
  top('main', (r) => (r.dimension === 'detail' ? r.first + r.repeated : 0));
  top('repeat', (r) => (r.dimension === 'detail' && r.occurrences > 1 ? r.repeated : 0));
  top('results', (r) => (r.dimension === 'tool' && r.name ? r.results : 0));
  const unused = data.rows.filter((row) => isUnused(data, row));
  const tools = unused.filter((row) => row.dimension === 'tool');
  const definitions = tools.length ? tools : unused;
  if (definitions.length) {
    const row = definitions.reduce((best, candidate) => (candidate.definitions > best.definitions ? candidate : best));
    const value = definitions.reduce((sum, r) => sum + r.definitions, 0);
    findings.push({ type: 'unused', row, value, items: definitions.length });
  }
  return findings;
}
