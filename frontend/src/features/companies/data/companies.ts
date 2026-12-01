// 职责: 公司管理页的数据层：查询公司列表（含用户数），新建公司、停用 / 恢复公司、生成公司管理员邀请。
// 关联文件:
//   internal/server/gql/company.graphql
//   frontend/src/gql/graphql.ts
//   frontend/src/features/companies/index.tsx
//   frontend/src/components/layout/company-switcher.tsx
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 注意事项:
//   这些接口只对平台管理员开放，查询必须用 enabled 挡住非平台管理员，避免出现无权限提示。
//   它们在别家公司只读视图里也能用（后端对公司管理操作单独放行），所以不要因只读而禁用。
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { toast } from 'sonner';
import { graphqlRequest } from '@/gql/graphql';
import i18n from '@/lib/i18n';
import { useErrorHandler } from '@/hooks/use-error-handler';

export type CompanyStatus = 'active' | 'suspended';

export interface Company {
  id: string;
  createdAt: string;
  name: string;
  status: CompanyStatus;
  isPlatform: boolean;
}

export interface CompanySummary {
  company: Company;
  userCount: number;
}

const COMPANIES_QUERY = `
  query Companies {
    companies {
      userCount
      company {
        id
        createdAt
        name
        status
        isPlatform
      }
    }
  }
`;

const CREATE_COMPANY_MUTATION = `
  mutation CreateCompany($name: String!) {
    createCompany(name: $name) {
      id
      name
    }
  }
`;

const SET_COMPANY_STATUS_MUTATION = `
  mutation SetCompanyStatus($id: ID!, $status: CompanyStatus!) {
    setCompanyStatus(id: $id, status: $status)
  }
`;

const CREATE_COMPANY_ADMIN_INVITATION_MUTATION = `
  mutation CreateCompanyAdminInvitation($companyID: ID!, $expiresInHours: Int) {
    createCompanyAdminInvitation(companyID: $companyID, expiresInHours: $expiresInHours) {
      token
      info {
        companyName
        expiresAt
      }
    }
  }
`;

export const COMPANIES_QUERY_KEY = ['companies'] as const;

export function useCompanies(options?: { enabled?: boolean }) {
  const { handleError } = useErrorHandler();

  return useQuery({
    queryKey: COMPANIES_QUERY_KEY,
    enabled: options?.enabled ?? true,
    queryFn: async () => {
      try {
        const data = await graphqlRequest<{ companies: CompanySummary[] }>(COMPANIES_QUERY);
        return data.companies ?? [];
      } catch (error) {
        handleError(error, i18n.t('companies.errors.loadFailed'));
        throw error;
      }
    },
  });
}

export function useCreateCompany() {
  const queryClient = useQueryClient();
  const { handleError } = useErrorHandler();

  return useMutation({
    mutationFn: async (name: string) => {
      try {
        const data = await graphqlRequest<{ createCompany: { id: string; name: string } }>(CREATE_COMPANY_MUTATION, { name });
        return data.createCompany;
      } catch (error) {
        handleError(error, i18n.t('companies.errors.createFailed'));
        throw error;
      }
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: COMPANIES_QUERY_KEY });
      toast.success(i18n.t('companies.messages.created'));
    },
  });
}

export function useSetCompanyStatus() {
  const queryClient = useQueryClient();
  const { handleError } = useErrorHandler();

  return useMutation({
    mutationFn: async ({ id, status }: { id: string; status: CompanyStatus }) => {
      try {
        const data = await graphqlRequest<{ setCompanyStatus: boolean }>(SET_COMPANY_STATUS_MUTATION, { id, status });
        return data.setCompanyStatus;
      } catch (error) {
        handleError(error, i18n.t('companies.errors.statusFailed'));
        throw error;
      }
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: COMPANIES_QUERY_KEY });
      toast.success(i18n.t('companies.messages.statusUpdated'));
    },
  });
}

export function useCreateCompanyAdminInvitation() {
  const { handleError } = useErrorHandler();

  return useMutation({
    mutationFn: async ({ companyID, expiresInHours }: { companyID: string; expiresInHours: number | null }) => {
      try {
        const data = await graphqlRequest<{ createCompanyAdminInvitation: { token: string } }>(CREATE_COMPANY_ADMIN_INVITATION_MUTATION, {
          companyID,
          expiresInHours,
        });
        return data.createCompanyAdminInvitation;
      } catch (error) {
        handleError(error, i18n.t('companies.errors.inviteFailed'));
        throw error;
      }
    },
  });
}
