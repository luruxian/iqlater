// 职责: 把邀请注册接口返回的错误转换为本地化提示。
// 关联文件:
//   internal/server/api/invitation.go
//   frontend/src/lib/api-error-code.ts
//   frontend/src/features/auth/sign-up/components/sign-up-form.tsx
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 注意事项:
//   优先按错误码 email_belongs_to_other_company 匹配；没有错误码时（旧后端）回退到英文原文匹配。
import type { TFunction } from 'i18next';
import { ERROR_CODE_EMAIL_BELONGS_TO_OTHER_COMPANY, readErrorCode } from '@/lib/api-error-code';

const EMAIL_BELONGS_TO_OTHER_COMPANY = 'this email already belongs to another company';

export function invitationErrorMessage(error: unknown, t: TFunction): string {
  if (!(error instanceof Error)) {
    return t('common.errors.internalServerError');
  }
  const code = readErrorCode((error as { response?: unknown }).response);
  if (code === ERROR_CODE_EMAIL_BELONGS_TO_OTHER_COMPANY || error.message.toLowerCase().includes(EMAIL_BELONGS_TO_OTHER_COMPANY)) {
    return t('invitation.errors.emailBelongsToOtherCompany');
  }
  return error.message;
}
