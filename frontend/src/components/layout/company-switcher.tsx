// 职责: 顶栏的公司切换器（仅平台管理员且公司数大于 1 时显示）和别家公司只读提示条。
// 关联文件:
//   frontend/src/stores/companyStore.ts
//   frontend/src/stores/projectStore.ts
//   frontend/src/features/companies/data/companies.ts
//   frontend/src/components/layout/app-header.tsx
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   切换公司时必须先清空选中的部门，再 queryClient.clear()：上一家公司的部门 ID 带到新公司会被后端 403，
//   缓存里的上一家公司数据也不能继续显示。布局按当前公司 key 重新挂载，查询随之重新拉取。
//   选回本人公司时存 null，请求不再带 X-Company-ID。
import { Building2, Check, ChevronsUpDown, Eye } from 'lucide-react';
import { useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { useAuthStore } from '@/stores/authStore';
import { useCompanyStore, useForeignCompanyId } from '@/stores/companyStore';
import { useProjectStore } from '@/stores/projectStore';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useCompanies } from '@/features/companies/data/companies';

function useIsPlatformAdmin(): boolean {
  return useAuthStore((state) => state.auth.user?.isPlatformAdmin === true);
}

export function useSwitchCompany() {
  const queryClient = useQueryClient();
  const ownCompanyId = useAuthStore((state) => state.auth.user?.companyID);

  return (companyId: string) => {
    const next = companyId === ownCompanyId ? null : companyId;
    if (next === useCompanyStore.getState().selectedCompanyId) {
      return;
    }
    useProjectStore.getState().clearSelectedProjectId();
    useCompanyStore.getState().setSelectedCompanyId(next);
    queryClient.clear();
  };
}

export function CompanySwitcher() {
  const { t } = useTranslation();
  const isPlatformAdmin = useIsPlatformAdmin();
  const ownCompanyId = useAuthStore((state) => state.auth.user?.companyID);
  const foreignCompanyId = useForeignCompanyId();
  const { data: companies = [] } = useCompanies({ enabled: isPlatformAdmin });
  const switchCompany = useSwitchCompany();

  if (!isPlatformAdmin || companies.length <= 1) {
    return null;
  }

  const currentId = foreignCompanyId ?? ownCompanyId;
  const current = companies.find(({ company }) => company.id === currentId)?.company;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant='ghost' size='sm' className='h-8 gap-1 px-2' data-testid='company-switcher' aria-label={t('companies.switcher.label')}>
          <Building2 className='size-4' />
          <span className='max-w-40 truncate text-sm font-medium'>{current?.name ?? t('companies.switcher.label')}</span>
          <ChevronsUpDown className='text-muted-foreground size-3' />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent className='min-w-56 rounded-lg' align='start' sideOffset={4}>
        <DropdownMenuLabel className='text-muted-foreground text-xs'>{t('companies.switcher.label')}</DropdownMenuLabel>
        {companies.map(({ company }) => (
          <DropdownMenuItem
            key={company.id}
            className='gap-2 p-2'
            data-testid={company.id === ownCompanyId ? 'company-switcher-own' : undefined}
            onClick={() => switchCompany(company.id)}
          >
            <span className='flex-1 truncate'>{company.name}</span>
            {company.status === 'suspended' && <Badge variant='secondary'>{t('companies.status.suspended')}</Badge>}
            {company.id === currentId && <Check className='size-4' />}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export function CompanyReadOnlyBanner() {
  const { t } = useTranslation();
  const isPlatformAdmin = useIsPlatformAdmin();
  const foreignCompanyId = useForeignCompanyId();
  const { data: companies } = useCompanies({ enabled: isPlatformAdmin });

  if (!foreignCompanyId) {
    return null;
  }

  const name = companies?.find(({ company }) => company.id === foreignCompanyId)?.company.name ?? '';

  return (
    <Alert
      role='status'
      data-testid='company-readonly-banner'
      className='w-auto max-w-80 border-amber-300 bg-amber-50 px-3 py-1 text-amber-900 dark:border-amber-700 dark:bg-amber-950 dark:text-amber-100'
    >
      <Eye className='size-4' />
      <AlertDescription className='truncate text-xs text-inherit'>{t('companies.readOnlyBanner', { name })}</AlertDescription>
    </Alert>
  );
}
