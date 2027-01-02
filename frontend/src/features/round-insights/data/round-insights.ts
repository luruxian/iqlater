// 职责: 轮次诊断的 GraphQL 查询文档和 React Query hooks（概览与单轮详情）。
// 关联文件:
//   internal/server/gql/round_insight.graphql
//   frontend/src/features/round-insights/data/schema.ts
//   frontend/src/features/round-insights/index.tsx
//   frontend/src/features/round-insights/components/round-detail-page.tsx
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   项目级页面，请求必须带 X-Project-ID。
//   roundInsight 的参数使用 RoundInsight.id，可为 Trace 或分段首个请求的 GUID。
//   补标题的 mutation 可能等待模型几十秒，只更新缓存里的标题，不重新拉取列表。
//   首页只读取会话摘要；仅选中会话与全局排行请求轮次。禁止请求原始消息正文。
import { useEffect, useRef } from 'react';
import { z } from 'zod';
import { hashKey, useQuery, useQueryClient } from '@tanstack/react-query';
import { graphqlRequest } from '@/gql/graphql';
import { useSelectedProjectId } from '@/stores/projectStore';
import {
  roundInsightDetailSchema,
  roundSnapshotIndexSchema,
  roundToolDiagnosticSchema,
  roundInsightsResultSchema,
  type RoundInsightDetail,
  type RoundInsightsResult,
  type RoundInsightsSort,
} from './schema';

const FAILURE_COUNT_FIELDS = `
  layer
  class
  confidence
  count
`;

const ROUND_FIELDS = `
  id
  status
  canceledCalls
  estimated
  traceGUID
  traceID
  threadID
  userID
  startedAt
  endedAt
  durationMs
  callCount
  modelMs
  firstTokenMs
  gapMs
  longGapMs
  failedCalls
  retryCount
  inputTokens
  cachedTokens
  outputTokens
  unknownUsageCalls
  totalCost
  models
  failedMs
  firstUserQuery
  failures {${FAILURE_COUNT_FIELDS}}
`;

const FAILURE_FIELDS = `
  layer
  class
  statusCode
  message
`;

const SUMMARY_FIELDS = `
        roundCount
        callCount
        durationP50Ms
        durationP95Ms
        modelMs
        gapMs
        longGapMs
        inputTokens
        cachedTokens
        outputTokens
        tokensPerRoundMedian
        anomalyRoundCount
        anomalyEventCount
        canceledCalls
        completedRounds
        runningRounds
        recoveredRounds
        partialRounds
        failedRounds
        canceledRounds
        failures {${FAILURE_COUNT_FIELDS}}
        coverage {
          callCount
          callsWithUsage
          callsWithLatency
          truncated
        }
`;

// Keep the homepage selection free of both root and nested rounds even for
// servers which inspect the selection set before applying GraphQL directives.
function listQuery(sessions: boolean, selected: boolean) {
  const fields = sessions
    ? `sessionsTruncated
       sessions {
         key client auxiliary parentKey parentRoundID taskName
         startedAt endedAt durationMs userID firstUserQuery threadID title titlePending
         summary {${SUMMARY_FIELDS}}
         ${selected ? `rounds {${ROUND_FIELDS}}` : ''}
       }`
    : `rounds {${ROUND_FIELDS}}`;
  return `query GetRoundInsights($input: RoundInsightsInput!) {
    roundInsights(input: $input) {
      summary {${SUMMARY_FIELDS}}
      ${fields}
      oversizedTraces
      modelOptions { modelID callCount }
    }
  }`;
}

const ROUND_INSIGHT_QUERY = `
  query GetRoundInsight($traceID: ID!) {
    roundInsight(traceID: $traceID) {
      round {${ROUND_FIELDS}}
      calls {
        requestID
        seq
        startedAt
        endedAt
        durationMs
        firstTokenMs
        gapBeforeMs
        status
        modelID
        stream
        inputTokens
        cachedTokens
        outputTokens
        reasoningTokens
        cost
        attempts {
          number
          status
          channelID
          statusCode
          durationMs
          firstTokenMs
          failure {${FAILURE_FIELDS}}
        }
        failure {${FAILURE_FIELDS}}
        tools {
          name
          category
          outcome
          confidence
          exitCode
          wallTimeMs
          resultChars
          failureClass
        }
      }
      toolStats {
        name
        calls
        certainFailures
        inferredFailures
        unknown
        running
        wallTimeMs
      }
      toolAttribution
      toolsAvailable
    }
  }
`;

// The diagnostic is not part of the query cache. Only a mounted disclosure requests it.
export async function fetchToolDiagnostic(projectID: string, traceID: string, requestID: string, toolIndex: number, signal: AbortSignal) {
  const data = await graphqlRequest<{ roundToolDiagnostic: unknown }>(
    `query GetRoundToolDiagnostic($traceID: ID!, $requestID: ID!, $toolIndex: Int!) {
       roundToolDiagnostic(traceID: $traceID, requestID: $requestID, toolIndex: $toolIndex) {
         description command errorExcerpt output truncated
       }
     }`,
    { traceID, requestID, toolIndex },
    { 'X-Project-ID': projectID, 'Cache-Control': 'no-store' },
    { signal }
  );
  return data?.roundToolDiagnostic ? roundToolDiagnosticSchema.parse(data.roundToolDiagnostic) : null;
}

export interface RoundInsightsFilters {
  sessions: boolean;
  sessionKey?: string;
  startTime: string;
  endTime: string;
  userID?: string;
  modelID?: string;
  modelIDs?: string[];
  client?: string;
  sort: RoundInsightsSort;
  limit?: number;
}

export function useRoundInsights(filters: RoundInsightsFilters) {
  const selectedProjectId = useSelectedProjectId();

  return useQuery<RoundInsightsResult>({
    queryKey: ['round-insights', selectedProjectId, filters],
    staleTime: 30_000,
    refetchOnWindowFocus: false,
    // While drilling into a row, keep its totals visible. Never carry data across
    // a project/filter change or display a sibling session's rounds.
    placeholderData: (previous, query) => {
      if (!filters.sessions || !filters.sessionKey || !previous || !query) return undefined;
      const [, project, scope] = query.queryKey as [string, string, RoundInsightsFilters];
      if (
        project !== selectedProjectId ||
        hashKey([{ ...scope, sessionKey: undefined }]) !== hashKey([{ ...filters, sessionKey: undefined }])
      )
        return undefined;
      if (!previous.sessions.some((session) => session.key === filters.sessionKey)) return undefined;
      return { ...previous, sessions: previous.sessions.map((session) => ({ ...session, rounds: [] })) };
    },
    queryFn: async ({ signal }) => {
      const headers = selectedProjectId ? { 'X-Project-ID': selectedProjectId } : undefined;
      const sessionKey = filters.sessions ? filters.sessionKey : undefined;
      const input = {
        startTime: filters.startTime,
        endTime: filters.endTime,
        sort: filters.sort,
        limit: filters.limit,
        ...(sessionKey ? { sessionKey } : {}),
        ...(filters.userID ? { userID: filters.userID } : {}),
        ...(filters.client ? { client: filters.client } : {}),
        ...(filters.modelIDs?.length ? { modelIDs: filters.modelIDs } : filters.modelID ? { modelID: filters.modelID } : {}),
      };
      const data = await graphqlRequest<{ roundInsights: unknown }>(listQuery(filters.sessions, !!sessionKey), { input }, headers, {
        signal,
      });
      return roundInsightsResultSchema.parse(data?.roundInsights);
    },
    enabled: !!selectedProjectId,
  });
}

const refreshedTitlesSchema = z.array(z.object({ threadID: z.string(), title: z.string() }));

/**
 * Asks the server for missing or outdated titles and patches them into the cached lists.
 * Each thread is asked once while the page is open. Failures are silent: the row keeps its opening question.
 */
export function useRefreshSessionTitles(threadIDs: string[]) {
  const project = useSelectedProjectId();
  const client = useQueryClient();
  const asked = useRef(new Set<string>());
  const key = threadIDs.join(',');

  useEffect(() => {
    if (!project) return;
    const ids = key.split(',').filter((id) => id && !asked.current.has(`${project}:${id}`));
    if (!ids.length) return;
    ids.forEach((id) => asked.current.add(`${project}:${id}`));
    graphqlRequest<{ refreshSessionTitles: unknown }>(
      `mutation RefreshSessionTitles($threadIDs: [ID!]!) {
        refreshSessionTitles(threadIDs: $threadIDs) { threadID title }
      }`,
      { threadIDs: ids },
      { 'X-Project-ID': project }
    )
      .then((data) => {
        const titles = new Map(refreshedTitlesSchema.parse(data?.refreshSessionTitles).map((item) => [item.threadID, item.title]));
        if (!titles.size) return;
        client.setQueriesData<RoundInsightsResult>(
          { queryKey: ['round-insights', project] },
          (old) =>
            old && {
              ...old,
              sessions: old.sessions.map((session) => {
                const title = session.threadID && !session.auxiliary ? titles.get(session.threadID) : undefined;
                return title ? { ...session, title, titlePending: false } : session;
              }),
            }
        );
      })
      .catch(() => undefined);
  }, [client, key, project]);
}

export function useSessionSnapshots(roundID: string) {
  const project = useSelectedProjectId();
  return useQuery({
    queryKey: ['round-snapshots', project, roundID],
    enabled: !!project && !!roundID,
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      const result = await graphqlRequest<{ roundSessionSnapshots: unknown }>(
        `query RoundSessionSnapshots($roundID: ID!) {
          roundSessionSnapshots(roundID: $roundID) { truncated rounds { roundID requestID startedAt stepCount } }
        }`,
        { roundID },
        { 'X-Project-ID': project!, 'Cache-Control': 'no-store' },
        { signal }
      );
      return roundSnapshotIndexSchema.nullable().parse(result?.roundSessionSnapshots);
    },
  });
}

export function useRoundInsight(traceID: string, snapshotRequest?: string) {
  const selectedProjectId = useSelectedProjectId();

  // 返回 null 表示后端找不到这一轮（不是错误），页面显示“未找到”。
  return useQuery<RoundInsightDetail | null>({
    queryKey: snapshotRequest
      ? ['round-insight', selectedProjectId, traceID, snapshotRequest]
      : ['round-insight', selectedProjectId, traceID],
    staleTime: snapshotRequest ? 0 : 15_000,
    refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      const headers = selectedProjectId ? { 'X-Project-ID': selectedProjectId } : undefined;
      const data = await graphqlRequest<{ roundInsight: unknown }>(ROUND_INSIGHT_QUERY, { traceID }, headers, { signal });
      return data?.roundInsight ? roundInsightDetailSchema.parse(data.roundInsight) : null;
    },
    enabled: !!selectedProjectId && !!traceID,
  });
}
