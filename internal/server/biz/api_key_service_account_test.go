// 职责: 验证只有项目所有者、系统 owner 和系统级 write_api_keys 管理员能创建服务账号 API Key。
// 关联文件:
//   internal/server/biz/api_key_service_account.go
//   internal/server/biz/api_key.go
//   internal/server/biz/api_key_project_owner_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package biz

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/role"
	"github.com/looplj/axonhub/internal/ent/user"
)

func serviceAccountInput(projectID int, name string) ent.CreateAPIKeyInput {
	sa := apikey.TypeServiceAccount

	return ent.CreateAPIKeyInput{Name: name, Type: &sa, ProjectID: projectID, Scopes: []string{"read_api_keys"}}
}

func TestMemberCannotCreateServiceAccount(t *testing.T) {
	f := setupKeyOwnerFixture(t)

	_, err := f.keys.CreateAPIKey(f.as(t, f.employee), serviceAccountInput(f.project.ID, "emp-sa"))
	require.ErrorContains(t, err, "only project owners can create service account API keys")

	count, err := f.client.APIKey.Query().Where(apikey.TypeEQ(apikey.TypeServiceAccount)).Count(f.setupCtx)
	require.NoError(t, err)
	require.Zero(t, count)

	// Members can still create their own personal keys.
	personal := apikey.TypePersonal
	_, err = f.keys.CreateAPIKey(f.as(t, f.employee), ent.CreateAPIKeyInput{Name: "mine", Type: &personal, ProjectID: f.project.ID})
	require.NoError(t, err)
}

func TestProjectOwnerCreatesServiceAccount(t *testing.T) {
	f := setupKeyOwnerFixture(t)

	key, err := f.keys.CreateAPIKey(f.as(t, f.owner), serviceAccountInput(f.project.ID, "owner-sa"))
	require.NoError(t, err)
	require.Equal(t, apikey.TypeServiceAccount, key.Type)
}

func TestOwnerOfOtherProjectCannotCreateServiceAccountHere(t *testing.T) {
	f := setupKeyOwnerFixture(t)

	_, err := f.client.UserProject.Create().SetUserID(f.owner.ID).SetProjectID(f.other.ID).SetIsOwner(false).Save(f.setupCtx)
	require.NoError(t, err)

	// The owner of f.project is only a plain member of f.other.
	_, err = f.keys.CreateAPIKey(f.as(t, f.owner), serviceAccountInput(f.other.ID, "elsewhere"))
	require.Error(t, err)
}

func TestSystemScopeAdminCreatesServiceAccount(t *testing.T) {
	f := setupKeyOwnerFixture(t)

	admin, err := f.client.User.Create().SetEmail("sa-admin@platform.test").SetPassword("x").SetStatus(user.StatusActivated).Save(f.setupCtx)
	require.NoError(t, err)
	adminRole, err := f.client.Role.Create().SetName("SA Admin").SetLevel(role.LevelSystem).
		SetScopes([]string{"read_api_keys", "write_api_keys"}).Save(f.setupCtx)
	require.NoError(t, err)
	require.NoError(t, f.client.User.UpdateOneID(admin.ID).AddRoleIDs(adminRole.ID).Exec(f.setupCtx))

	_, err = f.keys.CreateAPIKey(f.as(t, admin), serviceAccountInput(f.project.ID, "admin-sa"))
	require.NoError(t, err)
}
