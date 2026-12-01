// 职责: 验证首装初始化创建平台公司，并让 owner、默认部门及其角色归属该公司。
// 关联文件:
//   internal/server/biz/system.go

package biz_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/migrate/datamigrate"
	"github.com/looplj/axonhub/internal/server/biz"
)

func TestInitializeCreatesPlatformCompany(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:init_company?mode=memory&_fk=1")
	defer client.Close()

	ctx := ent.NewContext(t.Context(), client)
	require.NoError(t, datamigrate.NewMigrator(client).Run(ctx))

	service := biz.NewSystemService(biz.SystemServiceParams{})
	require.NoError(t, service.Initialize(ctx, &biz.InitializeSystemParams{
		OwnerEmail:     "owner@example.com",
		OwnerPassword:  "password123",
		OwnerFirstName: "System",
		OwnerLastName:  "Owner",
		BrandName:      "Test Brand",
	}))

	ctx = authz.WithTestBypass(ctx)

	companies := client.Company.Query().AllX(ctx)
	require.Len(t, companies, 1)
	require.True(t, companies[0].IsPlatform)
	require.Equal(t, "Test Brand", companies[0].Name)

	owner := client.User.Query().OnlyX(ctx)
	require.Equal(t, companies[0].ID, owner.CompanyID)
	require.True(t, owner.IsOwner)
	require.True(t, owner.IsPlatformAdmin)

	proj := client.Project.Query().OnlyX(ctx)
	require.Equal(t, companies[0].ID, proj.CompanyID)

	roles := client.Role.Query().AllX(ctx)
	require.NotEmpty(t, roles)

	for _, r := range roles {
		require.Equal(t, companies[0].ID, r.CompanyID, "role %s", r.Name)
	}
}
