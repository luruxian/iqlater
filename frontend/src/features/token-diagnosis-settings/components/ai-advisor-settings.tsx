// 职责: Token 诊断设置页的内容：加载设置和可选渠道，连接保存、测试连接和清空建议动作。
// 关联文件:
//   frontend/src/features/token-diagnosis-settings/components/ai-advisor-form-view.tsx
//   frontend/src/features/token-diagnosis-settings/data/ai-advisor.ts
//   frontend/src/features/token-diagnosis-settings/index.tsx
//   frontend/src/locales/en/system.json
//   frontend/src/locales/zh-CN/system.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
import { Loader2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useAIAdvisorChannels, useAIAdvisorSettings, usePurgeAIAdvice, useTestAIAdvisor, useUpdateAIAdvisorSettings } from '../data/ai-advisor';
import { AIAdvisorView } from './ai-advisor-form-view';

export function AIAdvisorSettings() {
  const { t } = useTranslation();
  const { data: settings, isError } = useAIAdvisorSettings();
  const { data: channels, isError: channelsFailed } = useAIAdvisorChannels();
  const update = useUpdateAIAdvisorSettings();
  const test = useTestAIAdvisor();
  const purge = usePurgeAIAdvice();
  if (!settings || !channels) {
    if (isError || channelsFailed) return <p className='text-destructive text-sm'>{t('system.aiAdvisor.loadFailed')}</p>;
    return (
      <div className='flex items-center justify-center p-8'>
        <Loader2 className='h-8 w-8 animate-spin' />
      </div>
    );
  }
  return (
    <AIAdvisorView
      settings={settings}
      channels={channels}
      saving={update.isPending}
      testing={test.isPending}
      testResult={test.data}
      onSave={(input) => update.mutateAsync(input)}
      onTest={() => test.mutate()}
      onPurge={() => purge.mutateAsync()}
    />
  );
}
