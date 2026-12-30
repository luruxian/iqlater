// 职责: 规范化 AI 建议，并决定卡片展示状态与轮询节奏（纯函数，不含网络请求）。
// 关联文件:
//   internal/server/gql/ai_advisor.graphql
//   frontend/src/features/round-insights/data/ai-advice.ts
//   frontend/src/features/round-insights/data/attribution-facts.ts
//   frontend/src/features/round-insights/components/ai-advice.tsx
// 注意事项:
//   建议内容一律当作纯文本，不解析 Markdown、HTML 或链接；这里限制数量和长度。
//   失败原因只映射到固定文案，不展示任何服务端原文；自动重试最多 1 次，轮询最多 3 分钟。
import { canLocate, parseObservation, type FactObservation } from './attribution-facts.ts';

export const POLL_MS = 3000;
export const POLL_LIMIT_MS = 180_000;
// Server-side generation failures are cached for a minute (riAIFailureTTL).
export const RETRY_MS = 61_000;
export const NETWORK_RETRY_MS = 5000;
export const MAX_AUTO_RETRY = 1;
const MAX_ITEMS = 12;
const MAX_EVIDENCE = 6;

export type AdviceStatus = 'disabled' | 'ineligible' | 'pending' | 'ready' | 'failed';
export type Level = 'high' | 'medium' | 'low';
export type AdviceItem = {
  id: string;
  title: string;
  why: string;
  action: string;
  confidence: Level | null;
  evidence: FactObservation[];
};
export type Advice = {
  status: AdviceStatus;
  reason: string;
  summary: string;
  items: AdviceItem[];
  generatedAt: string | null;
  stale: boolean;
  trimmed: boolean;
};
export type RawAdvice = {
  status?: unknown;
  reason?: unknown;
  summary?: unknown;
  items?: unknown;
  generatedAt?: unknown;
  stale?: unknown;
  trimmed?: unknown;
};

const obj = (v: unknown): Record<string, unknown> | null => (v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null);
const text = (v: unknown, max: number) =>
  typeof v === 'string'
    ? v
        // eslint-disable-next-line no-control-regex
        .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]/g, '')
        .trim()
        .slice(0, max)
    : '';

export function level(v: unknown): Level | null {
  if (typeof v === 'number' && Number.isFinite(v)) return v >= 0.75 ? 'high' : v >= 0.4 ? 'medium' : 'low';
  if (typeof v !== 'string') return null;
  const key = v.toLowerCase();
  if (/^(high|critical|severe|major|h)$/.test(key)) return 'high';
  if (/^(medium|moderate|mid|warning|m)$/.test(key)) return 'medium';
  if (/^(low|minor|info|l)$/.test(key)) return 'low';
  return null;
}

function parseEvidence(raw: unknown): FactObservation[] {
  if (!Array.isArray(raw)) return [];
  return raw.slice(0, MAX_EVIDENCE).flatMap((entry) => {
    const e = parseObservation(entry);
    return e && canLocate(e) ? [e] : [];
  });
}

export function parseAdviceItems(raw: unknown): AdviceItem[] {
  let value = raw;
  if (typeof value === 'string') {
    try {
      value = JSON.parse(value);
    } catch {
      return [];
    }
  }
  if (!Array.isArray(value)) return [];
  return value.slice(0, MAX_ITEMS).flatMap((entry, index) => {
    const v = obj(entry);
    const title = v ? text(v.title, 160) : '';
    if (!v || !title) return [];
    return [
      {
        id: text(v.id, 64) || `item-${index}`,
        title,
        why: text(v.why, 800),
        action: text(v.action, 800),
        confidence: level(v.confidence),
        evidence: parseEvidence(v.evidence),
      },
    ];
  });
}

const statuses: AdviceStatus[] = ['disabled', 'ineligible', 'pending', 'ready', 'failed'];

// An unknown status is treated as a failure so a protocol change never shows raw server text.
export function normalizeAdvice(raw: RawAdvice | null | undefined): Advice {
  if (!raw) return { status: 'disabled', reason: '', summary: '', items: [], generatedAt: null, stale: false, trimmed: false };
  const status = statuses.find((s) => s === raw.status) ?? 'failed';
  return {
    status,
    reason: text(raw.reason, 40),
    summary: text(raw.summary, 1200),
    items: status === 'ready' ? parseAdviceItems(raw.items) : [],
    generatedAt: typeof raw.generatedAt === 'string' ? raw.generatedAt : null,
    stale: raw.stale === true,
    trimmed: raw.trimmed === true,
  };
}

export type NoteKey = 'tooSmall' | 'digestTooLarge' | 'noFindings' | 'unsuccessful' | 'unavailable';
export type AdviceView =
  | { kind: 'hidden' }
  | { kind: 'disabled' }
  | { kind: 'pending' }
  | { kind: 'note'; note: NoteKey }
  | { kind: 'failed' }
  | { kind: 'ready'; summary: string; items: AdviceItem[]; stale: boolean; timedOut: boolean; trimmed: boolean };

export function noteKey(reason: string): NoteKey {
  switch (reason) {
    case 'too_small':
      return 'tooSmall';
    case 'digest_too_large':
      return 'digestTooLarge';
    case 'no_findings':
      return 'noFindings';
    case 'no_successful_requests':
      return 'unsuccessful';
    default:
      return 'unavailable';
  }
}

export type AdviceContext = {
  /** The request has not returned for the first time. */
  loading: boolean;
  /** The request failed after its own retry. */
  error: boolean;
  /** Polling has run for the whole allowed period. */
  timedOut: boolean;
  /** Number of responses with status failed. */
  failedAttempts: number;
};

export function adviceView(advice: Advice | undefined, ctx: AdviceContext): AdviceView {
  if (ctx.error) return { kind: 'failed' };
  if (!advice) return !ctx.loading ? { kind: 'hidden' } : ctx.timedOut ? { kind: 'failed' } : { kind: 'pending' };
  switch (advice.status) {
    case 'disabled':
      return { kind: 'disabled' };
    case 'ineligible': {
      const note = noteKey(advice.reason);
      return note === 'unavailable' ? { kind: 'failed' } : { kind: 'note', note };
    }
    case 'pending':
      return ctx.timedOut ? { kind: 'failed' } : { kind: 'pending' };
    case 'ready':
      if (!advice.summary && !advice.items.length) return { kind: 'failed' };
      return { kind: 'ready', summary: advice.summary, items: advice.items, stale: advice.stale, timedOut: ctx.timedOut, trimmed: advice.trimmed };
    default:
      // The first failure is retried quietly, so keep showing progress meanwhile.
      return ctx.failedAttempts <= MAX_AUTO_RETRY && !ctx.timedOut ? { kind: 'pending' } : { kind: 'failed' };
  }
}

export function nextPollDelay(advice: Advice | undefined, elapsedMs: number, failedAttempts: number): number | false {
  if (!advice) return false;
  if (advice.status === 'pending' || (advice.status === 'ready' && advice.stale)) return elapsedMs < POLL_LIMIT_MS ? POLL_MS : false;
  if (advice.status === 'failed') return failedAttempts <= MAX_AUTO_RETRY && elapsedMs + RETRY_MS < POLL_LIMIT_MS ? RETRY_MS : false;
  return false;
}

export const adviceLanguage = (language: string) => (language.toLowerCase().startsWith('zh') ? 'zh-CN' : 'en');
