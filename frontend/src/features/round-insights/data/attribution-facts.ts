// 职责: 宽松解析服务端 Token 归因事实（版本 1），并把发现、逐轮排行适配成界面可用的形状。
// 关联文件:
//   internal/server/biz/ri_facts.go
//   frontend/src/features/round-insights/data/token-attribution.ts
//   frontend/src/features/round-insights/data/ai-advice-model.ts
//   frontend/src/features/round-insights/components/ai-advice.tsx
//   frontend/src/features/round-insights/components/round-ranking.tsx
// 注意事项:
//   规则和 AI 证据共用同一套观测字段。忽略旧版影响估计，保留服务端顺序；空发现与没有事实不同。
//   名称来自客户端，只当作纯文本使用，这里再次剔除控制字符并限制长度。
//   轮次排行没有具体步骤，定位时 step 与 position 为 0，表示只进入该轮。
import type { TokenAttributionRow } from './token-attribution';

export type FactKind =
  | 'cache'
  | 'block'
  | 'growth'
  | 'repeat'
  | 'repeatFile'
  | 'result'
  | 'unused'
  | 'context'
  | 'retry'
  | 'failed'
  | 'churn'
  | 'explore'
  | 'slow'
  | 'other';
export type FactObservation = {
  kind: FactKind;
  roundID: string;
  step: number;
  position: number;
  label: string;
  /** Peak context size for a context_size finding; 0 when the backend did not say. */
  peakTokens: number;
  /** Meaning depends on kind; never substitute an old impact estimate. */
  observedTokens: number;
  /** Last step of a run inside the same round; 0 unless it is after step. */
  toStep: number;
  /** Kind-specific count or duration in seconds. Failure counts are results, not retry attempts or the length of a step range. */
  count: number;
};
export type FactFinding = FactObservation & { id: string };
export type FactRound = { roundID: string; index: number; steps: number; input: number; uncached: number; share: number };
export type FactCacheBreak = { step: number; position: number; uncachedDelta: number; cause: string };
export type FactCache = {
  input: number;
  cached: number;
  uncached: number;
  hitRate: number | null;
  breaks: FactCacheBreak[];
  peakTokens: number;
};
export type AttributionFacts = { scope: 'round' | 'session'; cache: FactCache | null; findings: FactFinding[]; rounds: FactRound[] };

const MAX_FINDINGS = 50;
const MAX_ROUNDS = 1000;
const MAX_BREAKS = 50;

const obj = (v: unknown): Record<string, unknown> | null => (v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null);
const list = (v: unknown, max: number): unknown[] => (Array.isArray(v) ? v.slice(0, max) : []);
const count = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) && v > 0 ? Math.round(v) : 0);
const ratio = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? Math.min(1, Math.max(0, v)) : 0);
const text = (v: unknown, max = 80) =>
  typeof v === 'string'
    ? v
        // eslint-disable-next-line no-control-regex
        .replace(/[\u0000-\u001f\u007f-\u009f\u2028\u2029]/g, ' ')
        .trim()
        .slice(0, max)
    : '';

const kinds: Record<string, FactKind> = {
  unused_definitions: 'unused',
  retry_loop: 'retry',
  failed_run: 'failed',
  edit_churn: 'churn',
  exploration_run: 'explore',
  slow_step: 'slow',
  context_size: 'context',
  cache_break: 'cache',
  growth: 'growth',
  repeat: 'repeat',
  repeat_file: 'repeatFile',
  tool_result: 'result',
  big_block: 'block',
};

export function factKind(kind: unknown): FactKind {
  return typeof kind === 'string' && Object.hasOwn(kinds, kind) ? kinds[kind] : 'other';
}

export function parseObservation(raw: unknown): FactObservation | null {
  const v = obj(raw);
  if (!v) return null;
  const step = count(v.step) || count(v.fromStep);
  const to = count(v.toStep);
  return {
    kind: factKind(v.kind),
    roundID: text(v.roundID, 64),
    step,
    position: count(v.position),
    label: text(v.label),
    peakTokens: count(v.peakTokens),
    observedTokens: count(v.observedTokens),
    toStep: to > step ? to : 0,
    count: count(v.count),
  };
}

function parseRound(raw: unknown, index: number): FactRound | null {
  const v = obj(raw);
  const roundID = v ? text(v.roundID, 64) : '';
  if (!v || !roundID) return null;
  return {
    roundID,
    index: count(v.index) || index + 1,
    steps: count(v.steps),
    input: count(v.input),
    uncached: count(v.uncached),
    share: ratio(v.share),
  };
}

function parseCache(raw: unknown): FactCache | null {
  const v = obj(raw);
  if (!v) return null;
  const input = count(v.input);
  const cached = count(v.cached);
  const breaks = list(v.breaks, MAX_BREAKS).flatMap((item) => {
    const b = obj(item);
    return b ? [{ step: count(b.step), position: count(b.position), uncachedDelta: count(b.uncachedDelta), cause: text(b.cause, 40) }] : [];
  });
  return {
    input,
    cached,
    uncached: v.uncached == null ? Math.max(0, input - cached) : count(v.uncached),
    hitRate: typeof v.hitRate === 'number' && Number.isFinite(v.hitRate) ? ratio(v.hitRate) : null,
    breaks,
    peakTokens: count(v.peakInput) || count(v.peak) || count(v.peakTokens),
  };
}

export function parseFacts(raw: unknown): AttributionFacts | null {
  let value = raw;
  if (typeof value === 'string') {
    try {
      value = JSON.parse(value);
    } catch {
      return null;
    }
  }
  const v = obj(value);
  if (!v || v.v !== 1) return null;
  const findings = list(v.findings, MAX_FINDINGS).flatMap((item, i) => {
    const f = parseObservation(item);
    return f ? [{ ...f, id: text(obj(item)?.id, 64) || `finding-${i}` }] : [];
  });
  const rounds = list(v.rounds, MAX_ROUNDS).flatMap((item, i) => {
    const r = parseRound(item, i);
    return r ? [r] : [];
  });
  return { scope: v.scope === 'round' ? 'round' : 'session', cache: parseCache(v.cache), findings, rounds };
}

type Evidence = { roundID: string; step: number; position: number; label: string; toStep?: number };

// Evidence is located the same way as an attribution row: by round, one-based step and one-based position.
export function evidenceRow(e: Evidence): TokenAttributionRow {
  return {
    dimension: 'detail',
    kind: e.label,
    name: '',
    raw: 0,
    first: 0,
    repeated: 0,
    definitions: 0,
    arguments: 0,
    results: 0,
    calls: 0,
    occurrences: 0,
    tools: 0,
    cost: null,
    unused: false,
    roundID: e.roundID,
    step: e.step,
    position: e.position,
  };
}

/** A step range "from–to" inside one round, or null for a single step (missing, equal or backwards toStep). */
export function stepSpan(from: number, to?: number | null): { from: number; to: number } | null {
  return from > 0 && typeof to === 'number' && Number.isFinite(to) && to > from ? { from, to: Math.round(to) } : null;
}

export const canLocate = (e: Pick<Evidence, 'roundID' | 'step'>) => e.roundID !== '' && e.step > 0;

export const RANKING_LIMIT = 10;

// Rank by input, then by uncached input, then by the original round order.
export function topRounds(facts: AttributionFacts | null, limit = RANKING_LIMIT): { rows: FactRound[]; total: number } {
  const all = facts?.rounds ?? [];
  const rows = [...all].sort((a, b) => b.input - a.input || b.uncached - a.uncached || a.index - b.index).slice(0, limit);
  return { rows, total: all.length };
}

// Opening a round without a step or position: the detail page picks its own default step.
export const roundRow = (round: FactRound): TokenAttributionRow => evidenceRow({ roundID: round.roundID, step: 0, position: 0, label: '' });
