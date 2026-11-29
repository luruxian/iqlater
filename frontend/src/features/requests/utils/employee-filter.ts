// 职责: 把请求日志的员工筛选转换成 RequestWhereInput 条件，与后端成员可见范围的归属规则一致。
// 关联文件:
//   internal/scopes/rule_user_project_scope_requests.go
//   internal/server/biz/request.go
//   frontend/src/features/requests/index.tsx
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   请求归属于 requests.user_id 或 API Key 创建人；只按 user_id 会漏掉该字段填充前的历史 API 请求。
//   Request.userID 没有 edge，GraphQL 类型是 Int；APIKey.userID 是 edge 外键，类型是全局 ID。
//   本文件被 node --test 直接加载，不能引入 @/ 别名。

export const EMPLOYEE_FILTER_COLUMN = 'employee';

function toNumericUserId(globalId: string): number | undefined {
  const id = Number(globalId.slice(globalId.lastIndexOf('/') + 1));
  return Number.isSafeInteger(id) && id > 0 ? id : undefined;
}

export function buildEmployeeWhereClause(userIds: readonly string[]) {
  const pairs = userIds.flatMap((globalId) => {
    const id = toNumericUserId(globalId);
    return id === undefined ? [] : [{ globalId, id }];
  });
  if (pairs.length === 0) return undefined;

  return {
    or: [{ userIDIn: pairs.map((p) => p.id) }, { hasAPIKeyWith: [{ userIDIn: pairs.map((p) => p.globalId) }] }],
  };
}
