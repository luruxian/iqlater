// 职责: 验证 HasScope 对用户和 API Key 的平台级 scope 只在平台公司生效。
// 关联文件:
//   internal/authz/scope.go
//   internal/scopes/platform.go

package authz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/scopes"
)

func TestHasScopePlatformScopesOnlyInPlatformCompany(t *testing.T) {
	platform := &ent.Company{ID: 1, IsPlatform: true}
	customer := &ent.Company{ID: 2}

	userCtx := func(u *ent.User, co *ent.Company) context.Context {
		u.CompanyID = co.ID
		u.Edges.Company = co

		return contexts.WithUser(NewUserContext(context.Background(), u.ID), u)
	}

	customerOwner := userCtx(&ent.User{ID: 1, IsOwner: true}, customer)
	require.False(t, HasScope(customerOwner, scopes.ScopeReadSettings))
	require.False(t, HasScope(customerOwner, scopes.ScopeWritePlugins))
	require.True(t, HasScope(customerOwner, scopes.ScopeWriteChannels))
	require.Error(t, RequireSystemUserScope(customerOwner, scopes.ScopeWriteSettings))

	platformReader := userCtx(&ent.User{ID: 2, Scopes: []string{"read_settings"}}, platform)
	require.True(t, HasScope(platformReader, scopes.ScopeReadSettings))

	keyCtx := func(creator *ent.User, co *ent.Company) context.Context {
		creator.CompanyID = co.ID
		creator.Edges.Company = co
		key := &ent.APIKey{ID: 9, UserID: creator.ID, ProjectID: 3, Scopes: []string{"read_data_storages", "read_channels"}, Edges: ent.APIKeyEdges{User: creator}}

		return contexts.WithAPIKey(NewAPIKeyContext(context.Background(), key.ID, key.ProjectID), key)
	}

	customerKey := keyCtx(&ent.User{ID: 3}, customer)
	require.False(t, HasScope(customerKey, scopes.ScopeReadDataStorages))
	require.True(t, HasScope(customerKey, scopes.ScopeReadChannels))

	platformKey := keyCtx(&ent.User{ID: 4}, platform)
	require.True(t, HasScope(platformKey, scopes.ScopeReadDataStorages))
}
