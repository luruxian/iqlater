// 职责: 确认并批量删除选中的 API Key；后端整体校验，任一无权即全部不删。
// 关联文件:
//   frontend/src/features/apikeys/data/apikeys.ts
//   frontend/src/features/apikeys/context/apikeys-context.tsx
//   frontend/src/features/apikeys/components/apikeys-table.tsx
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md

'use client';

import { IconTrash } from '@tabler/icons-react';
import { useTranslation } from 'react-i18next';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { useApiKeysContext } from '../context/apikeys-context';
import { useBulkDeleteApiKeys } from '../data/apikeys';

export function ApiKeysBulkDeleteDialog() {
  const { t } = useTranslation();
  const { isDialogOpen, closeDialog, selectedApiKeys, resetRowSelection, setSelectedApiKeys } = useApiKeysContext();
  const bulkDeleteApiKeys = useBulkDeleteApiKeys();

  if (!selectedApiKeys || selectedApiKeys.length === 0) return null;

  const handleBulkDelete = async () => {
    try {
      await bulkDeleteApiKeys.mutateAsync(selectedApiKeys.map((apiKey) => apiKey.id));
      resetRowSelection();
      setSelectedApiKeys([]);
      closeDialog();
    } catch (_error) {
      // The mutation's onError already shows the error.
    }
  };

  return (
    <ConfirmDialog
      open={isDialogOpen.bulkDelete}
      onOpenChange={() => closeDialog('bulkDelete')}
      handleConfirm={handleBulkDelete}
      disabled={bulkDeleteApiKeys.isPending}
      destructive
      title={
        <span className='text-destructive'>
          <IconTrash className='stroke-destructive mr-1 inline-block' size={18} />
          {t('apikeys.dialogs.bulkDelete.title')}
        </span>
      }
      desc={t('apikeys.dialogs.bulkDelete.description', { count: selectedApiKeys.length })}
      confirmText={t('common.buttons.delete')}
      cancelBtnText={t('common.buttons.cancel')}
    />
  );
}
