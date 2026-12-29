// 职责: 验证部门请求排行不统计没有部门的用量（测试渠道、Token 诊断）。
// 关联文件:
//   internal/server/gql/dashboard.resolvers.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package gql

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
)

func TestTopRequestsProjects_IgnoresProjectless(t *testing.T) {
	client := pgtest.NewClient(t)
	defer client.Close()

	ctx := authz.WithTestBypass(ent.NewContext(t.Context(), client))
	resolver := &queryResolver{&Resolver{client: client}}

	addUsage := func(projectID int) {
		req := client.Request.Create().SetProjectID(projectID).SetModelID("m").SetFormat("openai/chat_completions").
			SetStatus(request.StatusCompleted).SetRequestBody([]byte(`{}`)).SaveX(ctx)
		client.UsageLog.Create().SetRequestID(req.ID).SetProjectID(projectID).SetModelID("m").SaveX(ctx)
	}

	for i := range 10 {
		addUsage(client.Project.Create().SetName(fmt.Sprintf("p%d", i)).SaveX(ctx).ID)
	}

	for range 5 {
		addUsage(0)
	}

	rows, err := resolver.TopRequestsProjects(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 10, "usage without a department must not take a place in the ranking")
}
