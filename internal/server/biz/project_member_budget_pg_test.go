// 职责: 在 PostgreSQL 上验证普通成员查询本人部门预算与本月花费。
// 关联文件:
//   internal/server/biz/project_member_budget.go
//   internal/server/biz/project_member_budget_test.go
//   internal/server/biz/pg_test_helper_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   非负责人会多一个按本人过滤的条件；SQLite 接受 ? 占位符，只有 PostgreSQL 能暴露占位符拼错的问题。

package biz

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/pkg/xcache"
)

func TestListProjectMemberBudgets_MemberSeesOnlyOwnRow_Postgres(t *testing.T) {
	client := newPGTestClient(t)
	svc := &UserService{
		UserCache:           xcache.NewFromConfig[ent.User](xcache.Config{Mode: xcache.ModeMemory}),
		permissionValidator: NewPermissionValidator(),
		AbstractService:     &AbstractService{db: client},
	}
	f := setupMemberBudgetFixtureOn(t, svc, client)
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

	f.addUsage(t, f.projectA, f.emp.ID, f.empKey.ID, fp(3), now.Add(-time.Hour))
	f.addUsage(t, f.projectA, 0, f.empKey.ID, fp(2), now.Add(-time.Hour))
	f.addUsage(t, f.projectA, f.peer.ID, 0, fp(9), now.Add(-time.Hour))

	rows, err := f.svc.listProjectMemberBudgetsAt(f.callerCtx(t, f.emp), f.projectA.ID, now, time.UTC)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, f.emp.ID, rows[0].UserID)
	require.InDelta(t, 5.0, rows[0].MonthSpent, 1e-9)

	rows, err = f.svc.listProjectMemberBudgetsAt(f.callerCtx(t, f.owner), f.projectA.ID, now, time.UTC)
	require.NoError(t, err)
	require.Len(t, rows, 3)
}
