// 职责: 判断本地持久化的部门选择对当前用户是否有效，以及用户能否选择未加入的部门。
// 关联文件:
//   frontend/src/components/auth-guard.tsx
//   frontend/src/features/auth/data/auth.ts
//   frontend/src/components/layout/project-switcher.tsx
// 注意事项:
//   不得 import 任何模块，测试直接执行本文件。
//   公司管理员和查看别家公司的平台管理员可以选择当前公司的任意部门，后端 myProjects 返回的就是这份列表；
//   这时必须按 myProjects 校验，只按本人成员关系校验会把选择清掉并让 AuthGuard 一直停在加载态。

interface MemberProject {
  projectID: string;
}

interface MeData {
  projects?: MemberProject[] | null;
  isOwner?: boolean;
}

// Company admins, and platform admins viewing another company, may select projects they have not joined.
export function canSelectUnjoinedProjects(meData: MeData | null | undefined, foreignCompanyId: string | null): boolean {
  return !!meData && (meData.isOwner === true || !!foreignCompanyId);
}

// accessibleProjectIds is the myProjects list; pass it for users who may select unjoined projects,
// and undefined while it is still loading (the selection is then not yet valid).
export function isProjectSelectionValid(
  meData: MeData | null | undefined,
  selectedProjectId: string | null | undefined,
  accessibleProjectIds?: readonly string[],
): boolean {
  if (!meData) {
    return false;
  }
  if (!selectedProjectId) {
    return true;
  }
  if ((meData.projects ?? []).some((p) => p.projectID === selectedProjectId)) {
    return true;
  }
  return accessibleProjectIds?.includes(selectedProjectId) ?? false;
}
