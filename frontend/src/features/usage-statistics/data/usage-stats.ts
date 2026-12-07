import { useQuery } from '@tanstack/react-query';
import { graphqlRequest } from '@/gql/graphql';
import { useSelectedProjectId } from '@/stores/projectStore';
import { z } from 'zod';
import { usageStatsByUserSchema } from '@/features/dashboard/data/dashboard';

// 用量统计页额外读取失败与重试次数；仪表盘图表共用的基础 schema 不含这两个字段。
const memberUsageStatsSchema = usageStatsByUserSchema.extend({
  failedCount: z.number(),
  retryCount: z.number(),
});

export type MemberUsageStats = z.infer<typeof memberUsageStatsSchema>;

const USAGE_STATS_BY_USER_QUERY = `
  query GetUsageStatsByUser($timeWindow: String) {
    usageStatsByUser(timeWindow: $timeWindow) {
      userId
      userName
      requestCount
      totalTokens
      totalCost
      failedCount
      retryCount
    }
  }
`;

export function useUsageStatsByUser(timeWindow?: string) {
  const selectedProjectId = useSelectedProjectId();

  return useQuery({
    queryKey: ['usageStatsByUser', timeWindow, selectedProjectId],
    queryFn: async () => {
      const headers = selectedProjectId ? { 'X-Project-ID': selectedProjectId } : undefined;
      const data = await graphqlRequest<{ usageStatsByUser: MemberUsageStats[] }>(
        USAGE_STATS_BY_USER_QUERY,
        { timeWindow },
        headers
      );
      return data.usageStatsByUser.map((item) => memberUsageStatsSchema.parse(item));
    },
    enabled: !!selectedProjectId,
    refetchInterval: 60000,
    placeholderData: (previousData) => previousData,
  });
}

