// 职责: 发送管理端 REST 请求，统一解析错误响应；所在公司被停用时退出登录。
// 关联文件:
//   frontend/src/gql/graphql.ts
//   frontend/src/lib/api-error-code.ts
//   frontend/src/lib/auth-session.ts
//   frontend/src/stores/companyStore.ts
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 注意事项:
//   company_suspended 的 403 只有带凭证的请求才退出登录；登录、OIDC exchange 等未登录请求只换成本地化提示。
import { abandonSessionForSuspendedCompany } from '@/gql/graphql';
import type { AuthUser } from '@/stores/authStore';
import { getCompanyRequestHeaders } from '@/stores/companyStore';
import { isCompanySuspendedResponse } from '@/lib/api-error-code';
import { appPath } from '@/lib/app-path';
import { ensureFreshAccessToken } from '@/lib/auth-session';
import i18n from '@/lib/i18n';

type ErrorResponseBody = {
  message?: string;
  error?: string | { message?: string };
};

const isRecord = (value: unknown): value is Record<string, unknown> => typeof value === 'object' && value !== null;

const isErrorResponseBody = (value: unknown): value is ErrorResponseBody => {
  if (!isRecord(value)) {
    return false;
  }

  const message = value.message;
  const error = value.error;

  const hasValidMessage = message === undefined || typeof message === 'string';

  const hasValidError =
    error === undefined ||
    typeof error === 'string' ||
    (isRecord(error) && (error.message === undefined || typeof error.message === 'string'));

  return hasValidMessage && hasValidError;
};

interface ApiRequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'DELETE' | 'PATCH';
  headers?: Record<string, string>;
  body?: any;
  rawBody?: string;
  requireAuth?: boolean;
}

class ApiError extends Error {
  constructor(
    message: string,
    public status: number,
    public response?: unknown
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

export async function apiRequest<T>(endpoint: string, options: ApiRequestOptions = {}): Promise<T> {
  const { method = 'GET', headers = {}, body, rawBody, requireAuth = false } = options;

  const url = appPath(endpoint);

  const requestHeaders: Record<string, string> = {
    'Content-Type': 'application/json',
    ...headers,
  };

  // Add Authorization header if auth is required
  let token = '';
  if (requireAuth) {
    token = await ensureFreshAccessToken();
    if (token) {
      requestHeaders['Authorization'] = `Bearer ${token}`;
    }
    Object.assign(requestHeaders, getCompanyRequestHeaders(), headers);
  }

  const requestOptions: RequestInit = {
    method,
    headers: requestHeaders,
  };

  if (method !== 'GET' && rawBody !== undefined) {
    requestOptions.body = rawBody;
  } else if (body && method !== 'GET') {
    requestOptions.body = JSON.stringify(body);
  }

  try {
    const response = await fetch(url, requestOptions);

    if (!response.ok) {
      let errorMessage = `HTTP ${response.status}: ${response.statusText}`;
      let errorData: unknown = null;

      try {
        errorData = await response.json();
        if (isErrorResponseBody(errorData)) {
          if (errorData.message) {
            errorMessage = errorData.message;
          } else if (errorData.error) {
            errorMessage = typeof errorData.error === 'string' ? errorData.error : errorData.error?.message || errorMessage;
          }
        }
      } catch {
        // If response is not JSON, use status text
      }

      if (isCompanySuspendedResponse(response.status, errorData)) {
        if (requireAuth) {
          abandonSessionForSuspendedCompany(token);
        }
        errorMessage = i18n.t('common.errors.companySuspended');
      }

      throw new ApiError(errorMessage, response.status, errorData);
    }

    // Handle empty responses
    const contentType = response.headers.get('content-type');
    if (contentType && contentType.includes('application/json')) {
      return (await response.json()) as T;
    }

    return {} as T;
  } catch (error) {
    if (error instanceof ApiError) {
      throw error;
    }

    const message = error instanceof Error ? error.message : 'Network error occurred';
    throw new ApiError(message, 0);
  }
}

// System API endpoints
export const systemApi = {
  getStatus: (): Promise<{ isInitialized: boolean }> => apiRequest('/admin/system/status'),

  initialize: (data: {
    ownerEmail: string;
    ownerPassword: string;
    ownerFirstName: string;
    ownerLastName: string;
    brandName: string;
    preferLanguage?: string;
  }): Promise<{ success: boolean; message: string }> =>
    apiRequest('/admin/system/initialize', {
      method: 'POST',
      body: data,
    }),
};

// Auth API endpoints
export const authApi = {
  signIn: (data: {
    email: string;
    password: string;
  }): Promise<{
    user: AuthUser;
    token: string;
  }> =>
    apiRequest('/admin/auth/signin', {
      method: 'POST',
      body: data,
    }),

  getInvitation: (
    token: string
  ): Promise<{
    projectName: string;
    companyName: string;
    expiresAt: string | null;
    maxUses: number;
    remainingUses: number;
  }> => apiRequest(`/auth/invitations/${encodeURIComponent(token)}`),

  registerInvitation: (
    token: string,
    data: { email: string; password: string; firstName: string; lastName: string }
  ): Promise<{ user: AuthUser; token: string }> =>
    apiRequest(`/auth/invitations/${encodeURIComponent(token)}/register`, {
      method: 'POST',
      body: data,
    }),

  getOIDCProviders: (): Promise<{
    data: {
      id: string;
      name: string;
      display_name: string;
      jit_enabled: boolean;
      icon_url: string;
      button_color: string;
      active?: boolean;
      oidc_login_only: boolean;
      is_linked: boolean;
      linked_identity_id?: string;
      linked_email?: string;
    }[];
  }> => apiRequest('/oauth/oidc/providers', { requireAuth: true }),

  getOIDCAuthorizeURL: (provider: string): Promise<{ data: { url: string; state: string } }> =>
    apiRequest(`/oauth/oidc/authorize/${provider}`),

  getOIDCLinkAuthorizeURL: (provider: string): Promise<{ data: { url: string; state: string } }> =>
    apiRequest(`/admin/oidc/link/${provider}`, { requireAuth: true }),

  exchangeOIDCCode: (
    code: string
  ): Promise<{
    data: {
      user: AuthUser;
      token: string;
    };
  }> =>
    apiRequest('/oauth/oidc/exchange', {
      method: 'POST',
      body: { code },
    }),
};
