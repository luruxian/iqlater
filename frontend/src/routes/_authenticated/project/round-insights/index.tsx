// 职责: 声明 /project/round-insights 路由并套用项目与 read_requests 权限守卫。
// 关联文件:
//   frontend/src/features/round-insights/index.tsx
//   frontend/src/config/nav-items.ts
//   frontend/src/config/route-permission.ts

import { createFileRoute } from '@tanstack/react-router';
import { ProjectGuard } from '@/components/project-guard';
import { RouteGuard } from '@/components/route-guard';
import RoundInsightsPage from '@/features/round-insights';
import { insightSearch } from '@/features/round-insights/data/schema';

function ProtectedProjectRoundInsights() {
  return (
    <ProjectGuard>
      <RouteGuard requiredScopes={['read_requests']} scopeLevel="any">
        <RoundInsightsPage />
      </RouteGuard>
    </ProjectGuard>
  );
}

export const Route = createFileRoute('/_authenticated/project/round-insights/')({
  validateSearch: insightSearch,
  component: ProtectedProjectRoundInsights,
});
