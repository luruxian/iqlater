// 职责: 验证非项目所有者（含其创建的 OpenAPI key）只能查询到自己创建的 API Key，所有者与系统级管理员可看全部。
// 关联文件:
//   internal/scopes/rule_personal_apikey.go
//   internal/server/biz/api_key_project_owner_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package biz

import (
	"context"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/role"
	"github.com/looplj/axonhub/internal/ent/user"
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

// openAPIContext mimics the OpenAPI middleware: an API key principal and no user.
func (f *keyOwnerFixture) openAPIContext(sa *ent.APIKey) context.Context {
	ctx := authz.NewAPIKeyContext(ent.NewContext(context.Background(), f.client), sa.ID, f.project.ID)
	ctx = contexts.WithAPIKey(ctx, sa)

	return contexts.WithProjectID(ctx, f.project.ID)
}

func (f *keyOwnerFixture) keyNames(t *testing.T, ctx context.Context) []string {
	t.Helper()

	keys, err := f.client.APIKey.Query().Order(ent.Asc(apikey.FieldName)).All(ctx)
	require.NoError(t, err)

	return lo.Map(keys, func(k *ent.APIKey, _ int) string { return k.Name })
}

func (f *keyOwnerFixture) serviceAccount(t *testing.T, name string, creator *ent.User, withCreator bool) *ent.APIKey {
	t.Helper()

	sa, err := f.client.APIKey.Create().SetKey("ah-"+name).SetName(name).SetType(apikey.TypeServiceAccount).
		SetUserID(creator.ID).SetProjectID(f.project.ID).SetScopes([]string{"read_api_keys"}).Save(f.setupCtx)
	require.NoError(t, err)

	if withCreator {
		loaded, err := f.client.User.Query().Where(user.IDEQ(creator.ID)).WithRoles().WithProjectUsers().Only(f.setupCtx)
		require.NoError(t, err)
		sa.Edges.User = loaded
	}

	return sa
}

func TestOpenAPIMemberKeySeesOnlyCreatorKeys(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	f.seedKey(t, "shared", f.owner, apikey.TypeUser)
	f.seedKey(t, "mine", f.employee, apikey.TypePersonal)
	f.seedKey(t, "theirs-user", f.colleague, apikey.TypeUser)

	memberSA := f.serviceAccount(t, "emp-sa", f.employee, true)
	require.Equal(t, []string{"emp-sa"}, f.keyNames(t, f.openAPIContext(memberSA)),
		"a member's service account must not reveal other people's keys")

	ownerSA := f.serviceAccount(t, "owner-sa", f.owner, true)
	require.ElementsMatch(t, []string{"emp-sa", "owner-sa", "shared", "theirs-user"}, f.keyNames(t, f.openAPIContext(ownerSA)))
}

func TestOpenAPIKeyWithoutLoadedCreatorFailsClosed(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	f.seedKey(t, "theirs-user", f.colleague, apikey.TypeUser)

	ownerSA := f.serviceAccount(t, "owner-sa", f.owner, false)
	require.Equal(t, []string{"owner-sa"}, f.keyNames(t, f.openAPIContext(ownerSA)))
}

func TestSystemScopeAdminSeesAllProjectKeys(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	f.seedKey(t, "shared", f.owner, apikey.TypeUser)
	f.seedKey(t, "mine", f.employee, apikey.TypePersonal)

	admin, err := f.client.User.Create().SetEmail("admin@platform.test").SetPassword("x").SetStatus(user.StatusActivated).Save(f.setupCtx)
	require.NoError(t, err)
	adminRole, err := f.client.Role.Create().SetName("Key Admin").SetLevel(role.LevelSystem).
		SetScopes([]string{"read_api_keys", "write_api_keys"}).Save(f.setupCtx)
	require.NoError(t, err)
	require.NoError(t, f.client.User.UpdateOneID(admin.ID).AddRoleIDs(adminRole.ID).Exec(f.setupCtx))

	require.ElementsMatch(t, []string{"mine", "shared"}, f.keyNames(t, f.as(t, admin)),
		"system-level API key admins are not limited to their own keys")
}
