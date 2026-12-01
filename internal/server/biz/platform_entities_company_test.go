// 职责: 验证系统设置、数据存储和插件这些平台级实体只允许平台公司用户读写，品牌信息仍对所有公司可读。
// 关联文件:
//   internal/scopes/platform.go
//   internal/ent/schema/system.go
//   internal/ent/schema/data_storage.go
//   internal/ent/schema/plugin.go
//   internal/server/biz/system.go

package biz_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/privacy"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
)

func TestPlatformEntitiesOnlyInPlatformCompany(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:platform_entities_company?mode=memory&_fk=1")
	defer client.Close()

	setupCtx := authz.WithTestBypass(ent.NewContext(t.Context(), client))
	platform := client.Company.Create().SetName("Platform").SetIsPlatform(true).SaveX(setupCtx)
	customer := client.Company.Create().SetName("Customer").SaveX(setupCtx)

	service := biz.NewSystemService(biz.SystemServiceParams{CacheConfig: xcache.Config{Mode: xcache.ModeMemory}, Ent: client})
	require.NoError(t, service.SetBrandName(setupCtx, "Shared Brand"))

	userCtx := func(co *ent.Company, u *ent.User) context.Context {
		u.CompanyID = co.ID
		u.Edges.Company = co
		ctx := ent.NewContext(context.Background(), client)
		ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: co.ID})

		return contexts.WithUser(ctx, u)
	}

	customerOwner := userCtx(customer, &ent.User{ID: 10, IsOwner: true})
	customerGranted := userCtx(customer, &ent.User{ID: 11, Scopes: []string{"read_settings", "write_settings", "read_data_storages", "read_plugins"}})
	customerEmployee := userCtx(customer, &ent.User{ID: 12})
	platformOwner := userCtx(platform, &ent.User{ID: 20, IsOwner: true})
	platformReader := userCtx(platform, &ent.User{ID: 21, Scopes: []string{"read_settings"}})

	for _, ctx := range []context.Context{customerOwner, customerGranted} {
		_, err := client.System.Query().All(ctx)
		require.ErrorIs(t, err, privacy.Deny)
		_, err = client.DataStorage.Query().All(ctx)
		require.ErrorIs(t, err, privacy.Deny)
		_, err = client.Plugin.Query().All(ctx)
		require.ErrorIs(t, err, privacy.Deny)
		require.ErrorIs(t, service.SetBrandName(ctx, "Hijacked"), privacy.Deny)
	}

	// Settings every logged-in user needs are host reads and keep working in any company.
	for _, ctx := range []context.Context{customerOwner, customerEmployee, platformReader} {
		name, err := service.BrandName(ctx)
		require.NoError(t, err)
		require.Equal(t, "Shared Brand", name)
	}

	_, err := client.System.Query().All(platformReader)
	require.NoError(t, err)
	require.ErrorIs(t, service.SetBrandName(platformReader, "Reader"), privacy.Deny)

	_, err = client.DataStorage.Query().All(platformOwner)
	require.NoError(t, err)
	_, err = client.Plugin.Query().All(platformOwner)
	require.NoError(t, err)
	require.NoError(t, service.SetBrandName(platformOwner, "Platform Brand"))

	name, err := service.BrandName(customerEmployee)
	require.NoError(t, err)
	require.Equal(t, "Platform Brand", name)
}
