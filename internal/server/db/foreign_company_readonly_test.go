// 职责: 验证数据库层第二道防线：平台管理员只读进入别家公司时任何写入都被拒绝，读取不受影响。
// 关联文件:
//   internal/server/db/foreign_company_readonly.go

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
)

func TestForeignCompanyReadOnlyHook(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:foreign_company_readonly_hook?mode=memory&_fk=1")
	t.Cleanup(func() { _ = client.Close() })
	client.Use(ForeignCompanyReadOnlyHook())

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	co := client.Company.Create().SetName("B").SaveX(seed)
	proj := client.Project.Create().SetName("dept").SetCompanyID(co.ID).SaveX(seed)

	foreign := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: co.ID, Foreign: true})

	_, err := client.Project.Create().SetName("other").Save(foreign)
	require.ErrorIs(t, err, schematype.ErrCrossCompanyWrite)

	err = client.Project.UpdateOneID(proj.ID).SetDescription("changed").Exec(foreign)
	require.ErrorIs(t, err, schematype.ErrCrossCompanyWrite)

	// Reads still work in the foreign view.
	require.Equal(t, 1, client.Project.Query().CountX(foreign))

	// The same company entered as the user's own is writable.
	own := contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: co.ID})
	require.NoError(t, client.Project.UpdateOneID(proj.ID).SetDescription("changed").Exec(own))
}
