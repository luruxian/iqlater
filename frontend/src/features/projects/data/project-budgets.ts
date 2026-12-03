// 职责: 部门月预算与手动暂停的 GraphQL 查询与变更 hooks。
// 关联文件:
//   frontend/src/features/projects/data/project-budget-display.ts
//   frontend/src/features/usage-statistics/data/member-budgets.ts
//   frontend/src/locales/en/projects.json
//   frontend/src/locales/zh-CN/projects.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   currentProjectBudget 依赖 X-Project-ID；非部门负责人/公司管理员会收到 FORBIDDEN，
//   此时返回 null 而不是报错，调用方据此隐藏横幅。

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { z } from 'zod';
import { graphqlRequest, GraphQLRequestError } from '@/gql/graphql';
import { useSelectedProjectId } from '@/stores/projectStore';

export const projectBudgetSchema = z.object({
  projectID: z.string(),
  projectName: z.string(),
  monthlyBudget: z.number().nullable(),
  warnPercent: z.number(),
  monthSpent: z.number(),
  monthUnpricedCount: z.number(),
  suspended: z.boolean(),
  suspendedAt: z.string().nullable().optional(),
  level: z.enum(['none', 'normal', 'warning', 'exceeded']),
});

export type ProjectBudget = z.infer<typeof projectBudgetSchema>;

const BUDGET_FIELDS = `
  projectID
  projectName
  monthlyBudget
  warnPercent
  monthSpent
  monthUnpricedCount
  suspended
  suspendedAt
  level
`;

const PROJECT_BUDGETS_QUERY = `
  query ProjectBudgets {
    projectBudgets {
      ${BUDGET_FIELDS}
    }
  }
`;

const CURRENT_PROJECT_BUDGET_QUERY = `
  query CurrentProjectBudget {
    currentProjectBudget {
      ${BUDGET_FIELDS}
    }
  }
`;

const UPDATE_PROJECT_BUDGET_MUTATION = `
  mutation UpdateProjectBudget($projectID: ID!, $monthlyBudget: Float, $warnPercent: Int) {
    updateProjectBudget(projectID: $projectID, monthlyBudget: $monthlyBudget, warnPercent: $warnPercent)
  }
`;

const SET_PROJECT_SPEND_SUSPENDED_MUTATION = `
  mutation SetProjectSpendSuspended($projectID: ID!, $suspended: Boolean!) {
    setProjectSpendSuspended(projectID: $projectID, suspended: $suspended)
  }
`;

function projectHeaders(projectId: string | null | undefined) {
  return projectId ? { 'X-Project-ID': projectId } : undefined;
}

function isForbidden(error: unknown): boolean {
  if (!(error instanceof GraphQLRequestError)) return false;
  return error.status === 403 || error.extensions?.code === 'FORBIDDEN';
}

function invalidateBudgets(queryClient: ReturnType<typeof useQueryClient>) {
  queryClient.invalidateQueries({ queryKey: ['projectBudgets'] });
  queryClient.invalidateQueries({ queryKey: ['currentProjectBudget'] });
}

export function useProjectBudgets(options?: { enabled?: boolean }) {
  return useQuery({
    queryKey: ['projectBudgets'],
    enabled: options?.enabled ?? true,
    queryFn: async () => {
      const data = await graphqlRequest<{ projectBudgets: ProjectBudget[] }>(PROJECT_BUDGETS_QUERY);
      return data.projectBudgets.map((item) => projectBudgetSchema.parse(item));
    },
  });
}

export function useCurrentProjectBudget() {
  const selectedProjectId = useSelectedProjectId();

  return useQuery({
    queryKey: ['currentProjectBudget', selectedProjectId],
    queryFn: async (): Promise<ProjectBudget | null> => {
      try {
        const data = await graphqlRequest<{ currentProjectBudget: ProjectBudget }>(
          CURRENT_PROJECT_BUDGET_QUERY,
          undefined,
          projectHeaders(selectedProjectId)
        );
        return projectBudgetSchema.parse(data.currentProjectBudget);
      } catch (error) {
        if (isForbidden(error)) return null;
        throw error;
      }
    },
    enabled: !!selectedProjectId,
    retry: false,
  });
}

export function useUpdateProjectBudget() {
  const queryClient = useQueryClient();
  const { t } = useTranslation();

  return useMutation({
    mutationFn: async (vars: { projectID: string; monthlyBudget: number | null; warnPercent: number | null }) => {
      const data = await graphqlRequest<{ updateProjectBudget: boolean }>(UPDATE_PROJECT_BUDGET_MUTATION, vars);
      return data.updateProjectBudget;
    },
    onSuccess: () => {
      invalidateBudgets(queryClient);
      toast.success(t('projects.budget.saved'));
    },
    onError: (error: Error) => {
      toast.error(error.message);
    },
  });
}

export function useSetProjectSpendSuspended() {
  const queryClient = useQueryClient();
  const { t } = useTranslation();

  return useMutation({
    mutationFn: async (vars: { projectID: string; suspended: boolean }) => {
      const data = await graphqlRequest<{ setProjectSpendSuspended: boolean }>(
        SET_PROJECT_SPEND_SUSPENDED_MUTATION,
        vars
      );
      return data.setProjectSpendSuspended;
    },
    onSuccess: () => {
      invalidateBudgets(queryClient);
      toast.success(t('projects.budget.statusUpdated'));
    },
    onError: (error: Error) => {
      toast.error(error.message);
    },
  });
}
