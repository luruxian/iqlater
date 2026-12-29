// 职责: 系统设置“平台 AI 分析”标签页（仅平台管理员）：加载设置，连接保存和测试连接动作。
// 关联文件:
//   frontend/src/features/system/components/platform-ai-form-view.tsx
//   frontend/src/features/system/data/platform-ai.ts
//   frontend/src/features/system/pages.ts
//   frontend/src/locales/en/system.json
//   frontend/src/locales/zh-CN/system.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项: 标签页只对平台管理员显示（见 pages.ts 的 platformAdminOnly），后端同样校验；密钥只写，界面不保存也不显示。
'use client';

import { Loader2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { usePlatformAIAdvisorSettings, usePurgePlatformAIAdvice, useTestPlatformAIAdvisor, useUpdatePlatformAIAdvisorSettings } from '../data/platform-ai';
import { PlatformAIView } from './platform-ai-form-view';

export function PlatformAISettings() {
  const { t } = useTranslation();
  const { data: settings, isLoading, isError } = usePlatformAIAdvisorSettings(true);
  const update = useUpdatePlatformAIAdvisorSettings();
  const test = useTestPlatformAIAdvisor();
  const purge = usePurgePlatformAIAdvice();
  if (isLoading) {
    return (
      <div className='flex items-center justify-center p-8'>
        <Loader2 className='h-8 w-8 animate-spin' />
      </div>
    );
  }
  if (!settings) return isError ? <p className='text-destructive text-sm'>{t('system.platformAI.loadFailed')}</p> : null;
  return (
    <PlatformAIView
      settings={settings}
      saving={update.isPending}
      testing={test.isPending}
      testResult={test.data}
      onSave={async (input) => {
        try {
          await update.mutateAsync(input);
        } catch {
          // The mutation's onError already shows the message.
        }
      }}
      onTest={() => test.mutate()}
      onPurge={() => purge.mutateAsync()}
    />
  );
}
