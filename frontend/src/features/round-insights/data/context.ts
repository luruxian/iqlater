// 职责: 轮次上下文的元数据及独立正文接口，所有步骤和内容下标从零开始。
// 关联文件:
//   internal/server/gql/round_insight.graphql
//   frontend/src/features/round-insights/data/schema.ts
import { graphqlRequest } from '@/gql/graphql';
import type { RoundInsightDetail } from './schema';

export interface ContextBlock {
  id: string;
  kind: string;
  name: string;
  file: string;
  action: string;
  evidence: string;
  format: string;
  bytes: number;
  textBytes?: number;
  textEstimate?: number;
  mediaType?: string;
  width?: number;
  height?: number;
  decodedBytes?: number;
  wallMs: number | null;
  steps: number[]; // ordered zero-based indices; first occurrence owns wallMs
}
export interface ContextStep {
  requestID: string;
  model: string;
  source: string;
  contextLimit: number;
  outputLimit: number; // 0 unknown
  blockIDs: string[];
  available: boolean;
  state?: string;
  event: string; // '' | compact | suspected | removed | model
}
export interface ContextData {
  steps: ContextStep[];
  blocks: ContextBlock[];
  canInspect: boolean;
  truncated: boolean;
}
export type InspectTarget = {
  step: number;
  view: 'block' | 'request' | 'response' | 'diff' | 'structured';
  blockID?: string;
  baseline?: number;
};
export interface ContextProps {
  detail: RoundInsightDetail;
  data: ContextData;
  step: number;
  onStep: (i: number) => void;
  onRetryStep?: (i: number) => void;
  onInspect: (target: InspectTarget) => void;
  onTab: (id: string) => void;
}
export interface InspectorProps extends ContextProps {
  target: InspectTarget | null;
  onClose: () => void;
}
export type ContextContent = { text: string; arguments: string; redacted: boolean; truncated: boolean };
export type AnalysisProps = ContextProps & { tab: 'overview' | 'time' | 'tokens' | 'resources' | 'events' | 'requests' };
// kind: system,user,inject,assistant,tool_definition,tool_call,tool_result,skill_catalog,skill,mcp_definition,mcp_call,mcp_result,summary,image,file,audio,video,opaque,other
// tabs: overview,time,tokens,context,resources,events,requests,technical
export async function fetchContextContent(
  projectId: string,
  roundId: string,
  requestID: string,
  view: string,
  blockID: string,
  signal: AbortSignal
): Promise<ContextContent | null> {
  const result = await graphqlRequest<{ roundContextContent: ContextContent | null }>(
    `query RoundContextContent($roundID:ID!,$requestID:ID!,$view:String!,$blockID:String!){
    roundContextContent(roundID:$roundID, requestID:$requestID, view:$view, blockID:$blockID){ text arguments redacted truncated }
  }`,
    { roundID: roundId, requestID, view, blockID },
    { 'X-Project-ID': projectId, 'Cache-Control': 'no-store' },
    { signal }
  );
  return result?.roundContextContent ?? null;
}
export async function fetchContext(projectId: string, roundID: string, signal: AbortSignal, start?: number) {
  const result = await graphqlRequest<{ roundContext: ContextData | null }>(
    `query RoundContext($roundID:ID!, $start:Int){
    roundContext(roundID:$roundID, start:$start){ canInspect truncated
      steps {requestID model source contextLimit outputLimit blockIDs available event state}
      blocks {id kind name file action evidence format bytes textBytes textEstimate mediaType width height decodedBytes wallMs steps}
    }
  }`,
    { roundID, start },
    { 'X-Project-ID': projectId, 'Cache-Control': 'no-store' },
    { signal }
  );
  return result?.roundContext ?? null;
}
