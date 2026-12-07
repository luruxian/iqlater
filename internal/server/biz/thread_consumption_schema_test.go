// 职责: 校验 threads 表窗口内消耗汇总列的默认值。
// 关联文件:
//   internal/ent/schema/thread.go
//   internal/server/biz/pg_test_helper_test.go

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/thread"
)

func TestThreadSchema_ConsumptionDefaults(t *testing.T) {
	client := newPGTestClient(t)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	proj := client.Project.Create().SetName("dept").SetStatus(project.StatusActive).SaveX(ctx)
	created := client.Thread.Create().SetProjectID(proj.ID).SetThreadID("session-1").SaveX(ctx)
	th := client.Thread.GetX(ctx, created.ID)

	require.Zero(t, th.UserTurnCount)
	require.Zero(t, th.TotalTokens)
	require.Zero(t, th.TotalCost)
	require.Zero(t, th.UnpricedCallCount)
	require.Zero(t, th.CostPerTurn)
	require.Zero(t, th.TokensPerTurn)
	require.Nil(t, th.LastUsageAt)
	require.Nil(t, th.UsageRefreshedAt)
	require.Equal(t, thread.HighConsumptionNone, th.HighConsumption)
}
