// 职责: 读取后端错误响应里的稳定错误码，并判断是否为公司停用。
// 关联文件:
//   internal/objects/response.go
//   internal/server/biz/auth_company.go
//   internal/server/biz/invitation.go
//   frontend/src/gql/graphql.ts
//   frontend/src/lib/api-client.ts
// 注意事项:
//   管理端 REST 与 GraphQL 中间件的错误体是 { error: { message, code } }；OIDC 接口是 { error, code }，两种都要认。
//   错误码与后端常量 ErrorCodeCompanySuspended / ErrorCodeEmailBelongsToOtherCompany 保持一致。

export const ERROR_CODE_COMPANY_SUSPENDED = 'company_suspended';
export const ERROR_CODE_EMAIL_BELONGS_TO_OTHER_COMPANY = 'email_belongs_to_other_company';

const isRecord = (value: unknown): value is Record<string, unknown> => typeof value === 'object' && value !== null;

export function readErrorCode(body: unknown): string | undefined {
  if (!isRecord(body)) return undefined;
  if (isRecord(body.error) && typeof body.error.code === 'string') return body.error.code;
  if (typeof body.code === 'string') return body.code;
  return undefined;
}

export function isCompanySuspendedResponse(status: number, body: unknown): boolean {
  return status === 403 && readErrorCode(body) === ERROR_CODE_COMPANY_SUSPENDED;
}
