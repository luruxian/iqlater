// 职责: Token 诊断设置页路由，只有本公司的公司管理员可访问，查看其他公司时也不能打开。
// 关联文件:
//   frontend/src/features/token-diagnosis-settings/index.tsx
//   frontend/src/components/route-guard.tsx
//   frontend/src/config/route-permission.ts
import { createFileRoute } from '@tanstack/react-router';
import { RouteGuard } from '@/components/route-guard';
import TokenDiagnosisSettingsPage from '@/features/token-diagnosis-settings';

function ProtectedTokenDiagnosisSettings() {
  return (
    <RouteGuard requireCompanyAdmin>
      <TokenDiagnosisSettingsPage />
    </RouteGuard>
  );
}

export const Route = createFileRoute('/_authenticated/token-diagnosis-settings/')({
  component: ProtectedTokenDiagnosisSettings,
});
