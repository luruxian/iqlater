// 职责: 查询公司本月费用汇总。
// 关联文件:
//   internal/server/gql/project_budget.graphql
//   frontend/src/features/projects/data/company-month-costs-rows.ts
//   frontend/src/features/projects/components/company-month-costs.tsx
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
import { useQuery } from '@tanstack/react-query';
import { z } from 'zod';
import { graphqlRequest } from '@/gql/graphql';

const companyMonthCostsSchema = z.object({
  lines: z.array(z.object({ kind: z.string(), cost: z.number(), unpricedCount: z.number() })),
  totalCost: z.number(),
  unpricedCount: z.number(),
});

const COMPANY_MONTH_COSTS_QUERY = `
  query CompanyMonthCosts {
    companyMonthCosts {
      lines { kind cost unpricedCount }
      totalCost
      unpricedCount
    }
  }
`;

export function useCompanyMonthCosts({ enabled }: { enabled: boolean }) {
  return useQuery({
    queryKey: ['companyMonthCosts'],
    enabled,
    queryFn: async () => {
      const data = await graphqlRequest<{ companyMonthCosts: unknown }>(COMPANY_MONTH_COSTS_QUERY);
      return companyMonthCostsSchema.parse(data.companyMonthCosts);
    },
  });
}
