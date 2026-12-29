// 职责: 保存平台管理员当前查看的公司（持久化到 localStorage），并给出请求要带的 X-Company-ID 头。
// 关联文件:
//   frontend/src/stores/authStore.ts
//   frontend/src/stores/projectStore.ts
//   frontend/src/gql/graphql.ts
//   frontend/src/lib/api-client.ts
//   frontend/src/lib/company-access.ts
// 注意事项:
//   只有当前用户是平台管理员且选中的不是本人公司时才发送 X-Company-ID：
//   普通用户带别家公司的头会被后端一律 403，残留的选择不能把整个会话变成 403。
//   选中别家公司时后端只读，切换公司由切换器负责清空部门选择和查询缓存。
import { create } from 'zustand';
import { isCompanyAdminUser, resolveForeignCompanyId } from '@/lib/company-access';
import { useAuthStore } from '@/stores/authStore';

const COMPANY_STORAGE_KEY = 'axonhub_selected_company_id';

interface CompanyState {
  selectedCompanyId: string | null;
  setSelectedCompanyId: (id: string | null) => void;
}

const readStoredCompanyId = (): string | null => {
  try {
    return localStorage.getItem(COMPANY_STORAGE_KEY);
  } catch {
    return null;
  }
};

const writeStoredCompanyId = (id: string | null): void => {
  try {
    if (id) {
      localStorage.setItem(COMPANY_STORAGE_KEY, id);
    } else {
      localStorage.removeItem(COMPANY_STORAGE_KEY);
    }
  } catch {
    // Storage may be unavailable (private mode); the in-memory selection still applies.
  }
};

export const useCompanyStore = create<CompanyState>()((set) => ({
  selectedCompanyId: readStoredCompanyId(),
  setSelectedCompanyId: (id) => {
    writeStoredCompanyId(id);
    set({ selectedCompanyId: id });
  },
}));

export function getCompanyRequestHeaders(): Record<string, string> {
  const companyId = resolveForeignCompanyId(useAuthStore.getState().auth.user, useCompanyStore.getState().selectedCompanyId);
  return companyId ? { 'X-Company-ID': companyId } : {};
}

// Id of the foreign company being viewed read-only, or null in the own company.
export function useForeignCompanyId(): string | null {
  const user = useAuthStore((state) => state.auth.user);
  const selectedCompanyId = useCompanyStore((state) => state.selectedCompanyId);
  return resolveForeignCompanyId(user, selectedCompanyId);
}

// Whether the user is the admin of the company on screen; false while viewing another company.
export function useIsCompanyAdmin(): boolean {
  const user = useAuthStore((state) => state.auth.user);
  return isCompanyAdminUser(user, useForeignCompanyId());
}
