// 职责: 判断当前用户能否删除某个 API Key，与后端 requireAPIKeyDeleter 保持一致。
// 关联文件:
//   internal/server/biz/api_key_delete.go
//   frontend/src/features/apikeys/components/data-table-row-actions.tsx
//   frontend/src/features/apikeys/data/schema.ts
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
// 注意事项:
//   创建人要用 userID 判断：没有 read_users 权限的成员，列表查询不会返回 user { id }。

export interface DeletableApiKey {
  type: string;
  userID?: string | null;
  user?: { id?: string | null } | null;
}

export interface DeleteActor {
  canWrite: boolean;
  isSystemOwner: boolean;
  isProjectOwner: boolean;
  currentUserId?: string | null;
}

export function canDeleteApiKey(apiKey: DeletableApiKey, actor: DeleteActor): boolean {
  if (!actor.canWrite || apiKey.type === 'noauth') return false;
  if (actor.isSystemOwner || actor.isProjectOwner) return true;

  const creatorId = apiKey.userID ?? apiKey.user?.id;
  return apiKey.type === 'personal' && creatorId != null && creatorId === actor.currentUserId;
}
