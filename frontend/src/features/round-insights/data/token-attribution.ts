// 职责: 校验服务端归因汇总，在当前项目和分析范围可见时分批推进统计。
// 关联文件:
//   internal/server/gql/round_insight.graphql
//   frontend/src/features/round-insights/data/attribution-facts.ts
//   frontend/src/features/round-insights/components/attribution-view.tsx
//   frontend/src/features/round-insights/components/token-attribution.tsx
// 注意事项:
//   刷新标志只发一次；组件卸载取消请求，不向浏览器发送会话历史正文或跨轮指纹。
//   since/until 只收窄会话统计范围，必须进入查询键；旧后端没有 sessionRounds、sessionTotal、facts 时按无事实处理。
import { useRef } from 'react';
import { z } from 'zod';
import { useQuery } from '@tanstack/react-query';
import { graphqlRequest } from '@/gql/graphql';
import { useSelectedProjectId } from '@/stores/projectStore';
import { parseFacts } from './attribution-facts';

const count = z.number().int().nonnegative();
const contribution = { raw: count, first: count, repeated: count };
const rowSchema = z.object({
  ...contribution,
  dimension: z.enum(['category', 'detail', 'tool', 'mcp', 'skill', 'file']),
  kind: z.string(),
  name: z.string(),
  definitions: count,
  arguments: count,
  results: count,
  calls: count,
  occurrences: count,
  tools: count,
  cost: z.number().nullable(),
  unused: z.boolean(),
  roundID: z.string().min(1),
  step: z.number().int().positive(),
  position: z.number().int().positive(),
});
const summarySchema = z
  .object({
    ...contribution,
    total: count,
    processed: count,
    failed: count.nullish(),
    canceled: count.nullish(),
    rounds: count,
    measured: count,
    covered: count,
    priced: count,
    costed: count,
    input: count,
    cached: count,
    output: count,
    coveredInput: count,
    inputCost: z.number().nullable(),
    totalCost: z.number().nullable(),
    truncated: z.boolean(),
    canInspect: z.boolean(),
    rows: z.array(rowSchema),
    sessionRounds: count.nullish(),
    sessionTotal: count.nullish(),
    facts: z.unknown().optional(),
  })
  .refine((v) => v.processed <= v.total && v.covered <= v.processed && v.first + v.repeated === v.coveredInput)
  .transform((v) => ({
    ...v,
    failed: v.failed ?? 0,
    canceled: v.canceled ?? 0,
    sessionRounds: v.sessionRounds ?? v.rounds,
    sessionTotal: v.sessionTotal ?? v.total,
    facts: parseFacts(v.facts),
  }));

export type TokenAttributionRow = z.infer<typeof rowSchema>;
export type TokenAttribution = z.infer<typeof summarySchema>;

const query = `query RoundTokenAttribution($roundID: ID!, $session: Boolean!, $refresh: Boolean!, $since: Time, $until: Time) {
  roundTokenAttribution(roundID:$roundID, session:$session, refresh:$refresh, since:$since, until:$until) {
    total processed failed canceled rounds measured covered priced costed input cached output coveredInput raw first repeated
    inputCost totalCost truncated canInspect sessionRounds sessionTotal facts
    rows {dimension kind name raw first repeated definitions arguments results calls occurrences tools cost unused roundID step position}
  }
}`;

export function useTokenAttribution(roundID: string, session: boolean, range?: { since: string; until: string }) {
  const project = useSelectedProjectId();
  const restart = useRef(false);
  const since = session ? range?.since : undefined;
  const until = session ? range?.until : undefined;
  const result = useQuery<TokenAttribution>({
    queryKey: ['round-attribution', project, roundID, session, since ?? null, until ?? null],
    enabled: !!project && !!roundID,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: ({ state }) => (!state.error && state.data && state.data.processed < state.data.total ? 120 : false),
    queryFn: async ({ signal }) => {
      const refresh = restart.current;
      restart.current = false;
      const response = await graphqlRequest<{ roundTokenAttribution: unknown }>(
        query,
        { roundID, session, refresh, since, until },
        { 'X-Project-ID': project!, 'Cache-Control': 'no-store' },
        { signal }
      );
      return summarySchema.parse(response?.roundTokenAttribution);
    },
  });
  return {
    ...result,
    restart: () => {
      restart.current = true;
      void result.refetch();
    },
  };
}
