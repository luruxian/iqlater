// 职责: 确认并删除单个 API Key，提示删除后立即失效且不可恢复。
// 关联文件:
//   frontend/src/features/apikeys/data/apikeys.ts
//   frontend/src/features/apikeys/context/apikeys-context.tsx
//   frontend/src/features/apikeys/components/data-table-row-actions.tsx
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md

'use client';

import { IconAlertTriangle, IconTrash } from '@tabler/icons-react';
import { useTranslation } from 'react-i18next';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { useApiKeysContext } from '../context/apikeys-context';
import { useDeleteApiKey } from '../data/apikeys';

export function ApiKeysDeleteDialog() {
  const { t } = useTranslation();
  const { isDialogOpen, closeDialog, selectedApiKey, resetRowSelection } = useApiKeysContext();
  const deleteApiKey = useDeleteApiKey();

  if (!selectedApiKey) return null;

  const handleDelete = async () => {
    try {
      await deleteApiKey.mutateAsync(selectedApiKey.id);
      closeDialog('delete');
      resetRowSelection();
    } catch (_error) {
      // The mutation's onError already shows the error.
    }
  };

  return (
    <ConfirmDialog
      open={isDialogOpen.delete}
      onOpenChange={() => closeDialog('delete')}
      handleConfirm={handleDelete}
      disabled={deleteApiKey.isPending}
      destructive
      title={
        <span className='text-destructive'>
          <IconTrash className='stroke-destructive mr-1 inline-block' size={18} />
          {t('apikeys.dialogs.delete.title')}
        </span>
      }
      desc={
        <div className='space-y-3'>
          <p>{t('apikeys.dialogs.delete.description', { name: selectedApiKey.name })}</p>
          <div className='border-destructive/30 bg-destructive/10 flex items-start space-x-2 rounded-md border p-3'>
            <IconAlertTriangle className='text-destructive mt-0.5 h-4 w-4 flex-shrink-0' />
            <p className='text-destructive text-sm'>{t('apikeys.dialogs.delete.warning')}</p>
          </div>
        </div>
      }
      confirmText={t('common.buttons.delete')}
      cancelBtnText={t('common.buttons.cancel')}
    />
  );
}
