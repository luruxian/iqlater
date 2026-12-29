// 职责: 读取平台 AI 建议，在生成中按固定间隔轮询，并产出可直接展示的状态。
// 关联文件:
//   internal/server/gql/platform_ai.graphql
//   frontend/src/features/round-insights/data/ai-advice-model.ts
//   frontend/src/features/round-insights/components/ai-advice.tsx
// 注意事项:
//   查询只带轮次、范围和语言，响应不含模型名、地址或提示词。
//   状态为 pending 时每 3 秒轮询，最长 3 分钟；失败最多自动重试 1 次，之后不再请求。
import { useEffect, useRef, useState } from 'react';
import { z } from 'zod';
import { useQuery } from '@tanstack/react-query';
import { graphqlRequest } from '@/gql/graphql';
import { useSelectedProjectId } from '@/stores/projectStore';
import { adviceView, NETWORK_RETRY_MS, nextPollDelay, normalizeAdvice, POLL_LIMIT_MS, type Advice } from './ai-advice-model';

const responseSchema = z
  .object({
    status: z.string(),
    reason: z.string().nullish(),
    summary: z.string().nullish(),
    items: z.unknown().optional(),
    generatedAt: z.string().nullish(),
    stale: z.boolean().nullish(),
    trimmed: z.boolean().nullish(),
  })
  .nullable();

const query = `query RoundAIAdvice($roundID: ID!, $session: Boolean!, $since: Time, $until: Time, $language: String!) {
  roundAIAdvice(roundID:$roundID, session:$session, since:$since, until:$until, language:$language) {
    status reason summary items generatedAt stale trimmed language
  }
}`;

export type AdviceScope = { roundID: string; session: boolean; since?: string; until?: string };

export function useRoundAIAdvice(scope: AdviceScope, language: string, enabled: boolean) {
  const project = useSelectedProjectId();
  const key = JSON.stringify([project, scope.roundID, scope.session, scope.since ?? null, scope.until ?? null, language]);
  const run = useRef({ key: '', startedAt: 0, failed: 0 });
  const [timedOut, setTimedOut] = useState(false);
  const active = enabled && !!project && !!scope.roundID;
  useEffect(() => {
    setTimedOut(false);
    if (!active) return;
    const timer = setTimeout(() => setTimedOut(true), POLL_LIMIT_MS);
    return () => clearTimeout(timer);
  }, [key, active]);
  const result = useQuery<Advice & { failedAttempts: number }>({
    queryKey: ['round-ai-advice', project, scope.roundID, scope.session, scope.since ?? null, scope.until ?? null, language],
    enabled: active,
    gcTime: 0,
    retry: 1,
    retryDelay: NETWORK_RETRY_MS,
    refetchOnWindowFocus: false,
    refetchInterval: timedOut ? false : ({ state }) => nextPollDelay(state.error ? undefined : state.data, Date.now() - run.current.startedAt, state.data?.failedAttempts ?? 0),
    queryFn: async ({ signal }) => {
      if (run.current.key !== key) run.current = { key, startedAt: Date.now(), failed: 0 };
      const current = run.current;
      const response = await graphqlRequest<{ roundAIAdvice: unknown }>(
        query,
        { roundID: scope.roundID, session: scope.session, since: scope.since, until: scope.until, language },
        { 'X-Project-ID': project!, 'Cache-Control': 'no-store' },
        { signal }
      );
      const advice = normalizeAdvice(responseSchema.parse(response?.roundAIAdvice ?? null));
      if (advice.status === 'failed') current.failed += 1;
      // Identical failure responses must still update observers after the last retry.
      return { ...advice, failedAttempts: current.failed };
    },
  });
  const view = active
    ? adviceView(result.data, { loading: result.isLoading, error: result.isError, timedOut, failedAttempts: result.data?.failedAttempts ?? 0 })
    : ({ kind: 'hidden' } as const);
  return { view, isFetching: result.isFetching };
}
