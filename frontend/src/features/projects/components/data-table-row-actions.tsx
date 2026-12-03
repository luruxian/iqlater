import React from 'react';
import { DotsHorizontalIcon } from '@radix-ui/react-icons';
import { Row } from '@tanstack/react-table';
import { IconEdit, IconSettings, IconTrash } from '@tabler/icons-react';
import { useTranslation } from 'react-i18next';
import { usePermissions } from '@/hooks/usePermissions';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useProjectsContext } from '../context/projects-context';
import { useSetProjectSpendSuspended } from '../data/project-budgets';
import { ProjectRow as Project } from '../data/schema';
import { ProjectSuspendDialog } from './project-suspend-dialog';
import { IconPlayerPause, IconPlayerPlay } from '@tabler/icons-react';

interface DataTableRowActionsProps {
  row: Row<Project>;
}

export function DataTableRowActions({ row }: DataTableRowActionsProps) {
  const { t } = useTranslation();
  const project = row.original;
  const { setEditingProject, setArchivingProject, setActivatingProject, setDeletingProject, setProfilesProject } = useProjectsContext();
  const { projectPermissions } = usePermissions();
  const [open, setOpen] = React.useState(false);
  const [suspendOpen, setSuspendOpen] = React.useState(false);
  const setSuspended = useSetProjectSpendSuspended();
  // budget 仅在公司管理员视图下由列表合并进来；归档部门不提供暂停/恢复。
  const budget = project.budget;
  const canSuspend = !!budget && project.status === 'active';

  // Don't show menu if user has no permissions
  if (!projectPermissions.canWrite && !projectPermissions.canDelete) {
    return null;
  }

  const handleProfiles = () => {
    setOpen(false);
    setTimeout(() => setProfilesProject(project), 0);
  };

  const handleEdit = () => {
    setOpen(false);
    setTimeout(() => setEditingProject(project), 0);
  };

  const handleArchive = () => {
    setOpen(false);
    setTimeout(() => setArchivingProject(project), 0);
  };

  const handleActivate = () => {
    setOpen(false);
    setTimeout(() => setActivatingProject(project), 0);
  };

  const handleDelete = () => {
    setOpen(false);
    setTimeout(() => setDeletingProject(project), 0);
  };

  return (
    <>
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <DropdownMenuTrigger asChild>
        <Button variant='ghost' className='data-[state=open]:bg-muted flex h-8 w-8 p-0'>
          <DotsHorizontalIcon className='h-4 w-4' />
          <span className='sr-only'>{t('common.actions.openMenu')}</span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align='end' className='w-[160px]'>
        {/* Profiles - requires write permission */}


        {/* Edit - requires write permission */}
        {projectPermissions.canEdit && (
          <DropdownMenuItem onClick={handleEdit}>
            <IconEdit className='mr-2 h-4 w-4' />
            {t('common.actions.edit')}
          </DropdownMenuItem>
        )}

        {projectPermissions.canWrite && (
          <DropdownMenuItem onClick={handleProfiles}>
            <IconSettings className='mr-2 h-4 w-4' />
            {t('projects.profiles.title')}
          </DropdownMenuItem>
        )}

        {projectPermissions.canEdit && projectPermissions.canWrite && <DropdownMenuSeparator />}

        {/* Archive - requires write permission, only for active projects */}
        {projectPermissions.canWrite && project.status === 'active' && (
          <DropdownMenuItem onClick={handleArchive} className='text-destructive focus:text-destructive'>
            <IconTrash className='mr-2 h-4 w-4' />
            {t('common.buttons.archive')}
          </DropdownMenuItem>
        )}

        {/* Activate - requires write permission, only for archived projects */}
        {projectPermissions.canWrite && project.status === 'archived' && (
          <DropdownMenuItem onClick={handleActivate}>
            <IconEdit className='mr-2 h-4 w-4' />
            {t('common.buttons.activate')}
          </DropdownMenuItem>
        )}

        {canSuspend && !budget.suspended && (
          <DropdownMenuItem
            onClick={() => {
              setOpen(false);
              setTimeout(() => setSuspendOpen(true), 0);
            }}
          >
            <IconPlayerPause className='mr-2 h-4 w-4' />
            {t('projects.budget.suspend')}
          </DropdownMenuItem>
        )}
        {canSuspend && budget.suspended && (
          <DropdownMenuItem onClick={() => setSuspended.mutate({ projectID: budget.projectID, suspended: false })}>
            <IconPlayerPlay className='mr-2 h-4 w-4' />
            {t('projects.budget.resume')}
          </DropdownMenuItem>
        )}

        {/* Delete - requires owner permission */}
        {projectPermissions.canDelete && (
          <DropdownMenuItem onClick={handleDelete} className='text-destructive focus:text-destructive'>
            <IconTrash className='mr-2 h-4 w-4' />
            {t('common.actions.delete')}
          </DropdownMenuItem>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
    {canSuspend && (
      <ProjectSuspendDialog
        open={suspendOpen}
        onOpenChange={setSuspendOpen}
        projectID={budget.projectID}
        projectName={project.name}
      />
    )}
    </>
  );
}
