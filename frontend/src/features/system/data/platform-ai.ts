// 职责: 平台 AI 分析设置的 GraphQL 查询、保存和连接测试 hooks（仅平台管理员）。
// 关联文件:
//   internal/server/gql/platform_ai.graphql
//   frontend/src/features/system/data/platform-ai-form.ts
//   frontend/src/features/system/components/platform-ai-settings.tsx
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   API 密钥只写：查询只返回 hasAPIKey，保存成功后立即清理本地缓存里的设置，不在任何日志或缓存里保留密钥。
//   测试连接使用服务端已保存的设置，不会读取表单里尚未保存的内容。
//   清空已保存建议是不可撤销的管理员操作，只在确认后调用，成功和失败提示由调用方负责。
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { graphqlRequest, GraphQLRequestError } from '@/gql/graphql';
import i18n from '@/lib/i18n';
import { useAuthStore } from '@/stores/authStore';
import { useErrorHandler } from '@/hooks/use-error-handler';
import { normalizePurgeCount, type PlatformAISettingsData, type UpdateInput } from './platform-ai-form';

export type PlatformAIUsage = {
  callsToday: number;
  cacheHitsToday: number;
  failuresToday: number;
  promptTokens: number;
  completionTokens: number;
  avgLatencyMs: number;
  lastError: string;
};
export type PlatformAISettings = PlatformAISettingsData & { usage: PlatformAIUsage };
export type PlatformAITestResult = {
  success: boolean;
  latencyMs: number;
  promptTokens: number;
  completionTokens: number;
  outputValid: boolean;
  message: string;
};

const SETTINGS_QUERY = `
  query PlatformAIAdvisorSettings {
    platformAIAdvisorSettings {
      enabled baseURL model hasAPIKey keyStorageReady contextWindow maxOutputTokens inputBudgetPercent
      timeoutSeconds concurrency dailyCallLimit dailyTokenLimit minRequests minInputTokens regenerateMinutes
      sendNames promptSuffix
      usage { callsToday cacheHitsToday failuresToday promptTokens completionTokens avgLatencyMs lastError }
    }
  }
`;

const UPDATE_MUTATION = `
  mutation UpdatePlatformAIAdvisorSettings($input: UpdatePlatformAIAdvisorSettingsInput!) {
    updatePlatformAIAdvisorSettings(input: $input)
  }
`;

const TEST_MUTATION = `
  mutation TestPlatformAIAdvisor {
    testPlatformAIAdvisor { success latencyMs promptTokens completionTokens outputValid message }
  }
`;

const PURGE_MUTATION = `
  mutation PurgePlatformAIAdvice {
    purgePlatformAIAdvice
  }
`;

const KEY = ['platformAIAdvisorSettings'];

export function usePlatformAIAdvisorSettings(enabled: boolean) {
  const { handleError } = useErrorHandler();
  const userId = useAuthStore((state) => state.auth.user?.id ?? null);
  return useQuery({
    queryKey: [...KEY, userId],
    enabled,
    gcTime: 0,
    refetchOnWindowFocus: false,
    queryFn: async () => {
      try {
        const data = await graphqlRequest<{ platformAIAdvisorSettings: PlatformAISettings }>(SETTINGS_QUERY);
        return data.platformAIAdvisorSettings;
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

export function useUpdatePlatformAIAdvisorSettings() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: UpdateInput) => {
      const data = await graphqlRequest<{ updatePlatformAIAdvisorSettings: boolean }>(UPDATE_MUTATION, { input });
      return data.updatePlatformAIAdvisorSettings;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: KEY });
      toast.success(i18n.t('system.platformAI.saved'));
    },
    onError: (error) => {
      toast.error(serverMessage(error) || i18n.t('common.errors.systemUpdateFailed'));
    },
  });
}

// The caller shows the outcome (count or error), so this hook has no toasts of its own.
export function usePurgePlatformAIAdvice() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      const data = await graphqlRequest<{ purgePlatformAIAdvice: number }>(PURGE_MUTATION);
      return normalizePurgeCount(data.purgePlatformAIAdvice);
    },
    onSettled: () => void queryClient.invalidateQueries({ queryKey: KEY }),
  });
}

export function useTestPlatformAIAdvisor() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      const data = await graphqlRequest<{ testPlatformAIAdvisor: PlatformAITestResult }>(TEST_MUTATION);
      return data.testPlatformAIAdvisor;
    },
    // A test call is counted in today's usage.
    onSettled: () => void queryClient.invalidateQueries({ queryKey: KEY }),
    onError: (error) => {
      toast.error(serverMessage(error) || i18n.t('system.platformAI.test.failedToRun'));
    },
  });
}
