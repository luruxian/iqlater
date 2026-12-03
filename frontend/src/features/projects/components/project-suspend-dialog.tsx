// 职责: 暂停部门调用前的二次确认框。
// 关联文件:
//   frontend/src/features/projects/data/project-budgets.ts
//   frontend/src/features/projects/components/data-table-row-actions.tsx
//   frontend/src/locales/en/projects.json
//   frontend/src/locales/zh-CN/projects.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md

import { useTranslation } from 'react-i18next';
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog';
import { useSetProjectSpendSuspended } from '../data/project-budgets';

interface ProjectSuspendDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectID: string;
  projectName: string;
}

export function ProjectSuspendDialog({ open, onOpenChange, projectID, projectName }: ProjectSuspendDialogProps) {
  const { t } = useTranslation();
  const mutation = useSetProjectSpendSuspended();

  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t('projects.budget.suspendTitle', { name: projectName })}</AlertDialogTitle>
          <AlertDialogDescription>{t('projects.budget.suspendConfirm')}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t('common.buttons.cancel')}</AlertDialogCancel>
          <AlertDialogAction onClick={() => mutation.mutate({ projectID, suspended: true })}>
            {t('projects.budget.suspend')}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
