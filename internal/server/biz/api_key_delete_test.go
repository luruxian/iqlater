// 职责: 验证 API Key 软删除的权限边界、删除后立即失效，以及历史调用记录保留。
// 关联文件:
//   internal/server/biz/api_key_delete.go
//   internal/server/biz/api_key_project_owner_test.go
//   internal/server/biz/api_key_visibility_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package biz

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/userproject"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/scopes"
)

func (f *keyOwnerFixture) requireUsable(t *testing.T, k *ent.APIKey) {
	t.Helper()

	_, err := f.keys.GetAPIKey(f.setupCtx, k.Key)
	require.NoError(t, err, "key %q must still authenticate", k.Name)
}

func TestDeletedAPIKeyStopsAuthenticating(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	k := f.seedKey(t, "mine", f.employee, apikey.TypePersonal)

	// Warm the auth cache first so the test covers the cached path.
	f.requireUsable(t, k)

	require.NoError(t, f.keys.DeleteAPIKey(f.as(t, f.employee), k.ID))

	require.Eventually(t, func() bool {
		_, err := f.keys.GetAPIKey(f.setupCtx, k.Key)
		return errors.Is(err, ErrInvalidAPIKey)
	}, 2*time.Second, 20*time.Millisecond, "a deleted key must stop authenticating")
}

func TestMemberCannotDeleteOthersKeys(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	theirs := f.seedKey(t, "theirs", f.colleague, apikey.TypePersonal)
	shared := f.seedKey(t, "shared", f.owner, apikey.TypeUser)

	require.Error(t, f.keys.DeleteAPIKey(f.as(t, f.employee), theirs.ID))
	require.Error(t, f.keys.DeleteAPIKey(f.as(t, f.employee), shared.ID))

	f.requireUsable(t, theirs)
	f.requireUsable(t, shared)
}

func TestMemberCannotDeleteOwnProjectLevelKey(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	own := f.seedKey(t, "own-user-key", f.employee, apikey.TypeUser)

	require.Error(t, f.keys.DeleteAPIKey(f.as(t, f.employee), own.ID))
	f.requireUsable(t, own)
}

func TestOwnerDeletesMemberKey(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	k := f.seedKey(t, "mine", f.employee, apikey.TypePersonal)
	shared := f.seedKey(t, "shared", f.owner, apikey.TypeServiceAccount)

	require.NoError(t, f.keys.DeleteAPIKey(f.as(t, f.owner), k.ID))
	require.NoError(t, f.keys.DeleteAPIKey(f.as(t, f.owner), shared.ID))
}

func TestOwnerOfOtherProjectCannotDelete(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	k := f.seedKey(t, "mine", f.employee, apikey.TypePersonal)

	_, err := f.client.UserProject.Update().
		Where(userproject.UserIDEQ(f.outsider.ID), userproject.ProjectIDEQ(f.other.ID)).
		SetIsOwner(true).Save(f.setupCtx)
	require.NoError(t, err)

	// f.as always targets f.project, which the outsider does not own.
	require.Error(t, f.keys.DeleteAPIKey(f.as(t, f.outsider), k.ID))
	f.requireUsable(t, k)
}

func TestNoAuthKeyCannotBeDeleted(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	sysOwner := createOwnerUser(t, f.setupCtx, f.client)

	noauth, err := f.keys.EnsureNoAuthAPIKey(f.setupCtx)
	require.NoError(t, err)

	ctx := contexts.WithProjectID(f.as(t, sysOwner), noauth.ProjectID)
	err = f.keys.DeleteAPIKey(ctx, noauth.ID)
	require.ErrorContains(t, err, "noauth")
	f.requireUsable(t, noauth)
}

func TestBulkDeleteIsAllOrNothing(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	mine := f.seedKey(t, "mine", f.employee, apikey.TypePersonal)
	theirs := f.seedKey(t, "theirs", f.colleague, apikey.TypePersonal)

	require.Error(t, f.keys.BulkDeleteAPIKeys(f.as(t, f.employee), []int{mine.ID, theirs.ID}))
	f.requireUsable(t, mine)
	f.requireUsable(t, theirs)

	require.NoError(t, f.keys.BulkDeleteAPIKeys(f.as(t, f.employee), nil))
}

func TestDeleteAPIKeyTwiceReturnsNotFound(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	k := f.seedKey(t, "mine", f.employee, apikey.TypePersonal)

	require.NoError(t, f.keys.DeleteAPIKey(f.as(t, f.employee), k.ID))

	err := f.keys.DeleteAPIKey(f.as(t, f.employee), k.ID)
	require.True(t, ent.IsNotFound(err), "second delete must be NotFound, got %v", err)
}

func TestDeleteKeepsRequests(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	k := f.seedKey(t, "mine", f.employee, apikey.TypePersonal)

	_, err := f.client.Request.Create().
		SetAPIKeyID(k.ID).
		SetProjectID(f.project.ID).
		SetModelID("gpt-4").
		SetRequestBody(objects.JSONRawMessage(`{}`)).
		SetStatus(request.StatusCompleted).
		Save(f.setupCtx)
	require.NoError(t, err)

	require.NoError(t, f.keys.DeleteAPIKey(f.as(t, f.employee), k.ID))

	count, err := f.client.Request.Query().Where(request.APIKeyIDEQ(k.ID)).Count(f.setupCtx)
	require.NoError(t, err)
	require.Equal(t, 1, count, "requests made with a deleted key must be kept")
}

func TestPluginCannotDeleteAPIKeys(t *testing.T) {
	f := setupKeyOwnerFixture(t)
	k := f.seedKey(t, "mine", f.owner, apikey.TypePersonal)

	ctx, err := authz.DelegatePlugin(f.as(t, f.owner), 1, scopes.AllScopesAsStrings())
	require.NoError(t, err)

	require.Error(t, f.keys.DeleteAPIKey(ctx, k.ID), "deletion cannot be undone, so plugins may not do it")
	f.requireUsable(t, k)
}
