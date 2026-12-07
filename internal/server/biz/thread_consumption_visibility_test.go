// 职责: 验证部门成员按消耗排序、筛选高消耗会话时，真实权限策略只返回含本人请求的会话。
// 关联文件:
//   internal/ent/schema/thread.go
//   internal/scopes/rule_user_project_scope_requests.go
//   internal/server/biz/pg_test_helper_test.go
// 注意事项:
//   只用 PostgreSQL 测试库；未设置 AXONHUB_TEST_PG_DSN 时跳过。
//   查询必须用成员的用户上下文（不加测试 bypass），否则测的不是隐私策略。

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/thread"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/scopes"
)

func TestHighConsumption_MemberSortSeesOnlyOwnThreads(t *testing.T) {
	client := newPGTestClient(t)
	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	co := client.Company.Create().SetName("co").SaveX(seed)
	proj := client.Project.Create().SetName("dept").SetStatus(project.StatusActive).SetCompanyID(co.ID).SaveX(seed)

	mkMember := func(email string) *ent.User {
		u := client.User.Create().SetEmail(email).SetPassword("x").SetStatus(user.StatusActivated).
			SetCompanyID(co.ID).SaveX(seed)
		client.UserProject.Create().SetUserID(u.ID).SetProjectID(proj.ID).
			SetScopes([]string{string(scopes.ScopeReadRequests)}).SaveX(seed)

		return u
	}
	memberA := mkMember("a@dept.test")
	memberB := mkMember("b@dept.test")

	seq := 0
	mkThread := func(owner *ent.User, cost float64, mark thread.HighConsumption) *ent.Thread {
		seq++
		th := client.Thread.Create().SetProjectID(proj.ID).SetThreadID("t" + string(rune('a'+seq))).
			SetTotalCost(cost).SetHighConsumption(mark).SaveX(seed)
		tr := client.Trace.Create().SetProjectID(proj.ID).SetThreadID(th.ID).
			SetTraceID("tr" + string(rune('a'+seq))).SetKind(trace.KindUser).SaveX(seed)
		client.Request.Create().SetProjectID(proj.ID).SetTraceID(tr.ID).SetUserID(owner.ID).SetModelID("m").
			SetRequestBody(objects.JSONRawMessage(`{}`)).SetStatus(request.StatusCompleted).SaveX(seed)

		return th
	}

	aCost := mkThread(memberA, 5, thread.HighConsumptionCost)
	aTokens := mkThread(memberA, 2, thread.HighConsumptionTokens)
	mkThread(memberA, 100, thread.HighConsumptionNone)
	mkThread(memberB, 50, thread.HighConsumptionBoth)
	mkThread(memberB, 10, thread.HighConsumptionCost)

	loaded := client.User.Query().Where(user.IDEQ(memberA.ID)).WithRoles().WithProjectUsers().OnlyX(seed)
	ctx := authz.NewUserContext(ent.NewContext(context.Background(), client), memberA.ID)
	ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: co.ID})
	ctx = contexts.WithProjectID(ctx, proj.ID)
	ctx = contexts.WithUser(ctx, loaded)

	got, err := client.Thread.Query().
		Where(thread.HighConsumptionNEQ(thread.HighConsumptionNone)).
		Order(ent.Desc(thread.FieldTotalCost)).
		All(ctx)
	require.NoError(t, err)

	ids := make([]int, len(got))
	for i, th := range got {
		ids[i] = th.ID
	}

	require.Equal(t, []int{aCost.ID, aTokens.ID}, ids)
}
