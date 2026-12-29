// 职责: 验证公司本月费用汇总的归类、合计、月份边界与权限。
// 关联文件:
//   internal/server/biz/company_costs.go
//   internal/server/biz/project_budget.go
//   internal/server/biz/project_budget_test.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package biz

import (
	"context"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/authz/identity"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
)

// companySeed returns a fresh privileged context of one company.
func (f *projectBudgetFixture) companySeed(co *ent.Company) context.Context {
	return contexts.WithCompany(authz.WithTestBypass(ent.NewContext(context.Background(), f.client)), contexts.CompanyScope{CompanyID: co.ID})
}

func (f *projectBudgetFixture) addChannel(co *ent.Company) *ent.Channel {
	return f.client.Channel.Create().SetType(channel.TypeOpenai).SetName("ch-" + co.Name).SetBaseURL("https://example.com/v1").
		SetCredentials(objects.ChannelCredentials{APIKeys: []string{"k"}}).SetSupportedModels([]string{"gpt-4"}).
		SetDefaultTestModel("gpt-4").SetStatus(channel.StatusEnabled).SaveX(f.companySeed(co))
}

// addProjectlessUsage records usage that belongs to no department, only to the channel's company.
func (f *projectBudgetFixture) addProjectlessUsage(co *ent.Company, ch *ent.Channel, source string, cost *float64) {
	ctx := f.companySeed(co)
	req := f.client.Request.Create().SetProjectID(0).SetChannelID(ch.ID).SetModelID("gpt-4").SetSource(request.Source(source)).
		SetStatus(request.StatusCompleted).SetRequestBody([]byte(`{}`)).SaveX(ctx)
	f.client.UsageLog.Create().SetRequestID(req.ID).SetProjectID(0).SetChannelID(ch.ID).SetModelID("gpt-4").
		SetSource(usagelog.Source(source)).SetNillableTotalCost(cost).SaveX(ctx)
}

func costKinds(costs *CompanyMonthCosts) []string {
	return lo.Map(costs.Lines, func(l CompanyCostLine, _ int) string { return l.Kind })
}

func TestCompanyMonthCosts_LinesAddUp(t *testing.T) {
	f := setupProjectBudgetFixture(t)
	now := time.Now()

	deleted := f.client.Project.Create().SetName("A4").SetStatus(project.StatusArchived).SetCompanyID(f.coA.ID).SaveX(f.seed)
	f.addUsage(t, f.projA, lo.ToPtr(10.0), now)
	f.addUsage(t, f.projA2, lo.ToPtr(20.0), now)
	f.addUsage(t, f.projA2, nil, now)
	f.addUsage(t, f.archived, lo.ToPtr(3.0), now)
	f.addUsage(t, deleted, lo.ToPtr(4.0), now)
	f.addUsage(t, f.projX, lo.ToPtr(100.0), now)
	// Deleted wins over archived.
	f.client.Project.DeleteOne(deleted).ExecX(f.companySeed(f.coA))

	chA, chB := f.addChannel(f.coA), f.addChannel(f.coB)
	f.addProjectlessUsage(f.coA, chA, "ai_advisor", lo.ToPtr(5.0))
	f.addProjectlessUsage(f.coA, chA, "ai_advisor", nil)
	f.addProjectlessUsage(f.coA, chA, "test", lo.ToPtr(0.5))
	f.addProjectlessUsage(f.coA, chA, "api", lo.ToPtr(1.0))
	f.addProjectlessUsage(f.coB, chB, "ai_advisor", lo.ToPtr(100.0))

	admin := f.callerCtx(t, f.admin)
	got, err := f.svc.CompanyMonthCosts(admin, time.UTC)
	require.NoError(t, err)

	want := []CompanyCostLine{
		{"departments", 30, 1}, {"archived_departments", 3, 0}, {"deleted_departments", 4, 0},
		{"token_diagnosis", 5, 1}, {"channel_test", 0.5, 0}, {"other", 1, 0},
	}
	require.Len(t, got.Lines, len(want))

	for i, line := range want {
		require.Equal(t, line.Kind, got.Lines[i].Kind)
		require.InDelta(t, line.Cost, got.Lines[i].Cost, 1e-9, line.Kind)
		require.Equal(t, line.UnpricedCount, got.Lines[i].UnpricedCount, line.Kind)
	}

	require.InDelta(t, 43.5, got.TotalCost, 1e-9)
	require.Equal(t, 2, got.UnpricedCount)

	direct := lo.SumBy(f.client.UsageLog.Query().AllX(f.companySeed(f.coA)), func(u *ent.UsageLog) float64 { return lo.FromPtr(u.TotalCost) })
	require.InDelta(t, direct, got.TotalCost, 1e-9)

	budgets, err := f.svc.ListProjectBudgets(admin, time.UTC)
	require.NoError(t, err)
	require.InDelta(t, lo.SumBy(budgets, func(b ProjectBudget) float64 { return b.MonthSpent }), got.Lines[0].Cost, 1e-9)
}

func TestCompanyMonthCosts_HidesEmptyLines(t *testing.T) {
	f := setupProjectBudgetFixture(t)

	got, err := f.svc.CompanyMonthCosts(f.callerCtx(t, f.admin), time.UTC)
	require.NoError(t, err)
	require.Equal(t, []CompanyCostLine{{Kind: "departments"}, {Kind: "token_diagnosis"}, {Kind: "channel_test"}}, got.Lines)
	require.Zero(t, got.TotalCost)
	require.Zero(t, got.UnpricedCount)
}

func TestCompanyMonthCosts_LocalMonthBoundary(t *testing.T) {
	f := setupProjectBudgetFixture(t)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)

	now := time.Date(2026, 5, 1, 2, 0, 0, 0, loc)
	f.addUsage(t, f.projA, lo.ToPtr(7.0), time.Date(2026, 5, 1, 0, 30, 0, 0, loc))
	f.addUsage(t, f.projA, lo.ToPtr(90.0), time.Date(2026, 4, 30, 23, 30, 0, 0, loc))

	admin := f.callerCtx(t, f.admin)
	got, err := f.svc.companyMonthCostsAt(admin, now, loc)
	require.NoError(t, err)
	require.InDelta(t, 7.0, got.TotalCost, 1e-9)

	budgets, err := f.svc.listProjectBudgetsAt(admin, now, loc)
	require.NoError(t, err)
	require.InDelta(t, lo.SumBy(budgets, func(b ProjectBudget) float64 { return b.MonthSpent }), got.TotalCost, 1e-9)
}

func TestCompanyMonthCosts_Permissions(t *testing.T) {
	f := setupProjectBudgetFixture(t)
	f.addUsage(t, f.projA, lo.ToPtr(10.0), time.Now())
	f.addUsage(t, f.projX, lo.ToPtr(100.0), time.Now())

	// A platform admin of company B looks at company A.
	platform := f.client.User.Create().SetEmail("platform@b.test").SetPassword("x").SetCompanyID(f.coB.ID).SaveX(f.seed)
	foreign := contexts.WithCompany(authz.NewUserContext(ent.NewContext(context.Background(), f.client), platform.ID),
		contexts.CompanyScope{CompanyID: f.coA.ID, Foreign: true})
	foreign = contexts.WithUser(foreign, platform)

	for _, ctx := range []context.Context{f.callerCtx(t, f.admin), foreign} {
		got, err := f.svc.CompanyMonthCosts(ctx, time.UTC)
		require.NoError(t, err)
		require.InDelta(t, 10.0, got.TotalCost, 1e-9)
		require.Contains(t, costKinds(got), "departments")
	}

	view := &ent.User{ID: f.admin.ID, CompanyID: f.coA.ID}
	plugin, err := identity.WithPrincipal(ent.NewContext(context.Background(), f.client), identity.Principal{Type: identity.PrincipalTypeUser, UserID: &view.ID})
	require.NoError(t, err)
	plugin, err = identity.Delegate(plugin, view.ID, 5, nil, view)
	require.NoError(t, err)

	plugin = contexts.WithCompany(plugin, contexts.CompanyScope{CompanyID: f.coA.ID})
	noCompany := contexts.WithUser(authz.NewUserContext(ent.NewContext(context.Background(), f.client), f.admin.ID), f.admin)

	for name, ctx := range map[string]context.Context{
		"member": f.callerCtx(t, f.member), "department owner": f.callerCtx(t, f.owner), "plugin": plugin, "no company": noCompany,
	} {
		_, err := f.svc.CompanyMonthCosts(ctx, time.UTC)
		require.Error(t, err, name)
		requireCode(t, err, xerrors.ErrCodeForbidden)
	}
}
