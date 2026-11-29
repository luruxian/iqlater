// 职责: 成员在当前部门的停用/恢复操作，停用前需二次确认，恢复直接生效。
// 关联文件:
//   frontend/src/features/usage-statistics/data/member-budgets.ts
//   frontend/src/components/confirm-dialog.tsx
//   frontend/src/locales/en/base.json
//   frontend/src/locales/zh-CN/base.json
// 遵循的 Rules:
//   .agents/rules/frontend-general.md
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { useSetProjectMemberSuspended } from '../data/member-budgets';

interface MemberStatusActionProps {
  userId: string;
  userName: string;
  suspended: boolean;
  isOwner: boolean;
  isSelf: boolean;
}

export function MemberStatusAction({ userId, userName, suspended, isOwner, isSelf }: MemberStatusActionProps) {
  const { t } = useTranslation();
  const mutation = useSetProjectMemberSuspended();
  const [confirmOpen, setConfirmOpen] = useState(false);

  if (isOwner || isSelf) return null;

  return (
    <>
      <Button
        variant='ghost'
        size='sm'
        className='h-8 px-2'
        disabled={mutation.isPending}
        onClick={() => {
          if (suspended) {
            mutation.mutate({ userID: userId, suspended: false });
          } else {
            setConfirmOpen(true);
          }
        }}
      >
        {suspended ? t('usageStats.budget.restore') : t('usageStats.budget.suspend')}
      </Button>
      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title={t('usageStats.budget.suspendConfirmTitle', { name: userName })}
        desc={t('usageStats.budget.suspendConfirmDesc')}
        confirmText={t('usageStats.budget.suspend')}
        cancelBtnText={t('common.buttons.cancel')}
        destructive
        isLoading={mutation.isPending}
        handleConfirm={() => {
          mutation.mutate(
            { userID: userId, suspended: true },
            { onSuccess: () => setConfirmOpen(false) }
          );
        }}
      />
    </>
  );
}
