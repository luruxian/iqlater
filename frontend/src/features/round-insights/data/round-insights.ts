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
//   roundInsight 的参数使用 RoundInsight.id（Trace 的 GUID），与 /project/traces/$traceId 的路由参数一致。
//   查询只取后端已给出的字段，不请求任何消息正文。

import { useQuery } from '@tanstack/react-query';
import { graphqlRequest } from '@/gql/graphql';
import { useSelectedProjectId } from '@/stores/projectStore';
import {
  roundInsightDetailSchema,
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

const ROUND_INSIGHTS_QUERY = `
  query GetRoundInsights($input: RoundInsightsInput!) {
    roundInsights(input: $input) {
      summary {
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
        failures {${FAILURE_COUNT_FIELDS}}
        coverage {
          callCount
          callsWithUsage
          callsWithLatency
          truncated
        }
      }
      rounds {${ROUND_FIELDS}}
    }
  }
`;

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

export interface RoundInsightsFilters {
  startTime: string;
  endTime: string;
  userID?: string;
  modelID?: string;
  sort: RoundInsightsSort;
  limit?: number;
}

export function useRoundInsights(filters: RoundInsightsFilters) {
  const selectedProjectId = useSelectedProjectId();

  return useQuery<RoundInsightsResult>({
    queryKey: ['round-insights', selectedProjectId, filters],
    queryFn: async () => {
      const headers = selectedProjectId ? { 'X-Project-ID': selectedProjectId } : undefined;
      const input = {
        startTime: filters.startTime,
        endTime: filters.endTime,
        sort: filters.sort,
        limit: filters.limit,
        ...(filters.userID ? { userID: filters.userID } : {}),
        ...(filters.modelID ? { modelID: filters.modelID } : {}),
      };
      const data = await graphqlRequest<{ roundInsights: unknown }>(ROUND_INSIGHTS_QUERY, { input }, headers);
      return roundInsightsResultSchema.parse(data?.roundInsights);
    },
    enabled: !!selectedProjectId,
  });
}

export function useRoundInsight(traceID: string) {
  const selectedProjectId = useSelectedProjectId();

  // 返回 null 表示后端找不到这一轮（不是错误），页面显示“未找到”。
  return useQuery<RoundInsightDetail | null>({
    queryKey: ['round-insight', selectedProjectId, traceID],
    queryFn: async () => {
      const headers = selectedProjectId ? { 'X-Project-ID': selectedProjectId } : undefined;
      const data = await graphqlRequest<{ roundInsight: unknown }>(ROUND_INSIGHT_QUERY, { traceID }, headers);
      return data?.roundInsight ? roundInsightDetailSchema.parse(data.roundInsight) : null;
    },
    enabled: !!selectedProjectId && !!traceID,
  });
}
