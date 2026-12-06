// 职责: 项目成员月预算的 GraphQL 查询与变更 hooks（成员列表与变更仅项目 owner 可用；myMemberBudget 查当前用户自己）。
// 关联文件:
//   frontend/src/features/usage-statistics/data/usage-stats.ts
//   frontend/src/features/usage-statistics/data/member-budget-rows.ts
//   frontend/src/locales/en/base.json
//   frontend/src/locales/zh-CN/base.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   请求必须带 X-Project-ID，后端按该项目判定 owner 身份。

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { z } from 'zod';
import { graphqlRequest } from '@/gql/graphql';
import { useSelectedProjectId } from '@/stores/projectStore';

export const projectMemberBudgetSchema = z.object({
  userID: z.string(),
  userName: z.string(),
  isOwner: z.boolean(),
  monthlyBudget: z.number().nullable(),
  monthSpent: z.number(),
  monthUnpricedCount: z.number(),
  suspended: z.boolean(),
});

export type ProjectMemberBudget = z.infer<typeof projectMemberBudgetSchema>;

const PROJECT_MEMBER_BUDGETS_QUERY = `
  query ProjectMemberBudgets {
    projectMemberBudgets {
      userID
      userName
      isOwner
      monthlyBudget
      monthSpent
      monthUnpricedCount
      suspended
    }
  }
`;

const UPDATE_PROJECT_MEMBER_BUDGET_MUTATION = `
  mutation UpdateProjectMemberBudget($userID: ID!, $monthlyBudget: Float) {
    updateProjectMemberBudget(userID: $userID, monthlyBudget: $monthlyBudget)
  }
`;

const SET_PROJECT_MEMBER_SUSPENDED_MUTATION = `
  mutation SetProjectMemberSuspended($userID: ID!, $suspended: Boolean!) {
    setProjectMemberSuspended(userID: $userID, suspended: $suspended)
  }
`;

export const myMemberBudgetSchema = z.object({
  monthlyBudget: z.number(),
  monthSpent: z.number(),
  overBudget: z.boolean(),
});

export type MyMemberBudget = z.infer<typeof myMemberBudgetSchema>;

const MY_MEMBER_BUDGET_QUERY = `
  query MyMemberBudget {
    myMemberBudget {
      monthlyBudget
      monthSpent
      overBudget
    }
  }
`;

function projectHeaders(projectId: string | null | undefined) {
  return projectId ? { 'X-Project-ID': projectId } : undefined;
}

export function useProjectMemberBudgets() {
  const selectedProjectId = useSelectedProjectId();

  return useQuery({
    queryKey: ['projectMemberBudgets', selectedProjectId],
    queryFn: async () => {
      const data = await graphqlRequest<{ projectMemberBudgets: ProjectMemberBudget[] }>(
        PROJECT_MEMBER_BUDGETS_QUERY,
        undefined,
        projectHeaders(selectedProjectId)
      );
      return data.projectMemberBudgets.map((item) => projectMemberBudgetSchema.parse(item));
    },
    enabled: !!selectedProjectId,
  });
}

// The signed-in user's own budget in the selected project; null when no personal budget applies.
export function useMyMemberBudget() {
  const selectedProjectId = useSelectedProjectId();

  return useQuery({
    queryKey: ['myMemberBudget', selectedProjectId],
    queryFn: async (): Promise<MyMemberBudget | null> => {
      const data = await graphqlRequest<{ myMemberBudget: MyMemberBudget | null }>(
        MY_MEMBER_BUDGET_QUERY,
        undefined,
        projectHeaders(selectedProjectId)
      );
      return data.myMemberBudget ? myMemberBudgetSchema.parse(data.myMemberBudget) : null;
    },
    enabled: !!selectedProjectId,
    retry: false,
  });
}

export function useUpdateProjectMemberBudget() {
  const queryClient = useQueryClient();
  const { t } = useTranslation();
  const selectedProjectId = useSelectedProjectId();

  return useMutation({
    mutationFn: async (vars: { userID: string; monthlyBudget: number | null }) => {
      const data = await graphqlRequest<{ updateProjectMemberBudget: boolean }>(
        UPDATE_PROJECT_MEMBER_BUDGET_MUTATION,
        vars,
        projectHeaders(selectedProjectId)
      );
      return data.updateProjectMemberBudget;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['projectMemberBudgets'] });
      toast.success(t('usageStats.budget.saved'));
    },
    onError: (error: Error) => {
      toast.error(error.message);
    },
  });
}

export function useSetProjectMemberSuspended() {
  const queryClient = useQueryClient();
  const { t } = useTranslation();
  const selectedProjectId = useSelectedProjectId();

  return useMutation({
    mutationFn: async (vars: { userID: string; suspended: boolean }) => {
      const data = await graphqlRequest<{ setProjectMemberSuspended: boolean }>(
        SET_PROJECT_MEMBER_SUSPENDED_MUTATION,
        vars,
        projectHeaders(selectedProjectId)
      );
      return data.setProjectMemberSuspended;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['projectMemberBudgets'] });
      toast.success(t('usageStats.budget.statusUpdated'));
    },
    onError: (error: Error) => {
      toast.error(error.message);
    },
  });
}
