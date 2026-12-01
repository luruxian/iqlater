// 职责: 验证公司级唯一索引允许不同公司同名，以及 Company 读写策略。
// 关联文件:
//   internal/ent/schema/company.go
//   internal/scopes/rule_company.go
// 注意事项:
//   使用外部测试包 schema_test，避免 enttest → ent → runtime → schema 的导入环。

package schema_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/privacy"
	"github.com/looplj/axonhub/internal/objects"
)

func TestCompanyScopedUniqueIndexes(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:company_unique?mode=memory&_fk=0")
	defer client.Close()

	ctx := authz.WithTestBypass(context.Background())

	companyA := client.Company.Create().SetName("A").SaveX(ctx)
	companyB := client.Company.Create().SetName("B").SaveX(ctx)

	for _, c := range []*ent.Company{companyA, companyB} {
		_, err := client.Project.Create().SetName("Default").SetCompanyID(c.ID).Save(ctx)
		require.NoError(t, err)

		_, err = client.Channel.Create().
			SetCompanyID(c.ID).
			SetName("openai").
			SetType("openai").
			SetCredentials(objects.ChannelCredentials{}).
			SetSupportedModels([]string{"gpt-4o"}).
			SetDefaultTestModel("gpt-4o").
			Save(ctx)
		require.NoError(t, err)

		_, err = client.Model.Create().
			SetCompanyID(c.ID).
			SetDeveloper("openai").
			SetModelID("gpt-4o").
			SetName("GPT-4o").
			SetIcon("OpenAI").
			SetGroup("openai").
			SetModelCard(&objects.ModelCard{}).
			SetSettings(&objects.ModelSettings{}).
			Save(ctx)
		require.NoError(t, err)

		_, err = client.PromptProtectionRule.Create().
			SetCompanyID(c.ID).
			SetName("pii").
			SetPattern(".*").
			SetSettings(&objects.PromptProtectionSettings{}).
			Save(ctx)
		require.NoError(t, err)

		_, err = client.Role.Create().
			SetCompanyID(c.ID).
			SetName("admin").
			SetProjectID(0).
			SetScopes([]string{}).
			Save(ctx)
		require.NoError(t, err)
	}

	_, err := client.Project.Create().SetName("Default").SetCompanyID(companyA.ID).Save(ctx)
	require.Error(t, err)
	require.True(t, ent.IsConstraintError(err), "expected constraint error, got %v", err)
}

func TestCompanyPolicy(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:company_policy?mode=memory&_fk=0")
	defer client.Close()

	bypass := authz.WithTestBypass(context.Background())
	companyA := client.Company.Create().SetName("A").SaveX(bypass)
	companyB := client.Company.Create().SetName("B").SaveX(bypass)

	member := client.User.Create().SetEmail("member@a.test").SetPassword("x").SetCompanyID(companyA.ID).SaveX(bypass)
	admin := client.User.Create().SetEmail("admin@a.test").SetPassword("x").SetCompanyID(companyA.ID).
		SetIsOwner(true).SetIsPlatformAdmin(true).SaveX(bypass)

	userCtx := func(u *ent.User) context.Context {
		return contexts.WithUser(authz.NewUserContext(context.Background(), u.ID), u)
	}

	t.Run("member reads only current company", func(t *testing.T) {
		ctx := contexts.WithCompany(userCtx(member), contexts.CompanyScope{CompanyID: companyA.ID})
		ids, err := client.Company.Query().IDs(ctx)
		require.NoError(t, err)
		require.Equal(t, []int{companyA.ID}, ids)

		_, err = client.Company.Get(ctx, companyB.ID)
		require.True(t, ent.IsNotFound(err), "expected not found, got %v", err)
	})

	t.Run("member without current company is denied", func(t *testing.T) {
		_, err := client.Company.Query().IDs(userCtx(member))
		require.ErrorIs(t, err, privacy.Deny)
	})

	t.Run("platform admin reads every company", func(t *testing.T) {
		ids, err := client.Company.Query().IDs(userCtx(admin))
		require.NoError(t, err)
		require.ElementsMatch(t, []int{companyA.ID, companyB.ID}, ids)
	})

	t.Run("mutations are denied outside bypass", func(t *testing.T) {
		_, err := client.Company.Create().SetName("C").Save(userCtx(admin))
		require.ErrorIs(t, err, privacy.Deny)

		err = client.Company.UpdateOneID(companyA.ID).SetName("A2").Exec(userCtx(admin))
		require.ErrorIs(t, err, privacy.Deny)
	})
}
