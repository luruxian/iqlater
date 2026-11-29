// 职责: 验证请求日志按员工筛选的 RequestWhereInput 能同时命中 user_id 与 API Key 创建人两种归属。
// 关联文件:
//   internal/ent/schema/request.go
//   internal/scopes/rule_user_project_scope_requests.go
//   frontend/src/features/requests/utils/employee-filter.ts
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/ent-graphql.md

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/request"
)

func TestRequestWhereInputFiltersByEmployee(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:request-employee-filter?mode=memory&_fk=0")
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	alice := client.User.Create().SetEmail("alice@example.com").SetPassword("x").SaveX(ctx)
	bob := client.User.Create().SetEmail("bob@example.com").SetPassword("x").SaveX(ctx)
	aliceKey := client.APIKey.Create().SetName("alice-key").SetKey("ak-alice").SetUserID(alice.ID).SaveX(ctx)
	bobKey := client.APIKey.Create().SetName("bob-key").SetKey("ak-bob").SetUserID(bob.ID).SaveX(ctx)

	newRequest := func(source request.Source) *ent.RequestCreate {
		return client.Request.Create().SetModelID("m").SetSource(source).SetStatus(request.StatusCompleted).SetRequestBody([]byte(`{}`))
	}
	playground := newRequest(request.SourcePlayground).SetUserID(alice.ID).SaveX(ctx)
	attributedAPI := newRequest(request.SourceAPI).SetAPIKeyID(aliceKey.ID).SetUserID(alice.ID).SaveX(ctx)
	// Rows stored before requests.user_id was populated only reach the user through the key.
	legacyAPI := newRequest(request.SourceAPI).SetAPIKeyID(aliceKey.ID).SaveX(ctx)
	newRequest(request.SourceAPI).SetAPIKeyID(bobKey.ID).SetUserID(bob.ID).SaveX(ctx)
	newRequest(request.SourcePlayground).SetUserID(bob.ID).SaveX(ctx)

	where := &ent.RequestWhereInput{Or: []*ent.RequestWhereInput{
		{UserIDIn: []int{alice.ID}},
		{HasAPIKeyWith: []*ent.APIKeyWhereInput{{UserIDIn: []int{alice.ID}}}},
	}}
	query, err := where.Filter(client.Request.Query())
	require.NoError(t, err)

	ids := query.Order(ent.Asc(request.FieldID)).IDsX(ctx)
	require.Equal(t, []int{playground.ID, attributedAPI.ID, legacyAPI.ID}, ids)
}
