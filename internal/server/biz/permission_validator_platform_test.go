// 职责: 验证非平台公司的管理员不能在角色、用户或 API Key 上授予平台级 scope，平台公司内不受影响。
// 关联文件:
//   internal/server/biz/permission_validator.go
//   internal/scopes/platform.go

package biz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/scopes"
)

func TestCompanyCannotGrantPlatformScopes(t *testing.T) {
	validator := NewPermissionValidator()
	platform := &ent.Company{ID: 1, Name: "Platform", IsPlatform: true}
	customer := &ent.Company{ID: 2, Name: "Customer"}

	userIn := func(id int, co *ent.Company) *ent.User {
		return &ent.User{ID: id, IsOwner: true, CompanyID: co.ID, Edges: ent.UserEdges{Company: co}}
	}

	customerCtx := contexts.WithUser(context.Background(), userIn(10, customer))
	platformCtx := contexts.WithUser(context.Background(), userIn(20, platform))

	for _, s := range scopes.PlatformScopes {
		// Company-level role and direct user scopes.
		require.Error(t, validator.CanGrantRole(customerCtx, []string{string(s)}, nil), s)
		require.Error(t, validator.CanGrantScopes(customerCtx, []string{"read_users", string(s)}, nil), s)
		require.NoError(t, validator.CanGrantRole(platformCtx, []string{string(s)}, nil), s)
		require.NoError(t, validator.CanGrantScopes(platformCtx, []string{"read_users", string(s)}, nil), s)
	}

	// Project-level grants go through the same rule.
	projectID := 3
	require.Error(t, validator.CanGrantScopes(customerCtx, []string{string(scopes.ScopeWriteSettings)}, &projectID))

	// Ordinary scopes are unaffected in a customer company.
	require.NoError(t, validator.CanGrantScopes(customerCtx, []string{"read_users", "write_channels"}, nil))

	// API keys cannot carry read_data_storages outside the platform company.
	err := validator.CanGrantAPIKeyScopes(context.Background(), userIn(10, customer), []string{string(scopes.ScopeReadDataStorages)}, projectID)
	require.Error(t, err)
	require.NoError(t, validator.CanGrantAPIKeyScopes(context.Background(), userIn(20, platform), []string{string(scopes.ScopeReadDataStorages)}, projectID))

	// A platform admin reading another company cannot grant platform scopes there.
	admin := userIn(30, platform)
	admin.IsPlatformAdmin = true
	foreignCtx := contexts.WithCompany(contexts.WithUser(context.Background(), admin), contexts.CompanyScope{CompanyID: customer.ID, Foreign: true})
	require.Error(t, validator.CanGrantScopes(foreignCtx, []string{string(scopes.ScopeWriteSettings)}, nil))
}
