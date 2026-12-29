// 职责: 公司相关的纯判断：平台级 scope 是否对用户生效、用户是否平台公司 / 平台管理员 / 本公司的公司管理员、当前是否在别家公司的只读视图。
// 关联文件:
//   internal/scopes/platform.go
//   frontend/src/hooks/usePermissions.ts
//   frontend/src/hooks/useRoutePermissions.ts
//   frontend/src/components/route-guard.tsx
//   frontend/src/stores/companyStore.ts
// 注意事项:
//   列表必须与后端 scopes.PlatformScopes 一致；后端对非平台公司用户（包括其 is_owner）忽略这些 scope。
//   companyIsPlatform 缺失（旧缓存的用户信息）按非平台处理，与后端的 fail closed 一致。
//   只有平台管理员选中非本人公司时才算别家公司视图；普通用户带别家公司的 X-Company-ID 会被后端 403。

export const PLATFORM_SCOPES: readonly string[] = [
  'read_settings',
  'write_settings',
  'read_data_storages',
  'write_data_storages',
  'read_plugins',
  'write_plugins',
];

interface CompanyAwareUser {
  companyID?: string;
  companyIsPlatform?: boolean;
  isPlatformAdmin?: boolean;
  isOwner?: boolean;
}

export function isPlatformScope(scope: string): boolean {
  return PLATFORM_SCOPES.includes(scope);
}

export function isPlatformCompanyUser(user: CompanyAwareUser | null | undefined): boolean {
  return user?.companyIsPlatform === true;
}

export function isPlatformAdminUser(user: CompanyAwareUser | null | undefined): boolean {
  return user?.isPlatformAdmin === true;
}

// A platform scope is honored only for users of the platform company; every other scope is.
export function isScopeEffective(user: CompanyAwareUser | null | undefined, scope: string): boolean {
  return !isPlatformScope(scope) || isPlatformCompanyUser(user);
}

// The company a platform admin is viewing when it is not their own, otherwise null.
export function resolveForeignCompanyId(user: CompanyAwareUser | null | undefined, selectedCompanyId: string | null): string | null {
  if (!isPlatformAdminUser(user) || !selectedCompanyId || selectedCompanyId === user?.companyID) {
    return null;
  }
  return selectedCompanyId;
}

// The company admin of the company on screen. The flag never carries over to a foreign company view.
export function isCompanyAdminUser(user: CompanyAwareUser | null | undefined, foreignCompanyId: string | null): boolean {
  return user?.isOwner === true && !foreignCompanyId;
}
