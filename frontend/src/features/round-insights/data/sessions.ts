// 职责: 从服务端摘要生成会话展示数据，并按会话和成员检索排序。
// 关联文件:
//   frontend/src/features/round-insights/data/schema.ts
//   frontend/src/features/round-insights/components/session-analysis.tsx
import type { RoundSession } from './schema';

export const sessionSorts = ['recent', 'duration', 'tokens', 'rounds', 'anomalies'] as const;
export type SessionSort = (typeof sessionSorts)[number];
export const sessionGroups = ['user', 'agent'] as const;
export type SessionGroup = (typeof sessionGroups)[number];

export function describeSession(session: RoundSession, members: Map<string, string> | null) {
  const { summary, userID: user, endedAt: latest } = session;
  const member = user ? members?.get(user) : undefined;
  const group: SessionGroup = session.auxiliary ? 'agent' : 'user';
  const question = (session.auxiliary ? '' : session.firstUserQuery?.trim()) || '';
  const title = (session.auxiliary ? session.taskName : session.title)?.trim() || question;
  return {
    session,
    group,
    title,
    question,
    member,
    latest,
    recent: Date.parse(latest) || 0,
    duration: session.durationMs,
    tokens: summary.coverage.callsWithUsage ? summary.inputTokens + summary.outputTokens : -1,
    rounds: summary.roundCount,
    anomalies: summary.anomalyRoundCount,
  };
}
export type SessionRow = ReturnType<typeof describeSession>;

/** Threads among the visible rows whose title the server should look for. */
export function pendingTitleIDs(rows: SessionRow[]) {
  const ids = rows.flatMap(({ session: s }) => (s.titlePending && !s.auxiliary && s.threadID ? [s.threadID] : []));
  return [...new Set(ids)];
}

export function sessionCoverage(rows: SessionRow[]) {
  const coverage = { callCount: 0, callsWithUsage: 0, callsWithLatency: 0, truncated: false };
  for (const {
    session: {
      summary: { coverage: item },
    },
  } of rows) {
    coverage.callCount += item.callCount;
    coverage.callsWithUsage += item.callsWithUsage;
    coverage.callsWithLatency += item.callsWithLatency;
    coverage.truncated ||= item.truncated;
  }
  return coverage;
}

/** Sessions the server left out because one record alone holds too many calls. */
export function oversizedCount(result?: { oversizedTraces: number }): number {
  return result?.oversizedTraces ?? 0;
}

// Never guess a missing or filtered round by timestamp. Keep such tasks at the session level.
export function linkedTasks(rows: SessionRow[], parent?: RoundSession) {
  const byRound = new Map<string, SessionRow[]>();
  const unplaced: SessionRow[] = [];
  if (parent) {
    const ids = new Set(parent.rounds.map((r) => r.id));
    for (const row of rows) {
      if (!row.session.auxiliary || row.session.parentKey !== parent.key || row.session.key === parent.key) continue;
      const id = row.session.parentRoundID;
      if (id && ids.has(id)) {
        if (!byRound.has(id)) byRound.set(id, []);
        byRound.get(id)?.push(row);
      } else unplaced.push(row);
    }
  }
  return { byRound, unplaced };
}

export function findSessions(rows: SessionRow[], search: string, sort: SessionSort) {
  const needle = search.trim().toLowerCase();
  return rows
    .filter(
      ({ title, question, member, session }) =>
        !needle || [title, question, member, session.key, session.client].some((v) => v?.toLowerCase().includes(needle))
    )
    .sort((a, b) => b[sort] - a[sort] || b.recent - a.recent);
}
