// 职责: 轮次诊断 GraphQL 返回值的 zod schema 和类型。
// 关联文件:
//   internal/server/gql/round_insight.graphql
//   frontend/src/features/round-insights/data/round-insights.ts
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   可空数字（durationMs、firstTokenMs、各类 Token、cost、wallTimeMs 等）为 null 表示“未知”，必须原样保留，不能在 schema 层默认成 0。
//   时间字段保持 ISO 字符串，由展示层格式化。
import { z } from 'zod';

// Keep only navigation and filter IDs in the URL, never the user's search text or prompt.
export const insightSearch = z.object({
  evidenceStep: z.number().int().positive().optional().catch(undefined),
  evidencePosition: z.number().int().positive().max(8192).optional().catch(undefined),
  session: z.string().optional().catch(undefined),
  group: z.enum(['user', 'agent']).optional().catch(undefined),
  ranking: z.boolean().optional().catch(undefined),
  range: z.enum(['last24h', 'last7d', 'last30d']).optional().catch(undefined),
  member: z.string().optional().catch(undefined),
  client: z.enum(['codex', 'harness', 'claude-code', 'opencode', 'other']).optional().catch(undefined),
  models: z.array(z.string()).optional().catch(undefined),
  rankBy: z.enum(['duration', 'tokens', 'anomalies']).optional().catch(undefined),
});

export const failureCountSchema = z.object({
  layer: z.string(),
  class: z.string(),
  confidence: z.string(),
  count: z.number(),
});

export const coverageSchema = z.object({
  callCount: z.number(),
  callsWithUsage: z.number(),
  callsWithLatency: z.number(),
  truncated: z.boolean(),
});

export const summarySchema = z.object({
  roundCount: z.number(),
  callCount: z.number(),
  durationP50Ms: z.number(),
  durationP95Ms: z.number(),
  modelMs: z.number(),
  gapMs: z.number(),
  longGapMs: z.number(),
  inputTokens: z.number(),
  cachedTokens: z.number(),
  outputTokens: z.number(),
  tokensPerRoundMedian: z.number(),
  anomalyRoundCount: z.number(),
  anomalyEventCount: z.number(),
  canceledCalls: z.number(),
  completedRounds: z.number(),
  runningRounds: z.number(),
  recoveredRounds: z.number(),
  partialRounds: z.number(),
  failedRounds: z.number(),
  canceledRounds: z.number(),
  failures: z.array(failureCountSchema),
  coverage: coverageSchema,
});

export const roundInsightSchema = z.object({
  id: z.string(),
  status: z.enum(['completed', 'running', 'recovered', 'partial', 'failed', 'canceled']),
  canceledCalls: z.number(),
  estimated: z.boolean(),
  traceGUID: z.string(),
  traceID: z.string(),
  threadID: z.string().nullable(),
  userID: z.string().nullable(),
  startedAt: z.string(),
  endedAt: z.string(),
  durationMs: z.number(),
  callCount: z.number(),
  modelMs: z.number(),
  firstTokenMs: z.number(),
  gapMs: z.number(),
  longGapMs: z.number(),
  failedCalls: z.number(),
  retryCount: z.number(),
  inputTokens: z.number(),
  cachedTokens: z.number(),
  outputTokens: z.number(),
  unknownUsageCalls: z.number(),
  totalCost: z.number().nullable(),
  models: z.array(z.string()),
  failures: z.array(failureCountSchema),
  failedMs: z.number(),
  firstUserQuery: z.string().nullable(),
});

export const roundSnapshotIndexSchema = z.object({
  rounds: z.array(
    z.object({
      roundID: z.string(),
      requestID: z.string(),
      startedAt: z.string(),
      stepCount: z.number().int().positive(),
    })
  ),
  truncated: z.boolean(),
});

export const roundSessionSchema = z.object({
  key: z.string(),
  client: z.string(),
  auxiliary: z.boolean(),
  parentKey: z.string().nullable(),
  parentRoundID: z.string().nullable(),
  taskName: z.string().nullable(),
  startedAt: z.string(),
  endedAt: z.string(),
  durationMs: z.number(),
  userID: z.string().nullable(),
  firstUserQuery: z.string().nullable(),
  threadID: z.string().nullable().default(null),
  title: z.string().nullable().default(null),
  titlePending: z.boolean().default(false),
  summary: summarySchema,
  rounds: z.array(roundInsightSchema).default([]),
});

export const roundInsightsResultSchema = z.object({
  summary: summarySchema,
  rounds: z.array(roundInsightSchema).default([]),
  sessions: z.array(roundSessionSchema).default([]),
  sessionsTruncated: z.boolean().default(false),
  oversizedTraces: z.number().int().nonnegative().default(0),
  modelOptions: z.array(z.object({ modelID: z.string(), callCount: z.number().int().nonnegative() })),
});

export const roundFailureSchema = z.object({
  layer: z.string(),
  class: z.string(),
  statusCode: z.number().nullable(),
  message: z.string().nullable(),
});

export const roundAttemptSchema = z.object({
  number: z.number(),
  status: z.string(),
  channelID: z.string().nullable(),
  statusCode: z.number().nullable(),
  durationMs: z.number().nullable(),
  firstTokenMs: z.number().nullable(),
  failure: roundFailureSchema.nullable(),
});

export const roundToolCallSchema = z.object({
  name: z.string(),
  category: z.string().nullable(),
  outcome: z.string(),
  confidence: z.string(),
  exitCode: z.number().nullable(),
  wallTimeMs: z.number().nullable(),
  resultChars: z.number(),
  failureClass: z.string().nullable(),
});

export const roundToolDiagnosticSchema = z.object({
  description: z.string().nullable(),
  command: z.string().nullable(),
  errorExcerpt: z.string().nullable(),
  output: z.string().nullable(),
  truncated: z.boolean(),
});

export type RoundToolDiagnostic = z.infer<typeof roundToolDiagnosticSchema>;

export const roundCallSchema = z.object({
  requestID: z.string(),
  seq: z.number(),
  startedAt: z.string(),
  endedAt: z.string(),
  durationMs: z.number().nullable(),
  firstTokenMs: z.number().nullable(),
  gapBeforeMs: z.number().nullable(),
  status: z.string(),
  modelID: z.string(),
  stream: z.boolean(),
  inputTokens: z.number().nullable(),
  cachedTokens: z.number().nullable(),
  outputTokens: z.number().nullable(),
  reasoningTokens: z.number().nullable(),
  cost: z.number().nullable(),
  attempts: z.array(roundAttemptSchema),
  failure: roundFailureSchema.nullable(),
  tools: z.array(roundToolCallSchema),
});

export const roundToolStatSchema = z.object({
  name: z.string(),
  calls: z.number(),
  certainFailures: z.number(),
  inferredFailures: z.number(),
  unknown: z.number(),
  running: z.number(),
  wallTimeMs: z.number().nullable(),
});

export const roundInsightDetailSchema = z.object({
  round: roundInsightSchema,
  calls: z.array(roundCallSchema),
  toolStats: z.array(roundToolStatSchema),
  toolAttribution: z.boolean(),
  toolsAvailable: z.boolean(),
});

export type RoundFailureCount = z.infer<typeof failureCountSchema>;
export type RoundInsightSummary = z.infer<typeof summarySchema>;
export type RoundInsight = z.infer<typeof roundInsightSchema>;
export type RoundSession = z.infer<typeof roundSessionSchema>;
export type RoundInsightsResult = z.infer<typeof roundInsightsResultSchema>;
export type RoundFailure = z.infer<typeof roundFailureSchema>;
export type RoundAttempt = z.infer<typeof roundAttemptSchema>;
export type RoundToolCall = z.infer<typeof roundToolCallSchema>;
export type RoundCall = z.infer<typeof roundCallSchema>;
export type RoundToolStat = z.infer<typeof roundToolStatSchema>;
export type RoundInsightDetail = z.infer<typeof roundInsightDetailSchema>;

export type RoundInsightsSort = 'duration' | 'tokens' | 'anomalies';
