// 职责: 验证按用户筛选用量统计时，仍包含该用户已删除 API Key 的历史用量。
// 关联文件:
//   internal/server/gql/analytics_helpers.go
//   internal/server/biz/api_key_delete.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package gql

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/objects"
)

func TestAnalyticsUserFilterKeepsDeletedKeys(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:analytics-deleted-key?mode=memory&_fk=0")
	defer client.Close()

	ctx := authz.WithTestBypass(ent.NewContext(t.Context(), client))
	resolver := &queryResolver{&Resolver{client: client}}

	u := client.User.Create().SetEmail("spender@test.com").SetPassword("x").SaveX(ctx)
	p := client.Project.Create().SetName("p").SaveX(ctx)
	live := client.APIKey.Create().SetKey("ah-live").SetName("live").SetType(apikey.TypePersonal).
		SetUserID(u.ID).SetProjectID(p.ID).SaveX(ctx)
	gone := client.APIKey.Create().SetKey("ah-gone").SetName("gone").SetType(apikey.TypePersonal).
		SetUserID(u.ID).SetProjectID(p.ID).SaveX(ctx)

	require.NoError(t, client.APIKey.DeleteOneID(gone.ID).Exec(ctx))

	ids, hasUserFilter := resolver.resolveFilterAPIKeyIDs(ctx, &AnalyticsFilter{
		UserIDs: []*objects.GUID{{Type: ent.TypeUser, ID: u.ID}},
	})
	require.True(t, hasUserFilter)
	require.ElementsMatch(t, []int{live.ID, gone.ID}, ids, "usage of a deleted key must still count for its user")
}
