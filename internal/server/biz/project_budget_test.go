// 职责: 验证部门预算的暂停判定与预警阈值默认值。
// 关联文件:
//   internal/server/biz/project_budget.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package biz

import (
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
)

func TestProjectSpendSuspended(t *testing.T) {
	require.False(t, ProjectSpendSuspended(nil))
	require.False(t, ProjectSpendSuspended(&ent.Project{}))
	require.True(t, ProjectSpendSuspended(&ent.Project{SpendSuspendedAt: lo.ToPtr(time.Now())}))
}

func TestEffectiveWarnPercent(t *testing.T) {
	require.Equal(t, 80, effectiveWarnPercent(&ent.Project{}))
	require.Equal(t, 90, effectiveWarnPercent(&ent.Project{BudgetWarnPercent: lo.ToPtr(90)}))
}
