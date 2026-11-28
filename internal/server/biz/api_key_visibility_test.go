// 职责: 验证非项目所有者只能查询到自己创建的 API Key，项目所有者可以看到项目内全部 key。
// 关联文件:
//   internal/scopes/rule_personal_apikey.go
//   internal/server/biz/api_key_project_owner_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
)

// seedKey creates a key directly, bypassing service-level checks.
func (f *keyOwnerFixture) seedKey(t *testing.T, name string, owner *ent.User, keyType apikey.Type) *ent.APIKey {
	t.Helper()

	k, err := f.client.APIKey.Create().SetKey("ah-" + name).SetName(name).SetType(keyType).
		SetUserID(owner.ID).SetProjectID(f.project.ID).Save(f.setupCtx)
	require.NoError(t, err)

	return k
}

func TestMemberSeesOnlyOwnKeys(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	f.seedKey(t, "shared", f.owner, apikey.TypeUser)
	f.seedKey(t, "sa", f.owner, apikey.TypeServiceAccount)
	f.seedKey(t, "mine", f.employee, apikey.TypePersonal)
	f.seedKey(t, "theirs", f.colleague, apikey.TypePersonal)

	names := func(ctx context.Context) []string {
		keys, err := f.client.APIKey.Query().Order(ent.Asc(apikey.FieldName)).All(ctx)
		require.NoError(t, err)

		out := make([]string, 0, len(keys))
		for _, k := range keys {
			out = append(out, k.Name)
		}

		return out
	}

	require.Equal(t, []string{"mine"}, names(f.as(t, f.employee)))
	require.ElementsMatch(t, []string{"mine", "sa", "shared", "theirs"}, names(f.as(t, f.owner)))
}
