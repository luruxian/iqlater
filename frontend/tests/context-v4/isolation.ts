// 职责: 提供隔离测试项目上下文和不读取凭据的 GraphQL 传输。
// 关联文件:
//   frontend/src/features/round-insights/data/context.ts
export const useSelectedProjectId = () => 'demo-project';
export const useGeneralSettings = () => ({data:{currencyCode:'USD'}});
export async function graphqlRequest(query:string,variables:object,headers:Record<string,string>,options?:{signal?:AbortSignal}) {
  const res = await fetch('/admin/graphql',{method:'POST',credentials:'omit',headers:{...headers,'Content-Type':'application/json'},body:JSON.stringify({query,variables}),signal:options?.signal});
  if(!res.ok) throw new Error('fixture response failed');
  return (await res.json()).data;
}
