// 职责: 验证客户公司用户能读界面需要的非敏感展示设置（币种时区、存储策略、配额路由、透传开关），但不能写；其余设置仍只限平台公司。
// 关联文件:
//   internal/server/gql/system.resolvers.go
//   internal/server/gql/system_display_settings.go
//   internal/scopes/platform.go

package gql

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/pkg/xcache"
	"github.com/looplj/axonhub/internal/server/biz"
)

func TestCustomerCompanyReadsDisplaySettings(t *testing.T) {
	db := enttest.NewEntClient(t, "sqlite3", "file:display_settings_company?mode=memory&_fk=0")
	defer db.Close()

	setup := authz.WithTestBypass(ent.NewContext(t.Context(), db))
	systemSvc := biz.NewSystemService(biz.SystemServiceParams{CacheConfig: xcache.Config{Mode: xcache.ModeMemory}, Ent: db})
	require.NoError(t, systemSvc.SetGeneralSettings(setup, biz.SystemGeneralSettings{CurrencyCode: "CNY", Timezone: "Asia/Shanghai"}))

	r := &Resolver{client: db, systemService: systemSvc}
	customer := &ent.Company{ID: 2, Name: "Customer"}

	userCtx := func(u *ent.User, projectID int) context.Context {
		u.CompanyID = customer.ID
		u.Edges.Company = customer
		ctx := authz.NewUserContext(ent.NewContext(t.Context(), db), u.ID)
		ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: customer.ID})
		if projectID > 0 {
			ctx = contexts.WithProjectID(ctx, projectID)
		}

		return contexts.WithUser(ctx, u)
	}

	owner := userCtx(&ent.User{ID: 10, IsOwner: true}, 0)
	employee := userCtx(&ent.User{ID: 11}, 0)
	requestReader := userCtx(&ent.User{ID: 12, Edges: ent.UserEdges{ProjectUsers: []*ent.UserProject{{
		UserID: 12, ProjectID: 5, Scopes: []string{"read_requests"},
	}}}}, 5)

	t.Run("general settings readable by any user, writes stay platform-only", func(t *testing.T) {
		for _, ctx := range []context.Context{owner, employee, requestReader} {
			settings, err := r.Query().SystemGeneralSettings(ctx)
			require.NoError(t, err)
			require.Equal(t, "CNY", settings.CurrencyCode)
			require.Equal(t, "Asia/Shanghai", settings.Timezone)
		}

		_, err := r.Mutation().UpdateSystemGeneralSettings(owner, biz.SystemGeneralSettings{CurrencyCode: "USD", Timezone: "UTC"})
		require.Error(t, err)

		settings, err := systemSvc.GeneralSettings(setup)
		require.NoError(t, err)
		require.Equal(t, "CNY", settings.CurrencyCode)

		_, err = r.Query().SystemGeneralSettings(authz.NewUserContext(ent.NewContext(t.Context(), db), 99))
		require.Error(t, err, "unauthenticated callers stay denied")
	})

	t.Run("storage policy readable by request readers", func(t *testing.T) {
		for _, ctx := range []context.Context{owner, requestReader} {
			_, err := r.Query().StoragePolicy(ctx)
			require.NoError(t, err)
		}

		_, err := r.Query().StoragePolicy(employee)
		require.Error(t, err)
	})

	t.Run("quota routing and pass-through defaults readable by channel readers", func(t *testing.T) {
		_, err := r.Query().QuotaRoutingSettings(owner)
		require.NoError(t, err)
		_, err = r.Query().UserAgentPassThroughSettings(owner)
		require.NoError(t, err)
		_, err = r.Query().PassThroughSettings(owner)
		require.NoError(t, err)

		_, err = r.Query().QuotaRoutingSettings(employee)
		require.Error(t, err)
		_, err = r.Query().UserAgentPassThroughSettings(employee)
		require.Error(t, err)
		_, err = r.Query().PassThroughSettings(employee)
		require.Error(t, err)
	})

	t.Run("other settings stay platform-only", func(t *testing.T) {
		_, err := r.Query().SystemModelSettings(owner)
		require.Error(t, err)
		_, err = r.Query().SystemChannelSettings(owner)
		require.Error(t, err)
		_, err = r.Query().ProxyPresets(owner)
		require.Error(t, err)
		_, err = r.Query().CatalogSettings(owner)
		require.Error(t, err)
	})
}
