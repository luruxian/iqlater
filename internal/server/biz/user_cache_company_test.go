// 职责: 验证没有公司信息的旧用户缓存条目会被视为未命中并从数据库重载。
// 关联文件:
//   internal/server/biz/user.go

package biz

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/company"
)

func TestGetUserByIDReloadsLegacyCacheEntry(t *testing.T) {
	userService, client := setupTestUserService(t)
	defer client.Close()

	ctx := authz.WithTestBypass(ent.NewContext(t.Context(), client))

	c := client.Company.Create().SetName("Acme").SetStatus(company.StatusActive).SaveX(ctx)
	u := client.User.Create().SetEmail("legacy@example.com").SetPassword("x").
		SetFirstName("L").SetLastName("U").SetCompanyID(c.ID).SaveX(ctx)

	// A pre-upgrade cache entry has no company information.
	legacy := *u
	legacy.CompanyID = 0
	legacy.Edges = ent.UserEdges{}
	require.NoError(t, userService.UserCache.Set(ctx, buildUserCacheKey(u.ID), legacy))

	got, err := userService.GetUserByID(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, c.ID, got.CompanyID)
	require.NotNil(t, got.Edges.Company)
	require.Equal(t, c.ID, got.Edges.Company.ID)

	cached, err := userService.UserCache.Get(ctx, buildUserCacheKey(u.ID))
	require.NoError(t, err)
	require.Equal(t, c.ID, cached.CompanyID)
	require.NotNil(t, cached.Edges.Company)
}

func TestGetUserByIDLoadsCompanyForNonAdminCaller(t *testing.T) {
	userService, client := setupTestUserService(t)
	defer client.Close()

	seed := authz.WithTestBypass(ent.NewContext(t.Context(), client))
	c := client.Company.Create().SetName("Acme").SetStatus(company.StatusActive).SaveX(seed)
	u := client.User.Create().SetEmail("plain@example.com").SetPassword("x").
		SetFirstName("P").SetLastName("U").SetIsOwner(true).SetCompanyID(c.ID).SaveX(seed)

	// No bypass, no company in ctx, and the user is not a platform admin.
	ctx := contexts.WithUser(authz.NewTestContext(ent.NewContext(t.Context(), client)), u)

	got, err := userService.GetUserByID(ctx, u.ID)
	require.NoError(t, err)
	require.NotNil(t, got.Edges.Company)
	require.Equal(t, c.ID, got.Edges.Company.ID)
}
