// 职责: 查询会话内逐次调用的上下文大小，并整理成增长摘要。
// 关联文件:
//   frontend/src/features/threads/data/context-growth-summary.ts
//   frontend/src/features/threads/components/context-growth-panel.tsx
//   internal/server/gql/axonhub.graphql
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   Token 字段为 null 表示该次调用没有用量记录，必须原样保留为未知。

import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { graphqlRequest } from '@/gql/graphql';
import { useSelectedProjectId } from '@/stores/projectStore';
import { summarizeContextGrowth, type ContextGrowthSummary } from './context-growth-summary';

const THREAD_CONTEXT_GROWTH_QUERY = `
  query GetThreadContextGrowth($id: ID!) {
    node(id: $id) {
      ... on Thread {
        contextGrowth {
          truncated
          calls {
            requestID
            traceID
            traceKind
            createdAt
            modelID
            format
            status
            inputTokens
            cachedTokens
            cacheWriteTokens
            outputTokens
          }
        }
      }
    }
  }
`;

const contextCallSchema = z.object({
  requestID: z.string(),
  traceID: z.string().nullable(),
  traceKind: z.enum(['user', 'auxiliary']).nullable(),
  createdAt: z.string(),
  modelID: z.string(),
  format: z.string(),
  status: z.string(),
  inputTokens: z.number().nullable(),
  cachedTokens: z.number().nullable(),
  cacheWriteTokens: z.number().nullable(),
  outputTokens: z.number().nullable(),
});

const contextGrowthSchema = z.object({
  truncated: z.boolean(),
  calls: z.array(contextCallSchema),
});

export type ThreadContextGrowth = ContextGrowthSummary & { truncated: boolean };

export function useThreadContextGrowth(threadId: string) {
  const selectedProjectId = useSelectedProjectId();

  return useQuery<ThreadContextGrowth>({
    queryKey: ['thread-context-growth', threadId, selectedProjectId],
    queryFn: async () => {
      const headers = selectedProjectId ? { 'X-Project-ID': selectedProjectId } : undefined;
      const data = await graphqlRequest<{ node?: { contextGrowth?: unknown } | null }>(
        THREAD_CONTEXT_GROWTH_QUERY,
        { id: threadId },
        headers
      );
      const growth = contextGrowthSchema.parse(data?.node?.contextGrowth ?? { truncated: false, calls: [] });
      return { ...summarizeContextGrowth(growth.calls), truncated: growth.truncated };
    },
    enabled: !!threadId,
  });
}
