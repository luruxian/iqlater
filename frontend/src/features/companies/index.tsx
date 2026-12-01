// 职责: 平台管理员的公司管理页：列出公司（名称、状态、用户数、创建时间），新建、停用 / 恢复，生成公司管理员邀请链接。
// 关联文件:
//   frontend/src/features/companies/data/companies.ts
//   frontend/src/features/companies/components/create-company-dialog.tsx
//   frontend/src/features/companies/components/company-admin-invite-dialog.tsx
//   frontend/src/routes/_authenticated/companies/index.tsx
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   平台公司不能被停用，界面上不提供停用按钮。
//   这些操作在别家公司只读视图里仍然可用（后端单独放行），按钮不跟随只读状态禁用。
import { useState } from 'react';
import { format } from 'date-fns';
import { IconMailPlus, IconPlayerPause, IconPlayerPlay, IconPlus } from '@tabler/icons-react';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Main } from '@/components/layout/main';
import { PageHeader } from '@/components/layout/page-header';
import { CompanyAdminInviteDialog } from './components/company-admin-invite-dialog';
import { CreateCompanyDialog } from './components/create-company-dialog';
import { useCompanies, useSetCompanyStatus, type Company } from './data/companies';

export default function CompaniesPage() {
  const { t } = useTranslation();
  const { data: companies = [], isLoading } = useCompanies();
  const setCompanyStatus = useSetCompanyStatus();
  const [isCreateOpen, setIsCreateOpen] = useState(false);
  const [inviteCompany, setInviteCompany] = useState<Company | null>(null);
  const [statusCompany, setStatusCompany] = useState<Company | null>(null);

  const suspending = statusCompany?.status === 'active';

  const confirmStatusChange = async () => {
    if (!statusCompany) return;
    try {
      await setCompanyStatus.mutateAsync({ id: statusCompany.id, status: suspending ? 'suspended' : 'active' });
      setStatusCompany(null);
    } catch {
      // The mutation already reported the error.
    }
  };

  return (
    <>
      <PageHeader
        title={t('companies.title')}
        description={t('companies.description')}
        actions={
          <Button data-testid='create-company-button' onClick={() => setIsCreateOpen(true)}>
            <IconPlus className='mr-2 h-4 w-4' />
            {t('companies.create')}
          </Button>
        }
      />

      <Main fixed>
        <div className='overflow-auto rounded-md border'>
          <Table data-testid='companies-table'>
            <TableHeader>
              <TableRow>
                <TableHead>{t('companies.name')}</TableHead>
                <TableHead>{t('companies.statusLabel')}</TableHead>
                <TableHead>{t('companies.userCount')}</TableHead>
                <TableHead>{t('common.columns.createdAt')}</TableHead>
                <TableHead className='text-right'>{t('companies.actions')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {companies.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={5} className='text-muted-foreground h-24 text-center'>
                    {isLoading ? t('common.buttons.processing') : t('companies.empty')}
                  </TableCell>
                </TableRow>
              ) : (
                companies.map(({ company, userCount }) => (
                  <TableRow key={company.id} data-testid='company-row'>
                    <TableCell className='font-medium'>
                      <div className='flex items-center gap-2'>
                        <span>{company.name}</span>
                        {company.isPlatform && <Badge variant='outline'>{t('companies.platform')}</Badge>}
                      </div>
                    </TableCell>
                    <TableCell>
                      <Badge variant={company.status === 'active' ? 'default' : 'secondary'}>{t(`companies.status.${company.status}`)}</Badge>
                    </TableCell>
                    <TableCell>{userCount}</TableCell>
                    <TableCell className='text-muted-foreground'>{format(new Date(company.createdAt), 'yyyy-MM-dd HH:mm')}</TableCell>
                    <TableCell>
                      <div className='flex justify-end gap-2'>
                        {!company.isPlatform && (
                          <Button
                            variant='outline'
                            size='sm'
                            data-testid='company-invite-admin-button'
                            disabled={company.status !== 'active'}
                            onClick={() => setInviteCompany(company)}
                          >
                            <IconMailPlus className='mr-1 h-4 w-4' />
                            {t('companies.inviteAdmin')}
                          </Button>
                        )}
                        {!company.isPlatform && (
                          <Button variant='outline' size='sm' data-testid='company-status-button' onClick={() => setStatusCompany(company)}>
                            {company.status === 'active' ? (
                              <IconPlayerPause className='mr-1 h-4 w-4' />
                            ) : (
                              <IconPlayerPlay className='mr-1 h-4 w-4' />
                            )}
                            {company.status === 'active' ? t('companies.suspend') : t('companies.restore')}
                          </Button>
                        )}
                      </div>
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </div>
      </Main>

      <CreateCompanyDialog open={isCreateOpen} onOpenChange={setIsCreateOpen} />
      <CompanyAdminInviteDialog company={inviteCompany} onOpenChange={(open) => !open && setInviteCompany(null)} />
      <ConfirmDialog
        open={!!statusCompany}
        onOpenChange={(open) => !open && setStatusCompany(null)}
        title={suspending ? t('companies.suspend') : t('companies.restore')}
        desc={
          suspending
            ? t('companies.confirm.suspend', { name: statusCompany?.name ?? '' })
            : t('companies.confirm.restore', { name: statusCompany?.name ?? '' })
        }
        confirmText={suspending ? t('companies.suspend') : t('companies.restore')}
        cancelBtnText={t('common.buttons.cancel')}
        destructive={suspending}
        isLoading={setCompanyStatus.isPending}
        handleConfirm={confirmStatusChange}
      />
    </>
  );
}
