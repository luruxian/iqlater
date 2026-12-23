// 职责: 声明 /project/round-insights/$traceId 详情路由并套用项目与 read_requests 权限守卫。
// 关联文件:
//   frontend/src/features/round-insights/components/round-detail-page.tsx
//   frontend/src/routes/_authenticated/project/round-insights/index.tsx

import { createFileRoute } from '@tanstack/react-router';
import { ProjectGuard } from '@/components/project-guard';
import { RouteGuard } from '@/components/route-guard';
import { RoundDetailPage } from '@/features/round-insights/components/round-detail-page';
import { insightSearch } from '@/features/round-insights/data/schema';

function ProtectedRoundInsightDetail() {
  return (
    <ProjectGuard>
      <RouteGuard requiredScopes={['read_requests']} scopeLevel="any">
        <RoundDetailPage />
      </RouteGuard>
    </ProjectGuard>
  );
}

export const Route = createFileRoute('/_authenticated/project/round-insights/$traceId')({
  validateSearch: insightSearch,
  component: ProtectedRoundInsightDetail,
});
