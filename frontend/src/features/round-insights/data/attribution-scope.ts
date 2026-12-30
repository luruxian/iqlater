// 职责: 决定会话归因的统计范围参数、范围差异说明、用量和价格缺失提示，以及请求全部未成功时的说明范围。
// 关联文件:
//   frontend/src/features/round-insights/data/token-attribution.ts
//   frontend/src/features/round-insights/components/attribution-view.tsx
//   frontend/src/features/round-insights/components/token-attribution.tsx
// 注意事项: 只有“当前筛选范围”才向服务端传 since/until；整个会话不传。用量计数只在分析完成后才有可比性。

export type AttributionScope = 'filter' | 'session';
export type AttributionRange = { since: string; until: string };

export function scopeRange(scope: AttributionScope, range?: AttributionRange): AttributionRange | undefined {
  return scope === 'filter' && range ? range : undefined;
}

type WindowCounts = { rounds: number; calls: number };
type SessionCounts = { sessionRounds: number; sessionTotal: number };

// The summary cards above the analysis follow the page's time filter. Say so when that is not the whole session.
export function scopeNote(windowCounts: WindowCounts | undefined, session: SessionCounts | undefined) {
  if (!windowCounts || !session) return null;
  if (!(session.sessionRounds > 0) || windowCounts.rounds === session.sessionRounds) return null;
  return {
    windowRounds: windowCounts.rounds,
    windowCalls: windowCounts.calls,
    sessionRounds: session.sessionRounds,
    sessionCalls: session.sessionTotal,
  };
}

type Coverage = { total: number; measured: number; covered: number; priced: number; inputCost: number | null };

export function coverageNotes(data: Coverage, ready: boolean) {
  return {
    // Counts cover the processed prefix only, so compare them after the scan finishes.
    missingUsage: ready && data.total > 0 && data.measured < data.total ? { measured: data.measured, total: data.total } : null,
    missingPrice: data.covered > 0 && (data.inputCost == null || data.priced === 0),
  };
}

type Outcome = { total: number; failed: number; canceled: number; measured: number; sessionTotal: number };

/**
 * Names the scope whose requests all failed or were canceled without usage. Null when attribution is missing for
 * another reason.
 */
export function unsuccessfulScope(data: Outcome, mode: string): 'session' | 'filter' | 'round' | null {
  if (!data.total || data.measured || data.failed + data.canceled !== data.total) return null;
  if (mode !== 'session') return 'round';
  return data.total < data.sessionTotal ? 'filter' : 'session';
}
