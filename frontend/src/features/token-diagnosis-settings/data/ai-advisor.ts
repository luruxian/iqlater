// 职责: Token 诊断设置的 GraphQL 查询、可选渠道查询、保存、连接测试和清空建议 hooks（仅公司管理员）。
// 关联文件:
//   internal/server/gql/ai_advisor.graphql
//   frontend/src/features/token-diagnosis-settings/data/ai-advisor-form.ts
//   frontend/src/features/token-diagnosis-settings/components/ai-advisor-settings.tsx
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   测试连接使用服务端已保存的设置，不会读取表单里尚未保存的内容，并产生由本公司承担的费用。
//   清空已保存建议是不可撤销的操作，只在确认后调用，成功和失败提示由调用方负责。
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { graphqlRequest, GraphQLRequestError } from '@/gql/graphql';
import i18n from '@/lib/i18n';
import { useAuthStore } from '@/stores/authStore';
import { useErrorHandler } from '@/hooks/use-error-handler';
import { normalizePurgeCount, type AIAdvisorSettingsData, type ChannelOption, type Cost, type UpdateInput } from './ai-advisor-form';

export type AIAdvisorUsage = {
  callsToday: number;
  cacheHitsToday: number;
  failuresToday: number;
  promptTokens: number;
  completionTokens: number;
  avgLatencyMs: number;
  lastError: string;
};
export type AIAdvisorSettings = AIAdvisorSettingsData & { usage: AIAdvisorUsage; costToday: Cost; costLast30Days: Cost };
export type AIAdvisorTestResult = {
  success: boolean;
  latencyMs: number;
  promptTokens: number;
  completionTokens: number;
  outputValid: boolean;
  message: string;
};

const SETTINGS_QUERY = `
  query AIAdvisorSettings {
    aiAdvisorSettings {
      enabled channelID model problem contextWindow maxOutputTokens inputBudgetPercent
      timeoutSeconds concurrency minRequests minInputTokens regenerateMinutes
      sendNames promptSuffix
      usage { callsToday cacheHitsToday failuresToday promptTokens completionTokens avgLatencyMs lastError }
      costToday { cost calls unpricedCalls }
      costLast30Days { cost calls unpricedCalls }
    }
  }
`;

const CHANNELS_QUERY = `
  query AIAdvisorChannels {
    aiAdvisorChannels { id name models { model priced contextLength } }
  }
`;

const UPDATE_MUTATION = `
  mutation UpdateAIAdvisorSettings($input: UpdateAIAdvisorSettingsInput!) {
    updateAIAdvisorSettings(input: $input)
  }
`;

const TEST_MUTATION = `
  mutation TestAIAdvisor {
    testAIAdvisor { success latencyMs promptTokens completionTokens outputValid message }
  }
`;

const PURGE_MUTATION = `
  mutation PurgeAIAdvice {
    purgeAIAdvice
  }
`;

const KEY = ['aiAdvisorSettings'];

export function useAIAdvisorSettings() {
  const { handleError } = useErrorHandler();
  const userId = useAuthStore((state) => state.auth.user?.id ?? null);
  return useQuery({
    queryKey: [...KEY, userId],
    gcTime: 0,
    refetchOnWindowFocus: false,
    queryFn: async () => {
      try {
        const data = await graphqlRequest<{ aiAdvisorSettings: AIAdvisorSettings }>(SETTINGS_QUERY);
        return data.aiAdvisorSettings;
      } catch (error) {
        handleError(error, i18n.t('common.errors.internalServerError'));
        throw error;
      }
    },
  });
}

/** Enabled channels of the company, read again each time the page opens. */
export function useAIAdvisorChannels() {
  const { handleError } = useErrorHandler();
  const userId = useAuthStore((state) => state.auth.user?.id ?? null);
  return useQuery({
    queryKey: ['aiAdvisorChannels', userId],
    gcTime: 0,
    refetchOnWindowFocus: false,
    queryFn: async () => {
      try {
        const data = await graphqlRequest<{ aiAdvisorChannels: ChannelOption[] }>(CHANNELS_QUERY);
        return data.aiAdvisorChannels;
      } catch (error) {
        handleError(error, i18n.t('common.errors.internalServerError'));
        throw error;
      }
    },
  });
}

// Validation messages from the server are written for administrators, so they are shown as returned.
function serverMessage(error: unknown) {
  return error instanceof GraphQLRequestError && error.status === undefined && !error.isAuthError ? error.message : '';
}

export function useUpdateAIAdvisorSettings() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: Partial<UpdateInput>) => {
      const data = await graphqlRequest<{ updateAIAdvisorSettings: boolean }>(UPDATE_MUTATION, { input });
      return data.updateAIAdvisorSettings;
    },
    onSuccess: () => {
      toast.success(i18n.t('system.aiAdvisor.saved'));
      // Stay pending until the saved settings are reloaded, so that a late reload cannot undo the next change.
      return queryClient.invalidateQueries({ queryKey: KEY });
    },
    onError: (error) => {
      toast.error(serverMessage(error) || i18n.t('common.errors.systemUpdateFailed'));
    },
  });
}

// The caller shows the outcome (count or error), so this hook has no toasts of its own.
export function usePurgeAIAdvice() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      const data = await graphqlRequest<{ purgeAIAdvice: number }>(PURGE_MUTATION);
      return normalizePurgeCount(data.purgeAIAdvice);
    },
    onSettled: () => void queryClient.invalidateQueries({ queryKey: KEY }),
  });
}

export function useTestAIAdvisor() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      const data = await graphqlRequest<{ testAIAdvisor: AIAdvisorTestResult }>(TEST_MUTATION);
      return data.testAIAdvisor;
    },
    // A test call is counted in today's usage.
    onSettled: () => void queryClient.invalidateQueries({ queryKey: KEY }),
    onError: (error) => {
      toast.error(serverMessage(error) || i18n.t('system.aiAdvisor.test.failedToRun'));
    },
  });
}
