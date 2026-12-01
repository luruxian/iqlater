// 职责: 把邀请注册接口返回的错误转换为本地化提示。
// 关联文件:
//   internal/server/biz/invitation.go
//   frontend/src/features/auth/sign-up/components/sign-up-form.tsx
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 注意事项:
//   后端只返回英文错误文本（biz.ErrEmailBelongsToOtherCompany），这里按原文匹配；改后端文案时要同步。
import type { TFunction } from 'i18next';

const EMAIL_BELONGS_TO_OTHER_COMPANY = 'this email already belongs to another company';

export function invitationErrorMessage(error: unknown, t: TFunction): string {
  if (!(error instanceof Error)) {
    return t('common.errors.internalServerError');
  }
  if (error.message.toLowerCase().includes(EMAIL_BELONGS_TO_OTHER_COMPANY)) {
    return t('invitation.errors.emailBelongsToOtherCompany');
  }
  return error.message;
}
