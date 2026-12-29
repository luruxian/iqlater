// 职责: Token 诊断设置页，由公司管理员为本公司的 AI 分析选择渠道和模型。
// 关联文件:
//   frontend/src/features/token-diagnosis-settings/components/ai-advisor-settings.tsx
//   frontend/src/routes/_authenticated/token-diagnosis-settings/index.tsx
//   frontend/src/locales/en/system.json
//   frontend/src/locales/zh-CN/system.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
import { useTranslation } from 'react-i18next';
import { Main } from '@/components/layout/main';
import { PageHeader } from '@/components/layout/page-header';
import { AIAdvisorSettings } from './components/ai-advisor-settings';

export default function TokenDiagnosisSettingsPage() {
  const { t } = useTranslation();
  return (
    <>
      <PageHeader title={t('system.aiAdvisor.title')} description={t('system.aiAdvisor.pageDescription')} />
      <Main>
        <AIAdvisorSettings />
      </Main>
    </>
  );
}
