// 职责: 公司管理页路由，只有平台管理员可访问，其他人看到无权限页。
// 关联文件:
//   frontend/src/features/companies/index.tsx
//   frontend/src/components/route-guard.tsx
//   frontend/src/config/route-permission.ts
import { createFileRoute } from '@tanstack/react-router';
import { RouteGuard } from '@/components/route-guard';
import CompaniesPage from '@/features/companies';

function ProtectedCompanies() {
  return (
    <RouteGuard requirePlatformAdmin>
      <CompaniesPage />
    </RouteGuard>
  );
}

export const Route = createFileRoute('/_authenticated/companies/')({
  component: ProtectedCompanies,
});
