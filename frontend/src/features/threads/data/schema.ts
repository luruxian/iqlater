import { z } from 'zod';
import { pageInfoSchema } from '@/gql/pagination';
import { traceConnectionSchema, traceStatusSchema, usageMetadataSchema } from '@/features/traces/data/schema';

const projectSchema = z
  .object({
    id: z.string(),
    name: z.string().nullable().optional(),
  })
  .nullable()
  .optional();

const threadTracesSummarySchema = z
  .object({
    totalCount: z.number().nullable().optional(),
  })
  .nullable()
  .optional();

export const threadSchema = z.object({
  id: z.string(),
  threadID: z.string(),
  createdAt: z.coerce.date(),
  updatedAt: z.coerce.date(),
  project: projectSchema,
  tracesSummary: threadTracesSummarySchema,
  firstUserQuery: z.string().nullable().optional(),
  usageMetadata: usageMetadataSchema,
  status: traceStatusSchema.optional().default('active'),
  archivedTracesCount: z.number().optional().default(0),
  userTurnCount: z.number().optional().default(0),
  totalTokens: z.number().optional().default(0),
  totalCost: z.number().optional().default(0),
  unpricedCallCount: z.number().optional().default(0),
  costPerTurn: z.number().optional().default(0),
  tokensPerTurn: z.number().optional().default(0),
  highConsumption: z.enum(['none', 'cost', 'tokens', 'both']).optional().default('none'),
  usageRefreshedAt: z.coerce.date().nullable().optional(),
});

export type Thread = z.infer<typeof threadSchema>;

export const threadConnectionSchema = z.object({
  edges: z.array(
    z.object({
      node: threadSchema,
      cursor: z.string(),
    })
  ),
  pageInfo: pageInfoSchema,
  totalCount: z.number(),
});

export type ThreadConnection = z.infer<typeof threadConnectionSchema>;

export const threadDetailSchema = threadSchema.extend({
  tracesConnection: traceConnectionSchema.optional(),
});

export type ThreadDetail = z.infer<typeof threadDetailSchema>;

export const threadConsumptionRuleSchema = z.object({
  enabled: z.boolean(),
  windowDays: z.number(),
  windowClipped: z.boolean(),
  topPercent: z.number(),
  minTurns: z.number(),
  minCostPerTurn: z.number(),
  minTokensPerTurn: z.number(),
  thresholdsReady: z.boolean(),
  insufficientSample: z.boolean(),
  sampleSize: z.number(),
  costPerTurnThreshold: z.number().nullable().optional(),
  tokensPerTurnThreshold: z.number().nullable().optional(),
});

export type ThreadConsumptionRule = z.infer<typeof threadConsumptionRuleSchema>;
