// 职责: 验证启动引导为旧库建立平台公司、回填存量数据且幂等。
// 关联文件:
//   internal/server/db/company_bootstrap.go

package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/company"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/role"
	"github.com/looplj/axonhub/internal/objects"
)

func setSystemRow(t *testing.T, ctx context.Context, client *ent.Client, key, value string) {
	t.Helper()
	_, err := client.System.Create().SetKey(key).SetValue(value).Save(ctx)
	require.NoError(t, err)
}

func TestEnsureCompanyBootstrapBackfillsLegacyData(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:company_bootstrap_legacy?mode=memory&_fk=1")
	defer client.Close()

	ctx := authz.WithTestBypass(t.Context())

	setSystemRow(t, ctx, client, "system_initialized", "true")
	setSystemRow(t, ctx, client, "system_brand_name", "Acme AI")

	owner := client.User.Create().SetEmail("owner@legacy.test").SetPassword("x").SetFirstName("O").SetLastName("W").SetIsOwner(true).SaveX(ctx)
	member := client.User.Create().SetEmail("member@legacy.test").SetPassword("x").SetFirstName("M").SetLastName("B").SaveX(ctx)
	p1 := client.Project.Create().SetName("p1").SaveX(ctx)
	p2 := client.Project.Create().SetName("p2").SaveX(ctx)
	ch := client.Channel.Create().SetName("ch").SetType(channel.TypeOpenai).
		SetCredentials(objects.ChannelCredentials{APIKeys: []string{"k"}}).
		SetSupportedModels([]string{"m"}).SetDefaultTestModel("m").SaveX(ctx)
	md := client.Model.Create().SetDeveloper("d").SetModelID("m").SetName("M").SetIcon("i").SetGroup("g").
		SetModelCard(&objects.ModelCard{}).SetSettings(&objects.ModelSettings{}).SaveX(ctx)
	sysRole := client.Role.Create().SetName("sys").SetLevel(role.LevelSystem).SetProjectID(0).SaveX(ctx)
	projRole := client.Role.Create().SetName("proj").SetLevel(role.LevelProject).SetProjectID(p1.ID).SaveX(ctx)
	rule := client.PromptProtectionRule.Create().SetName("r").SetPattern(".*").
		SetSettings(&objects.PromptProtectionSettings{}).SaveX(ctx)
	inv := client.Invitation.Create().SetTokenHash("h").SetProjectID(p2.ID).SaveX(ctx)
	noauth := client.APIKey.Create().SetKey("ah-noauth").SetName("noauth").SetType(apikey.TypeNoauth).
		SetUser(owner).SetProject(p1).SetStatus(apikey.StatusEnabled).SaveX(ctx)

	require.NoError(t, EnsureCompanyBootstrap(t.Context(), client))
	require.NoError(t, EnsureCompanyBootstrap(t.Context(), client))

	companies := client.Company.Query().AllX(ctx)
	require.Len(t, companies, 1)
	c := companies[0]
	require.True(t, c.IsPlatform)
	require.Equal(t, company.StatusActive, c.Status)
	require.Equal(t, "Acme AI", c.Name)

	require.Equal(t, c.ID, (client.User.GetX(ctx, owner.ID).CompanyID))
	require.Equal(t, c.ID, (client.User.GetX(ctx, member.ID).CompanyID))
	require.Equal(t, c.ID, (client.Project.GetX(ctx, p1.ID).CompanyID))
	require.Equal(t, c.ID, (client.Project.GetX(ctx, p2.ID).CompanyID))
	require.Equal(t, c.ID, *client.Channel.GetX(ctx, ch.ID).CompanyID)
	require.Equal(t, c.ID, (client.Model.GetX(ctx, md.ID).CompanyID))
	require.Equal(t, c.ID, (client.Role.GetX(ctx, sysRole.ID).CompanyID))
	require.Equal(t, c.ID, (client.Role.GetX(ctx, projRole.ID).CompanyID))
	require.Equal(t, c.ID, (client.PromptProtectionRule.GetX(ctx, rule.ID).CompanyID))
	require.Equal(t, c.ID, (client.Invitation.GetX(ctx, inv.ID).CompanyID))

	require.True(t, client.User.GetX(ctx, owner.ID).IsPlatformAdmin)
	require.False(t, client.User.GetX(ctx, member.ID).IsPlatformAdmin)
	require.Equal(t, apikey.StatusDisabled, client.APIKey.GetX(ctx, noauth.ID).Status)
}

func TestEnsureCompanyBootstrapSkipsUninitialized(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:company_bootstrap_uninit?mode=memory&_fk=1")
	defer client.Close()

	require.NoError(t, EnsureCompanyBootstrap(t.Context(), client))

	ctx := authz.WithTestBypass(t.Context())
	require.Equal(t, 0, client.Company.Query().CountX(ctx))
}

// A restart must not promote customer-company admins: promotion only happens in the run that
// creates the platform company (legacy upgrade).
func TestEnsureCompanyBootstrapDoesNotPromoteCustomerAdminsOnRestart(t *testing.T) {
	client := enttest.NewEntClient(t, "sqlite3", "file:company_bootstrap_restart?mode=memory&_fk=1")
	defer client.Close()

	ctx := authz.WithTestBypass(t.Context())

	setSystemRow(t, ctx, client, "system_initialized", "true")

	platform := client.Company.Create().SetName("Platform").SetIsPlatform(true).SaveX(ctx)
	platformOwner := client.User.Create().SetEmail("root@p.test").SetPassword("x").SetFirstName("R").SetLastName("T").
		SetIsOwner(true).SetIsPlatformAdmin(true).SetCompanyID(platform.ID).SaveX(ctx)

	require.NoError(t, EnsureCompanyBootstrap(t.Context(), client))

	customer := client.Company.Create().SetName("Customer").SaveX(ctx)
	customerAdmin := client.User.Create().SetEmail("admin@c.test").SetPassword("x").SetFirstName("A").SetLastName("D").
		SetIsOwner(true).SetCompanyID(customer.ID).SaveX(ctx)

	require.NoError(t, EnsureCompanyBootstrap(t.Context(), client))

	require.False(t, client.User.GetX(ctx, customerAdmin.ID).IsPlatformAdmin)
	require.True(t, client.User.GetX(ctx, platformOwner.ID).IsPlatformAdmin)
}
