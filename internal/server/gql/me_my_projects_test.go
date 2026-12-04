// 职责: 验证 myProjects 对公司管理员（含进入别家公司只读查看的平台管理员）返回当前公司全部活跃部门，对普通用户只返回本人加入的部门。
// 关联文件:
//   internal/server/gql/me.resolvers.go
//   internal/contexts/company.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package gql

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/project"
)

func TestMyProjects_CompanyAdminSeesAllCompanyProjects(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:my_projects?mode=memory&_fk=1")
	defer client.Close()

	setup := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	platform := client.Company.Create().SetName("platform").SetIsPlatform(true).SaveX(setup)
	customer := client.Company.Create().SetName("customer").SaveX(setup)

	admin := client.User.Create().SetEmail("admin@test.com").SetPassword("x").
		SetCompanyID(platform.ID).SetIsOwner(true).SetIsPlatformAdmin(true).SaveX(setup)
	employee := client.User.Create().SetEmail("emp@test.com").SetPassword("x").
		SetCompanyID(customer.ID).SaveX(setup)

	own := client.Project.Create().SetName("own").SetCompanyID(platform.ID).SaveX(setup)
	client.UserProject.Create().SetUserID(admin.ID).SetProjectID(own.ID).SaveX(setup)
	ownUnjoined := client.Project.Create().SetName("own-unjoined").SetCompanyID(platform.ID).SaveX(setup)

	joined := client.Project.Create().SetName("joined").SetCompanyID(customer.ID).SaveX(setup)
	other := client.Project.Create().SetName("other").SetCompanyID(customer.ID).SaveX(setup)
	client.Project.Create().SetName("archived").SetCompanyID(customer.ID).SetStatus(project.StatusArchived).SaveX(setup)
	client.UserProject.Create().SetUserID(employee.ID).SetProjectID(joined.ID).SaveX(setup)

	resolver := &queryResolver{&Resolver{client: client}}
	ids := func(ctx context.Context) []int {
		t.Helper()

		projects, err := resolver.MyProjects(ctx)
		require.NoError(t, err)

		out := make([]int, 0, len(projects))
		for _, p := range projects {
			out = append(out, p.ID)
		}

		return out
	}
	as := func(u *ent.User, scope contexts.CompanyScope) context.Context {
		ctx := ent.NewContext(context.Background(), client)
		ctx = contexts.WithUser(ctx, u)

		return contexts.WithCompany(ctx, scope)
	}

	// Platform admin viewing the customer company read-only sees all its active projects without membership.
	require.ElementsMatch(t, []int{joined.ID, other.ID},
		ids(as(admin, contexts.CompanyScope{CompanyID: customer.ID, Foreign: true})))

	// In the own company the admin sees every own-company project, joined or not.
	require.ElementsMatch(t, []int{own.ID, ownUnjoined.ID}, ids(as(admin, contexts.CompanyScope{CompanyID: platform.ID})))

	// A regular employee still only sees joined projects.
	require.ElementsMatch(t, []int{joined.ID}, ids(as(employee, contexts.CompanyScope{CompanyID: customer.ID})))
}
